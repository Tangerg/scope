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

// ToolEntry offers the model either a Tool or a Delegate, with an
// interaction-specific loading policy.
type ToolEntry struct {
	Tool     tool.Tool
	Delegate Delegate
	Loading  chat.ToolLoading
}

type ToolSetConfig struct {
	// Revision identifies the concurrency policies of the Tools, the only Tool
	// declarations Steps run. It is required exactly when a Tool declares one.
	Revision string
	// Entries are everything the model may call, in the order it reads them.
	// Tools are bound as given; decorate them with tool.Wrap first. Declarations
	// are read through tool.As, so they survive decoration.
	Entries []ToolEntry
	// Discovery optionally exposes a search of this ToolSet's deferred entries.
	Discovery DiscoveryConfig
	// RequiredCapabilities are the grants every Effect of a Tool requires. A
	// Delegate's child holds the Capabilities of its own binding.
	RequiredCapabilities run.CapabilitySet
	// MaxConcurrentCalls bounds the active calls of Tools declared safe to
	// overlap. Zero means one; a Tool without a declaration executes alone.
	MaxConcurrentCalls int
	// MaxConcurrentDelegates bounds the active delegated children. Its zero
	// value is unlimited; a finite zero is rejected.
	MaxConcurrentDelegates run.Quota
}

// ToolSet freezes what the model may call and the policy that admits,
// schedules and executes those calls. The zero ToolSet offers nothing.
type ToolSet struct {
	bindings *toolBindings
	revision string
}

func (t ToolSet) manifest() toolManifest {
	if t.bindings == nil {
		return toolManifest{}
	}
	return t.bindings.manifest
}

func NewToolSet(config ToolSetConfig) (ToolSet, error) {
	if len(config.Entries) == 0 {
		return ToolSet{}, fmt.Errorf("%w: at least one entry is required", ErrInvalidToolSet)
	}
	if config.MaxConcurrentCalls < 0 {
		return ToolSet{}, fmt.Errorf("%w: MaxConcurrentCalls must not be negative", ErrInvalidToolSet)
	}
	if !config.MaxConcurrentDelegates.Allows(1) {
		return ToolSet{}, fmt.Errorf("%w: MaxConcurrentDelegates must admit one delegate", ErrInvalidToolSet)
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
			initial:                make([]tool.Definition, 0, visible),
			entries:                make(map[string]toolManifestEntry, size),
			requiredCapabilities:   config.RequiredCapabilities,
			maxConcurrentCalls:     max(1, config.MaxConcurrentCalls),
			maxConcurrentDelegates: config.MaxConcurrentDelegates,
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
	return ToolSet{bindings: bindings, revision: config.Revision}, nil
}

// Valid rejects the zero ToolSet, which binds no entry.
func (t ToolSet) Valid() bool { return t.bindings != nil }

func (t ToolSet) configuration() toolConfiguration {
	manifest := t.manifest()
	configuration := toolConfiguration{
		Revision:               t.revision,
		RequiredCapabilities:   manifest.requiredCapabilities,
		MaxConcurrentCalls:     manifest.maxConcurrentCalls,
		MaxConcurrentDelegates: manifest.maxConcurrentDelegates,
		Entries:                make([]toolConfigurationEntry, 0, len(manifest.entries)),
		VisibleOrder:           make([]string, 0, len(manifest.initial)),
		Discovery:              manifest.discovery.Clone(),
	}
	for name, entry := range manifest.entries {
		declared := toolConfigurationEntry{
			Name: name, Contract: entry.contract.Definition(), Loading: entry.loading,
			Direct: entry.returnsDirectResult, Concurrent: entry.concurrent != nil,
			Advertises: entry.project != nil,
		}
		if entry.delegate.Valid() {
			declared.Contract, declared.Child = entry.definition, &entry.delegate.child
		}
		configuration.Entries = append(configuration.Entries, declared)
	}
	slices.SortFunc(configuration.Entries, func(a, b toolConfigurationEntry) int { return strings.Compare(a.Name, b.Name) })
	for _, initial := range manifest.initial {
		configuration.VisibleOrder = append(configuration.VisibleOrder, initial.Name)
	}
	return configuration
}

type toolConfiguration struct {
	Revision               string
	VisibleOrder           []string
	Entries                []toolConfigurationEntry
	Discovery              *chat.ToolDiscovery `json:"discovery,omitzero"`
	RequiredCapabilities   run.CapabilitySet
	MaxConcurrentCalls     int
	MaxConcurrentDelegates run.Quota
}

type toolConfigurationEntry struct {
	Name                           string
	Contract                       tool.Definition
	Child                          *run.ChildBinding `json:",omitzero"`
	Loading                        chat.ToolLoading
	Direct, Concurrent, Advertises bool
}

var errToolInputValidatorDefect = errors.New("interaction: tool input validation failed")

func (t ToolSet) execute(ctx context.Context, invocation ToolInvocation, answer *tool.Continuation, emit run.DeltaEmitter) (run.Settlement, error) {
	call := invocation.ToolCall()
	manifest := t.bindings.manifest
	entry, found := manifest.tool(call.Name)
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
		observed := observedWork{Receipts: usage.receipts()}
		if reported, ok := tool.ClassifyCallError(err); ok {
			observed.Evidence = new(reported.Evidence())
		}
		return operationToolCall.settleFailure(operationToolCall.classify(err), err, observed)
	}
	return (resultEnvelope{ToolResult: &outcome, Receipts: usage.receipts()}).settlement()
}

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

type toolBindings struct {
	manifest    toolManifest
	executables []tool.Binding
}

func (t *toolBindings) bind(offered ToolEntry) error {
	if (offered.Tool != nil) == offered.Delegate.Valid() {
		return errors.New("either a Tool or a Delegate is required")
	}
	if !offered.Loading.Valid() {
		return errors.New("invalid loading policy")
	}
	entry := toolManifestEntry{definition: offered.Delegate.definition, delegate: offered.Delegate}
	if offered.Tool != nil {
		var err error
		if entry, err = t.bindTool(offered.Tool); err != nil {
			return err
		}
	}
	entry.loading = offered.Loading
	name := entry.definition.Name
	if _, duplicate := t.manifest.entries[name]; duplicate {
		return fmt.Errorf("duplicate tool name %q", name)
	}
	t.manifest.entries[name] = entry
	if !entry.deferred() {
		t.manifest.initial = append(t.manifest.initial, entry.definition)
	}
	return nil
}

func (t *toolBindings) bindTool(executable tool.Tool) (toolManifestEntry, error) {
	binding, err := tool.Bind(executable)
	if err != nil {
		return toolManifestEntry{}, err
	}
	contract := binding.Contract()
	definition := contract.Definition()
	definition.Name = chat.SanitizeToolName(contract.Name())
	if definition.Name == "" {
		return toolManifestEntry{}, fmt.Errorf("tool %q has no representable model name", contract.Name())
	}
	direct, err := toolCapability(executable, "DirectResultTool.ReturnsDirectResult", DirectResultTool.ReturnsDirectResult)
	if err != nil {
		return toolManifestEntry{}, err
	}
	concurrent, err := toolCapability(executable, "ConcurrentTool.ConcurrencyPolicy", ConcurrentTool.ConcurrencyPolicy)
	if err != nil {
		return toolManifestEntry{}, err
	}
	project, err := toolCapability(executable, "DiscoveryTool.DiscoveryProjection", DiscoveryTool.DiscoveryProjection)
	if err != nil {
		return toolManifestEntry{}, err
	}
	t.executables = append(t.executables, binding)
	return toolManifestEntry{
		definition: definition, contract: contract, index: len(t.executables) - 1,
		returnsDirectResult: direct, concurrent: concurrent, project: project,
	}, nil
}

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
