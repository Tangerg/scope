package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// ToolEntry offers a bound tool with an interaction-specific loading policy.
type ToolEntry struct {
	Tool    tool.Tool
	Loading chat.ToolLoading
}

type ToolSetConfig struct {
	// Revision identifies the concurrency policies of the Tools, the only Tool
	// declarations Steps run. It is required exactly when a Tool declares one.
	Revision string
	// Entries are bound as given; decorate the tools with tool.Wrap
	// first. Declarations are read through tool.As, so they survive decoration.
	Entries []ToolEntry
	// Discovery optionally exposes a search of this ToolSet's deferred entries.
	Discovery DiscoveryConfig
	// RequiredCapabilities are the grants every tool call Effect requires.
	RequiredCapabilities run.CapabilitySet
	// MaxConcurrentCalls bounds active calls declared safe to overlap.
	// Zero means one; calls without a concurrency declaration execute alone.
	MaxConcurrentCalls int
}

// ToolSet freezes execution and admission policy once; the interaction's
// dispatcher composes it without introducing a child process lifecycle.
type ToolSet struct {
	bindings           *toolBindings
	revision           string
	maxConcurrentCalls int
}

func (t ToolSet) manifest() toolManifest {
	if t.bindings == nil {
		return toolManifest{}
	}
	return t.bindings.manifest
}

func NewToolSet(config ToolSetConfig) (ToolSet, error) {
	if len(config.Entries) == 0 {
		return ToolSet{}, fmt.Errorf("%w: at least one Tool is required", ErrInvalidToolSet)
	}
	if config.MaxConcurrentCalls < 0 {
		return ToolSet{}, fmt.Errorf("%w: MaxConcurrentCalls must not be negative", ErrInvalidToolSet)
	}
	size := len(config.Entries)
	if config.Discovery.Searcher != nil {
		size++
	}
	visible := size
	for _, entry := range config.Entries {
		if entry.Loading == chat.ToolLoadingDeferred {
			visible--
		}
	}
	bindings := &toolBindings{
		manifest: toolManifest{
			initial:              make([]tool.Definition, 0, visible),
			entries:              make(map[string]toolManifestEntry, size),
			requiredCapabilities: config.RequiredCapabilities,
		},
		executables: make([]tool.Binding, 0, size),
	}
	for index, entry := range config.Entries {
		if err := bindings.bind(entry); err != nil {
			return ToolSet{}, fmt.Errorf("%w: Entries[%d]: %w", ErrInvalidToolSet, index, err)
		}
	}
	if config.Discovery.Searcher != nil {
		search, err := newSearchTool(bindings.manifest, config.Discovery.Searcher)
		if err != nil {
			return ToolSet{}, fmt.Errorf("%w: %w", ErrInvalidToolSet, err)
		}
		if bindErr := bindings.bind(ToolEntry{Tool: search}); bindErr != nil {
			return ToolSet{}, fmt.Errorf("%w: search: %w", ErrInvalidToolSet, bindErr)
		}
	}
	var err error
	bindings.manifest.discovery, err = freezeDiscovery(bindings.manifest, config.Discovery)
	if err != nil {
		return ToolSet{}, fmt.Errorf("%w: %w", ErrInvalidToolSet, err)
	}
	if bindings.manifest.schedulesConcurrently() != (config.Revision != "") {
		return ToolSet{}, fmt.Errorf("%w: Revision must identify the Tools' concurrency policies", ErrInvalidToolSet)
	}
	return ToolSet{bindings: bindings, revision: config.Revision, maxConcurrentCalls: config.MaxConcurrentCalls}, nil
}

// Valid rejects the zero ToolSet, which binds no Tool.
func (t ToolSet) Valid() bool { return t.bindings != nil }

// concurrencyLimit is one when no Tool can overlap another, including for a
// zero ToolSet whose Delegates still run as calls.
func (t ToolSet) concurrencyLimit() int { return max(1, t.maxConcurrentCalls) }

func (t ToolSet) configuration() toolConfiguration {
	manifest := t.manifest()
	configuration := toolConfiguration{
		Revision:             t.revision,
		RequiredCapabilities: manifest.requiredCapabilities,
		MaxConcurrentCalls:   t.concurrencyLimit(),
		Entries:              make([]toolConfigurationEntry, 0, len(manifest.entries)),
		VisibleOrder:         make([]string, 0, len(manifest.initial)),
		Discovery:            manifest.discovery.Clone(),
	}
	for name, entry := range manifest.entries {
		configuration.Entries = append(configuration.Entries, toolConfigurationEntry{
			Name: name, Contract: entry.contract.Definition(), Loading: entry.loading,
			Direct: entry.direct, Concurrent: entry.concurrent != nil,
			Advertises: entry.project != nil,
		})
	}
	slices.SortFunc(configuration.Entries, func(a, b toolConfigurationEntry) int { return strings.Compare(a.Name, b.Name) })
	for _, initial := range manifest.initial {
		configuration.VisibleOrder = append(configuration.VisibleOrder, initial.Name)
	}
	return configuration
}

type toolConfiguration struct {
	Revision             string
	VisibleOrder         []string
	Entries              []toolConfigurationEntry
	Discovery            *chat.ToolDiscovery `json:"discovery,omitzero"`
	RequiredCapabilities run.CapabilitySet
	MaxConcurrentCalls   int
}

type toolConfigurationEntry struct {
	Name                           string
	Contract                       tool.Definition
	Loading                        chat.ToolLoading
	Direct, Concurrent, Advertises bool
}

// Validator diagnostics may contain private details, so only a fixed defect
// category crosses into the run's failure.
var errToolInputValidatorDefect = errors.New("interaction: tool input validation failed")

func (t ToolSet) execute(ctx context.Context, invocation ToolInvocation, answer *tool.Continuation, emit run.DeltaEmitter) (run.Settlement, error) {
	call := invocation.ToolCall()
	manifest := t.bindings.manifest
	entry, found := manifest.entries[call.Name]
	if !found {
		return toolDispatchResult{Completion: new(rejectedCallResult(manifest.unavailable(call.Name)))}.settlement()
	}
	input, err := entry.prepare(call, tool.Admission{IdempotencyKey: invocation.IdempotencyKey(), Continuation: answer})
	if err != nil {
		rejection, public := tool.ClassifyInputRejection(err)
		if !public {
			return failedSettlement(errToolInputValidatorDefect)
		}
		return toolDispatchResult{Completion: new(rejectedCallResult(invalidArguments(call.Name, rejection.Message())))}.settlement()
	}
	ctx, usage := recordAuxiliary(ctx)
	ctx = tool.WithProgressReporter(ctx, deltaProgress{emit: emit})
	outcome, err := callBoundTool(ctx, t.bindings.executables[entry.index], input, manifest, call.Name)
	if err != nil {
		uncertain := dispatchUncertainty{Operation: operationToolCall, Diagnostic: run.NormalizeDiagnostic(err.Error()), Receipts: usage.receipts()}
		if observed, ok := tool.ClassifyCallError(err); ok {
			uncertain.Evidence = new(observed.Evidence())
		}
		return uncertain.settlement()
	}
	return (resultEnvelope{ToolResult: &outcome, Receipts: usage.receipts()}).settlement()
}

// A declaration defect follows a completed external call. It must preserve the
// result and must never turn that call into an unknown outcome.
func callBoundTool(ctx context.Context, binding tool.Binding, input tool.Invocation, manifest toolManifest, name string) (outcome toolDispatchResult, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			outcome, err = toolDispatchResult{}, &run.CallbackPanicError{Operation: "Tool.Call", Value: recovered}
		}
	}()
	result, err := binding.Call(ctx, input)
	outcome, err = settleToolCall(result, err)
	if err == nil {
		manifest.projectResult(name, &outcome)
	}
	return outcome, err
}

// Only the dispatcher retains the executable at each manifest index.
type toolBindings struct {
	manifest    toolManifest
	executables []tool.Binding
}

func (t *toolBindings) bind(offering ToolEntry) error {
	if !offering.Loading.Valid() {
		return errors.New("invalid loading policy")
	}
	executable := offering.Tool
	binding, err := tool.Bind(executable)
	if err != nil {
		return err
	}
	entry := toolManifestEntry{contract: binding.Contract(), index: len(t.executables), loading: offering.Loading}
	publicName := chat.SanitizeToolName(entry.contract.Name())
	if publicName == "" {
		return fmt.Errorf("tool %q has no representable model name", entry.contract.Name())
	}
	if _, duplicate := t.manifest.entries[publicName]; duplicate {
		return fmt.Errorf("duplicate tool name %q", publicName)
	}
	direct, err := toolCapability(executable, "DirectResultTool.ReturnsDirectResult", DirectResultTool.ReturnsDirectResult)
	if err != nil {
		return err
	}
	concurrent, err := toolCapability(executable, "ConcurrentTool.ConcurrencyPolicy", ConcurrentTool.ConcurrencyPolicy)
	if err != nil {
		return err
	}
	discovery, err := toolCapability(executable, "DiscoveryTool.DiscoveryProjection", DiscoveryTool.DiscoveryProjection)
	if err != nil {
		return err
	}
	t.executables = append(t.executables, binding)
	entry.direct, entry.concurrent, entry.project = direct, concurrent, discovery
	t.manifest.entries[publicName] = entry
	if !entry.deferred() {
		t.manifest.initial = append(t.manifest.initial, t.manifest.modelDefinition(publicName))
	}
	return nil
}

// toolCapability reads a consumer-owned declaration through any decorators of
// the Tool. Declarations are read once at binding, so a panic there is a
// defect of the Tool that must reject construction rather than surface during
// recovery.
func toolCapability[C, V any](executable tool.Tool, declaration string, read func(C) V) (value V, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			var zero V
			value, err = zero, &run.CallbackPanicError{Operation: declaration, Value: recovered}
		}
	}()
	capability, found := tool.As[C](executable)
	if !found {
		return value, nil
	}
	return read(capability), nil
}
