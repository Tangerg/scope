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
	// Visible Tools occupy the leading executable slots in this order.
	initialNames []string
	entries      map[string]toolManifestEntry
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

func (t toolManifest) deferred(entry toolManifestEntry) bool {
	return entry.index >= len(t.initialNames)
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

// declareAdvertisements freezes names reported by the live Tool or its
// investigated receipt onto the successful call that disclosed them.
func (t toolManifest) declareAdvertisements(source string, outcome *toolDispatchResult, identities []string) error {
	if len(identities) == 0 {
		return nil
	}
	if outcome.Completion == nil || outcome.Completion.Disposition != ResultSucceeded {
		return fmt.Errorf("only a successful Tool call can advertise")
	}
	aliases := make([]string, len(identities))
	for index, identity := range identities {
		alias := chat.SanitizeToolName(identity)
		entry, exists := t.entries[alias]
		if !exists || entry.contract.Name() != identity {
			return fmt.Errorf("unbound tool identity %q", identity)
		}
		aliases[index] = alias
	}
	slices.Sort(aliases)
	aliases = slices.Compact(aliases)
	if err := t.validateDeclaration(source, aliases, ""); err != nil {
		return err
	}
	outcome.Completion.AdvertisedToolNames = aliases
	return nil
}

// Both a disclosure and a diagnostic about a failed disclosure require an
// advertising source. Deferred membership alone only identifies the target.
func (t toolManifest) validateDeclaration(source string, names []string, failure string) error {
	if len(names) == 0 && failure == "" {
		return nil
	}
	if !t.entries[source].advertises {
		return fmt.Errorf("tool %q cannot advertise deferred Tools", source)
	}
	return t.validateAdvertisements(names)
}

// A compact checkpoint retains the visible set after finished rounds have
// discarded individual disclosures. At least one initially visible Tool must
// be able to produce the first disclosure.
func (t toolManifest) validateVisibility(names []string) error {
	if len(names) == 0 {
		return nil
	}
	for _, name := range t.initialNames {
		if t.entries[name].advertises {
			return t.validateAdvertisements(names)
		}
	}
	return fmt.Errorf("deferred Tools are visible without an initially visible advertising Tool")
}

func (t toolManifest) validateAdvertisements(names []string) error {
	if err := validateAdvertisedToolNames(names); err != nil {
		return err
	}
	for _, name := range names {
		entry, found := t.entries[name]
		if !found || !t.deferred(entry) {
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
	contract   tool.Contract
	index      int
	advertises bool
	// direct marks a Tool whose successful result completes the Interaction
	// without another model call.
	direct     bool
	concurrent func(tool.Invocation) (string, bool)
}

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
