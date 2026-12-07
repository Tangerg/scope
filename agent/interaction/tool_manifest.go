package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// toolManifest is the scheduling policy an Interaction retains: Tool
// contracts and frozen classifiers, never the executable Tools.
type toolManifest struct {
	initialNames []string
	entries      map[string]toolManifestEntry
	discovery    *chat.ToolDiscovery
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

func (t toolManifest) initialDefinitions() []tool.Definition {
	var definitions []tool.Definition
	for _, name := range t.initialNames {
		definitions = append(definitions, t.entries[name].modelDefinition())
	}
	return definitions
}

func (t toolManifest) completesDirectly(name string) bool {
	return t.entries[name].direct
}

// mergeAdvertisements adds names already admitted with their settlement to the
// set the Interaction state owns.
func mergeAdvertisements(current, additions []string) []string {
	merged := append(slices.Clone(current), additions...)
	slices.Sort(merged)
	return slices.Compact(merged)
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

// Untrusted settlements and restored transcripts must carry the disclosure
// produced by their recorded output and the bound tool's projector.
func (t toolManifest) validateProjection(name string, output tool.Output, recorded *chat.ToolDiscoveryResult) error {
	projected, err := t.projectDiscovery(name, output)
	if err != nil {
		return fmt.Errorf("%w: tool %q discovery: %w", ErrInvalidProtocol, name, err)
	}
	if (projected == nil) != (recorded == nil) || projected != nil && !slices.Equal(projected.Loaded, recorded.Loaded) {
		return fmt.Errorf("%w: tool %q output disagrees with its disclosure", ErrInvalidProtocol, name)
	}
	return nil
}

// Both a disclosure and a diagnostic about a failed disclosure require an
// advertising source. Deferred membership alone only identifies the target.
func (t toolManifest) validateDeclaration(source string, discovery *chat.ToolDiscoveryResult, failure string) error {
	if discovery == nil && failure == "" {
		return nil
	}
	if t.entries[source].project == nil {
		return fmt.Errorf("tool %q cannot advertise deferred Tools", source)
	}
	if discovery != nil {
		return t.validateDiscovery(*discovery)
	}
	return nil
}

func (t toolManifest) discoveryNames(item *chat.ToolDiscoveryItem, visible []string) ([]string, error) {
	if t.discovery == nil || t.discovery.Mode != chat.ToolDiscoveryHosted || item == nil {
		return nil, fmt.Errorf("%w: hosted discovery was not configured", ErrInvalidProtocol)
	}
	if err := item.Validate(); err != nil {
		return nil, err
	}
	return t.disclose(item.ToolDiscoveryResult, visible)
}

func (t toolManifest) disclose(discovery chat.ToolDiscoveryResult, visible []string) ([]string, error) {
	if err := t.validateDiscovery(discovery); err != nil {
		return nil, fmt.Errorf("%w: discovery: %w", ErrInvalidProtocol, err)
	}
	return mergeAdvertisements(visible, discovery.Loaded), nil
}

func (t toolManifest) visibleTools(messages []chat.Message) ([]string, error) {
	var visible []string
	pending := make(map[string]string)
	for _, message := range messages {
		if message.Role != chat.RoleTool {
			clear(pending)
		}
		for _, part := range message.Parts {
			switch part.Kind {
			case chat.PartDiscovery:
				var err error
				visible, err = t.discoveryNames(part.Discovery, visible)
				if err != nil {
					return nil, err
				}
			case chat.PartToolCall:
				call := part.ToolCall
				if entry, found := t.entries[call.Name]; found && entry.project != nil && (!entry.deferred() || slices.Contains(visible, call.Name)) {
					pending[call.ID] = call.Name
				}
			case chat.PartToolResult:
				result := part.ToolResult
				if result.Discovery != nil {
					if pending[result.ID] != result.Name {
						return nil, fmt.Errorf("%w: unpaired disclosure from tool %q", ErrInvalidProtocol, result.Name)
					}
					if err := t.validateProjection(result.Name, result.Output, result.Discovery); err != nil {
						return nil, err
					}
					visible = mergeAdvertisements(visible, result.Discovery.Loaded)
				}
				delete(pending, result.ID)
			}
		}
	}
	return visible, nil
}

func (t toolManifest) validateDiscovery(discovery chat.ToolDiscoveryResult) error {
	if err := discovery.Validate(); err != nil {
		return err
	}
	for _, name := range discovery.Loaded {
		entry, found := t.entries[name]
		if !found || !entry.deferred() {
			return fmt.Errorf("tool %q is not a bound deferred Tool", name)
		}
	}
	return nil
}

// concurrentBatchEnd inspects only the next group and its first boundary.
// Classifying later calls again at every boundary makes exclusive runs quadratic.
func (t toolManifest) concurrentBatchEnd(ctx context.Context, calls []chat.ToolCall) (int, error) {
	claimed := make(map[string]struct{})
	for index, call := range calls {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		entry, found := t.entries[call.Name]
		if !found {
			return index, nil
		}
		plan, err := entry.plan(call)
		if err != nil {
			return 0, fmt.Errorf("interaction: tool call %q concurrency: %w", call.ID, err)
		}
		if !plan.concurrent {
			if index == 0 {
				return 1, nil
			}
			return index, nil
		}
		if plan.key != "" {
			if _, duplicate := claimed[plan.key]; duplicate {
				return index, nil
			}
			claimed[plan.key] = struct{}{}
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

func (t toolManifestEntry) modelDefinition() tool.Definition {
	definition := t.contract.Definition()
	definition.Name = chat.SanitizeToolName(definition.Name)
	return definition
}

func (t toolManifestEntry) prepare(call chat.ToolCall, admission tool.Admission) (tool.Invocation, error) {
	request := call.Request()
	request.Name = t.contract.Name()
	return t.contract.Prepare(request, admission)
}

type toolConcurrencyPlan struct {
	concurrent bool
	key        string
}

func (t toolManifestEntry) plan(call chat.ToolCall) (plan toolConcurrencyPlan, err error) {
	if t.concurrent == nil {
		return toolConcurrencyPlan{}, nil
	}
	invocation, err := t.prepare(call, tool.Admission{})
	if err != nil {
		if _, public := tool.ClassifyInputRejection(err); !public {
			// A validator defect is an internal fault, not a bad argument; fail the
			// Step rather than scheduling a call that cannot be validated.
			return toolConcurrencyPlan{}, errToolInputValidatorDefect
		}
		// Invalid arguments receive ordinary model-visible rejection; they
		// confer no authority to overlap other calls.
		return toolConcurrencyPlan{}, nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			plan, err = toolConcurrencyPlan{}, &run.CallbackPanicError{Operation: "ConcurrentTool policy", Value: recovered}
		}
	}()
	key, concurrent := t.concurrent(invocation)
	return toolConcurrencyPlan{concurrent: concurrent, key: key}, nil
}
