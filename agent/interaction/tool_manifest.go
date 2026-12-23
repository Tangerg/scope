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

func (t toolManifest) childPrograms() []run.Program[run.Payload, run.Payload] {
	var programs []run.Program[run.Payload, run.Payload]
	for _, entry := range t.entries {
		if entry.delegate.Valid() {
			programs = append(programs, entry.delegate.child.Program)
		}
	}
	return programs
}

func (t toolManifest) offered(messages []chat.Message) []tool.Definition {
	if t.discovery != nil {
		return t.initial
	}
	disclosed := t.disclosed(messages)
	definitions := slices.Grow(slices.Clip(t.initial), len(disclosed))
	for _, name := range slices.Sorted(maps.Keys(disclosed)) {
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

func loadedTools(part *chat.Part) []string {
	switch {
	case part.Kind == chat.PartDiscovery:
		return part.Discovery.Loaded
	case part.Kind == chat.PartToolResult && part.ToolResult.Discovery != nil:
		return part.ToolResult.Discovery.Loaded
	default:
		return nil
	}
}

func (t toolManifest) disclosed(messages []chat.Message) toolNames {
	disclosed := make(toolNames)
	for _, message := range messages {
		for index := range message.Parts {
			for _, name := range loadedTools(&message.Parts[index]) {
				if t.entries[name].deferred() {
					disclosed[name] = true
				}
			}
		}
	}
	return disclosed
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

func (t toolManifest) validateDiscovery(discovery chat.ToolDiscoveryResult) error {
	if err := discovery.Validate(); err != nil {
		return err
	}
	for _, name := range discovery.Loaded {
		if !t.entries[name].deferred() {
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
