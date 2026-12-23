package interaction

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type toolManifest struct {
	initial                []tool.Definition
	entries                map[string]toolManifestEntry
	discovery              *chat.ToolDiscovery
	requiredCapabilities   run.CapabilitySet
	maxConcurrentCalls     int
	maxConcurrentDelegates run.Quota
}

func (t toolManifest) tool(name string) (toolManifestEntry, bool) {
	entry, found := t.entries[name]
	return entry, found && !entry.delegate.Valid()
}

func (t toolManifest) delegate(name string) (Delegate, bool) {
	delegate := t.entries[name].delegate
	return delegate, delegate.Valid()
}

func (t toolManifest) childPrograms() []run.Program[run.Payload, run.Payload] {
	var programs []run.Program[run.Payload, run.Payload]
	for _, entry := range t.entries {
		if entry.delegate.Valid() {
			programs = append(programs, entry.delegate.child.Program)
		}
	}
	return programs
}

func (t toolManifest) offered(visible toolNames) []tool.Definition {
	if t.discovery != nil {
		visible = nil
	}
	definitions := slices.Grow(slices.Clip(t.initial), len(visible))
	for _, name := range slices.Sorted(maps.Keys(visible)) {
		definitions = append(definitions, t.entries[name].definition)
	}
	return definitions
}

func (t toolManifest) effectPolicy(name string) run.EffectPolicy {
	return run.EffectPolicy{Replay: t.entries[name].replayPolicy(), RequiredCapabilities: t.requiredCapabilities}
}

func (t toolManifest) schedulesConcurrently() bool {
	for _, entry := range t.entries {
		if entry.concurrent != nil {
			return true
		}
	}
	return false
}

func (t toolManifest) available(name string, disclosed bool) (toolManifestEntry, bool) {
	entry, found := t.entries[name]
	return entry, found && (!entry.deferred() || disclosed)
}

func (t toolManifest) unavailable(name string) string {
	entry, found := t.entries[name]
	if !found || !entry.deferred() {
		return fmt.Sprintf("tool %q does not exist", name)
	}
	var loaders []string
	for _, candidate := range t.initial {
		if t.entries[candidate.Name].project != nil {
			loaders = append(loaders, strconv.Quote(candidate.Name))
		}
	}
	if len(loaders) == 0 {
		return fmt.Sprintf("tool %q is not loaded; search for it first", name)
	}
	slices.Sort(loaders)
	return fmt.Sprintf("tool %q is not loaded; call %s first", name, strings.Join(loaders, " or "))
}

func (t toolManifest) completesDirectly(name string) bool {
	return t.entries[name].returnsDirectResult
}

type toolNames map[string]bool

func (t *toolNames) add(names []string) {
	if len(names) == 0 {
		return
	}
	if *t == nil {
		*t = make(toolNames, len(names))
	}
	for _, name := range names {
		(*t)[name] = true
	}
}

func (t toolManifest) projectResult(source string, outcome *toolDispatchResult) {
	if outcome.Completion == nil || outcome.Completion.Disposition != ResultSucceeded {
		return
	}
	discovery, err := t.projectDiscovery(source, outcome.Completion.Output)
	if err != nil {
		outcome.AdvertisementFailure = run.NormalizeDiagnostic(err.Error())
		return
	}
	outcome.Completion.Discovery = discovery
}

func (t toolManifest) projectDiscovery(source string, output tool.Output) (discovery *chat.ToolDiscoveryResult, err error) {
	project := t.entries[source].project
	if project == nil {
		return nil, nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			discovery, err = nil, &run.CallbackPanicError{Operation: "Tool discovery projection", Value: recovered}
		}
	}()
	discovery, err = project(output.Clone())
	if err == nil && discovery != nil {
		err = t.validateDiscovery(*discovery)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToolAdvertisement, err)
	}
	if discovery == nil {
		return nil, nil
	}
	return new(discovery.Clone()), nil
}

func (t toolManifest) validateProjection(name string, output tool.Output, recorded *chat.ToolDiscoveryResult, failure string) error {
	projected, err := t.projectDiscovery(name, output)
	if err != nil {
		if recorded == nil && failure == run.NormalizeDiagnostic(err.Error()) {
			return nil
		}
		return fmt.Errorf("%w: tool %q discovery: %w", ErrInvalidProtocol, name, err)
	}
	if failure != "" {
		return fmt.Errorf("%w: tool %q recorded a failure for a successful discovery projection", ErrInvalidProtocol, name)
	}
	if !projected.SameDisclosure(recorded) {
		return fmt.Errorf("%w: tool %q output disagrees with its disclosure", ErrInvalidProtocol, name)
	}
	return nil
}

func (t toolManifest) discloseHosted(item *chat.ToolDiscoveryItem, visible *toolNames) error {
	if t.discovery == nil || t.discovery.Mode != chat.ToolDiscoveryHosted {
		return fmt.Errorf("%w: hosted discovery was not configured", ErrInvalidProtocol)
	}
	if err := t.validateDeferredNames(item.Loaded); err != nil {
		return fmt.Errorf("%w: discovery: %w", ErrInvalidProtocol, err)
	}
	visible.add(item.Loaded)
	return nil
}

func (t toolManifest) visibility(messages []chat.Message) (toolNames, error) {
	var visible toolNames
	pending := make(map[string]string)
	for _, message := range messages {
		if message.Role != chat.RoleTool {
			clear(pending)
		}
		for index := range message.Parts {
			part := &message.Parts[index]
			switch part.Kind {
			case chat.PartDiscovery:
				if err := t.discloseHosted(part.Discovery, &visible); err != nil {
					return nil, err
				}
			case chat.PartToolCall:
				call := part.ToolCall
				if entry, available := t.available(call.Name, visible[call.Name]); available && entry.project != nil {
					pending[call.ID] = call.Name
				}
			case chat.PartToolResult:
				result := part.ToolResult
				paired := pending[result.ID] == result.Name
				if result.Discovery != nil && !paired {
					return nil, fmt.Errorf("%w: unpaired disclosure from tool %q", ErrInvalidProtocol, result.Name)
				}
				if paired && !result.IsError {
					if err := t.validateProjection(result.Name, result.Output, result.Discovery, ""); err != nil {
						return nil, err
					}
					if result.Discovery != nil {
						visible.add(result.Discovery.Loaded)
					}
				}
				delete(pending, result.ID)
			}
		}
	}
	return visible, nil
}

func (t toolManifest) propose(message *chat.Message, visible toolNames) (proposal, error) {
	if message == nil {
		return nil, nil
	}
	var calls proposal
	var disclosed toolNames
	for index := range message.Parts {
		part := &message.Parts[index]
		switch part.Kind {
		case chat.PartDiscovery:
			if err := t.discloseHosted(part.Discovery, &disclosed); err != nil {
				return nil, err
			}
		case chat.PartToolCall:
			call := part.ToolCall
			calls = append(calls, proposedCall{ToolCall: call, disclosed: visible[call.Name] || disclosed[call.Name]})
		}
	}
	return calls, nil
}

func (t toolManifest) validateDiscovery(discovery chat.ToolDiscoveryResult) error {
	if err := discovery.Validate(); err != nil {
		return err
	}
	return t.validateDeferredNames(discovery.Loaded)
}

func (t toolManifest) validateDeferredNames(names []string) error {
	for _, name := range names {
		entry, found := t.entries[name]
		if !found || !entry.deferred() {
			return fmt.Errorf("tool %q is not a deferred entry", name)
		}
	}
	return nil
}

type toolManifestEntry struct {
	definition tool.Definition
	loading    chat.ToolLoading
	delegate   Delegate

	contract            tool.Contract
	index               int
	project             func(tool.Output) (*chat.ToolDiscoveryResult, error)
	returnsDirectResult bool
	concurrent          func(tool.Invocation) (string, bool)
}

func (t toolManifestEntry) deferred() bool { return t.loading == chat.ToolLoadingDeferred }

func (t toolManifestEntry) replayPolicy() run.ReplayPolicy {
	if t.contract.Effect().Replayable() {
		return run.ReplayPolicySameIdentity
	}
	return run.ReplayPolicyNever
}

func (t toolManifestEntry) validateOutput(output tool.Output) error {
	if t.delegate.Valid() {
		return t.delegate.validateResultOutput(output)
	}
	return t.contract.ValidateResult(tool.Result{Output: output})
}

func (t toolManifestEntry) prepare(call chat.ToolCall, admission tool.Admission) (tool.Invocation, error) {
	request := call.Request()
	request.Name = t.contract.Name()
	return t.contract.Prepare(request, admission)
}

func (t toolManifestEntry) classify(invocation tool.Invocation) (key string, concurrent bool, err error) {
	if t.concurrent == nil {
		return "", false, nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &run.CallbackPanicError{Operation: "ConcurrentTool policy", Value: recovered}
		}
	}()
	key, concurrent = t.concurrent(invocation)
	return key, concurrent, nil
}
