package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/tool"
)

type ToolSetConfig struct {
	// Revision identifies the concurrency policies of the Tools, the only Tool
	// declarations Steps run. It is required exactly when a Tool declares one.
	Revision string
	// Tools and DeferredTools are bound as given; decorate them with tool.Wrap
	// first. Declarations are read through tool.As, so they survive decoration.
	Tools         []tool.Tool
	DeferredTools []tool.Tool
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
	if len(config.Tools)+len(config.DeferredTools) == 0 {
		return ToolSet{}, fmt.Errorf("%w: at least one Tool is required", ErrInvalidToolSet)
	}
	if config.MaxConcurrentCalls < 0 {
		return ToolSet{}, fmt.Errorf("%w: MaxConcurrentCalls must not be negative", ErrInvalidToolSet)
	}
	bindings := &toolBindings{manifest: toolManifest{
		entries:              make(map[string]toolManifestEntry),
		requiredCapabilities: config.RequiredCapabilities,
	}}
	for index, executable := range config.Tools {
		name, err := bindings.bind(executable)
		if err != nil {
			return ToolSet{}, fmt.Errorf("%w: Tools[%d]: %w", ErrInvalidToolSet, index, err)
		}
		bindings.manifest.initialNames = append(bindings.manifest.initialNames, name)
	}
	for index, executable := range config.DeferredTools {
		if _, err := bindings.bind(executable); err != nil {
			return ToolSet{}, fmt.Errorf("%w: DeferredTools[%d]: %w", ErrInvalidToolSet, index, err)
		}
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
	configuration := toolConfiguration{Revision: t.revision, RequiredCapabilities: manifest.requiredCapabilities, MaxConcurrentCalls: t.concurrencyLimit()}
	for name, entry := range manifest.entries {
		configuration.Entries = append(configuration.Entries, toolConfigurationEntry{
			Name: name, Contract: entry.contract.Definition(), Deferred: manifest.deferred(entry),
			Direct: entry.direct, Concurrent: entry.concurrent != nil,
			Advertises: entry.advertises,
		})
	}
	slices.SortFunc(configuration.Entries, func(a, b toolConfigurationEntry) int { return strings.Compare(a.Name, b.Name) })
	configuration.VisibleOrder = slices.Clone(manifest.initialNames)
	return configuration
}

type toolConfiguration struct {
	Revision             string
	VisibleOrder         []string
	Entries              []toolConfigurationEntry
	RequiredCapabilities run.CapabilitySet
	MaxConcurrentCalls   int
}

type toolConfigurationEntry struct {
	Name                                     string
	Contract                                 tool.Definition
	Deferred, Direct, Concurrent, Advertises bool
}

// Validator diagnostics may contain private details, so only a fixed defect
// category crosses into the run's failure.
var errToolInputValidatorDefect = errors.New("interaction: tool input validation failed")

func (t ToolSet) execute(ctx context.Context, invocation ToolInvocation, emit run.DeltaEmitter) (run.Settlement, error) {
	admission, err := invocation.admission()
	if err != nil {
		return failedSettlement(err)
	}
	call := invocation.ToolCall()
	manifest := t.bindings.manifest
	entry, found := manifest.entries[call.Name]
	if !found {
		return toolDispatchResult{Completion: new(rejectedCallResult(unavailableTool(call.Name)))}.settlement()
	}
	input, err := entry.prepare(call, admission)
	if err != nil {
		rejection, public := tool.ClassifyInputRejection(err)
		if !public {
			return failedSettlement(errToolInputValidatorDefect)
		}
		return toolDispatchResult{Completion: new(rejectedCallResult(invalidArguments(call.Name, rejection.Message())))}.settlement()
	}
	ctx = tool.WithProgressReporter(ctx, deltaProgress{emit: emit})
	outcome, err := t.bindings.executables[entry.index].call(ctx, input, manifest, call.Name)
	if err != nil {
		failure := toolUncertainty{Diagnostic: run.NormalizeDiagnostic(err.Error())}
		if evidence, ok := errors.AsType[*tool.CallError](err); ok && evidence.Validate() == nil {
			failure.Evidence = new(evidence.Evidence())
		}
		return (dispatchUncertainty{Tool: &failure}).settlement()
	}
	return outcome.settlement()
}

// toolBindings pairs the Step's declarations with the executable at each
// manifest index. Only the dispatcher retains the executable slice.
type toolBindings struct {
	manifest    toolManifest
	executables []executableTool
}

func (t *toolBindings) bind(executable tool.Tool) (string, error) {
	binding, err := tool.Bind(executable)
	if err != nil {
		return "", err
	}
	entry := toolManifestEntry{contract: binding.Contract(), index: len(t.executables)}
	publicName := entry.modelDefinition().Name
	if publicName == "" {
		return "", fmt.Errorf("tool %q has no representable model name", entry.contract.Name())
	}
	if _, duplicate := t.manifest.entries[publicName]; duplicate {
		return "", fmt.Errorf("duplicate tool name %q", publicName)
	}
	direct, err := toolCapability(executable, "DirectResultTool.ReturnsDirectResult", DirectResultTool.ReturnsDirectResult)
	if err != nil {
		return "", err
	}
	concurrent, err := toolCapability(executable, "ConcurrentTool.ConcurrencyPolicy", ConcurrentTool.ConcurrencyPolicy)
	if err != nil {
		return "", err
	}
	advertiser, err := toolCapability(executable, "AdvertisingTool capability", func(advertiser AdvertisingTool) AdvertisingTool { return advertiser })
	if err != nil {
		return "", err
	}
	t.executables = append(t.executables, executableTool{binding: binding, advertiser: advertiser})
	entry.direct, entry.concurrent, entry.advertises = direct, concurrent, advertiser != nil
	t.manifest.entries[publicName] = entry
	return publicName, nil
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
