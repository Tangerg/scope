package interaction

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// toolManifest is the scheduling policy an Interaction retains: Tool
// contracts and frozen classifiers, never the executable Tools.
type toolManifest struct {
	initial   []tool.Definition
	entries   map[string]toolManifestEntry
	discovery *chat.ToolDiscovery
	// requiredCapabilities are the grants every tool call Effect requires.
	requiredCapabilities run.CapabilitySet
}

// effectPolicy is the policy a call of the named Tool is declared under. An
// unbound name is rejected at dispatch, so it is never repeated.
func (t toolManifest) effectPolicy(name string) run.EffectPolicy {
	return run.EffectPolicy{Replay: t.entries[name].replayPolicy(), RequiredCapabilities: t.requiredCapabilities}
}

// schedulesConcurrently reports whether a Tool declares a concurrency policy,
// the classifier Steps run and replay.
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

// A deferred Tool names what loads it, so the model can recover in one step.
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
	return t.entries[name].direct
}

// toolNames is a transient membership index. The transcript owns disclosure order.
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

// The bound projector owns both the disclosure and its possible failure.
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

// chat.Part owns the item shape. The binding owns which names it may disclose.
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

// An external transcript must prove that a reachable call produced each
// disclosure. A stored search result cannot advertise itself.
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
			return fmt.Errorf("tool %q is not a bound deferred Tool", name)
		}
	}
	return nil
}

// concurrentBatchEnd inspects only the next group and its first boundary.
// Classifying later calls again at every boundary makes exclusive runs quadratic.
func (t toolManifest) concurrentBatchEnd(ctx context.Context, calls []proposedCall) (int, error) {
	claimed := make(map[string]struct{})
	for index, call := range calls {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if call.child != nil {
			return index, nil
		}
		key, concurrent, err := t.entries[call.Name].classify(call.invocation)
		if err != nil {
			return 0, fmt.Errorf("interaction: tool call %q concurrency: %w", call.ID, err)
		}
		if !concurrent {
			return max(index, 1), nil
		}
		if key != "" {
			if _, duplicate := claimed[key]; duplicate {
				return index, nil
			}
			claimed[key] = struct{}{}
		}
	}
	return len(calls), nil
}

type toolManifestEntry struct {
	contract tool.Contract
	index    int
	loading  chat.ToolLoading
	project  func(tool.Output) (*chat.ToolDiscoveryResult, error)
	// direct marks a Tool whose successful result completes the Interaction
	// without another model call.
	direct     bool
	concurrent func(tool.Invocation) (string, bool)
}

func (t toolManifestEntry) deferred() bool { return t.loading == chat.ToolLoadingDeferred }

func (t toolManifestEntry) replayPolicy() run.ReplayPolicy {
	if t.contract.Effect().Replayable() {
		return run.ReplayPolicySameIdentity
	}
	return run.ReplayPolicyNever
}

func (t toolManifest) modelDefinition(name string) tool.Definition {
	definition := t.entries[name].contract.Definition()
	definition.Name = name
	return definition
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
