package interaction

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
)

const executionStateKind = "interaction"

// The definition retains immutable declarations and pure validators. Executable
// models and tools belong exclusively to the dispatcher.
type definition struct {
	maxResponseBytes int
	contextPolicy    ContextPolicy
	// preparationTrigger is the frozen ContextPreparer trigger; nil means the
	// Interaction has no preparer.
	preparationTrigger     func(sequence uint64, request *chat.Request) bool
	descriptor             run.Descriptor
	maxModelCalls          run.Quota
	delegates              []Delegate
	delegatesByName        map[string]int
	completionValidator    CompletionValidator
	tools                  toolManifest
	maxConcurrentToolCalls int
}

func newDefinition(config Config) (*definition, error) {
	limit, err := responseLimit(config.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	if !config.MaxModelCalls.Allows(1) {
		return nil, fmt.Errorf("%w: MaxModelCalls must admit one model call", ErrInvalidConfig)
	}
	descriptor, err := newDescriptor(config.Name, config.Description)
	if err != nil {
		return nil, err
	}
	preparationTrigger, err := freezeTrigger(config.ContextPreparer)
	if err != nil {
		return nil, err
	}
	delegates := slices.Clone(config.Delegates)
	tools := config.Tools.manifest()
	names, err := indexDelegates(delegates, tools)
	if err != nil {
		return nil, err
	}
	return &definition{maxResponseBytes: limit, contextPolicy: config.ContextPolicy, preparationTrigger: preparationTrigger,
		descriptor:             descriptor,
		maxModelCalls:          config.MaxModelCalls,
		delegates:              delegates,
		delegatesByName:        names,
		completionValidator:    config.CompletionValidator,
		tools:                  tools,
		maxConcurrentToolCalls: config.Tools.concurrencyLimit(),
	}, nil
}

// responseLimit resolves MaxResponseBytes once, at construction: a limit no
// complete model response fits would otherwise fail every model call alike.
func responseLimit(configured int) (int, error) {
	if configured < 0 || configured > run.MaxPayloadBytes {
		return 0, fmt.Errorf("%w: invalid MaxResponseBytes", ErrInvalidConfig)
	}
	if configured == 0 {
		return run.MaxPayloadBytes, nil
	}
	// A content-free stop is the smallest complete chat response, measured with
	// the same owner and representation as every model settlement.
	minimum, err := (modelCallResult{Response: &chat.Response{Output: &chat.Output{FinishReason: chat.FinishReasonStop}}}).settlement()
	if err != nil {
		return 0, err
	}
	if minimum.Payload().Size() > configured {
		return 0, fmt.Errorf("%w: MaxResponseBytes %d cannot hold the smallest model response", ErrInvalidConfig, configured)
	}
	return configured, nil
}

func newDescriptor(name, description string) (run.Descriptor, error) {
	inputSchema, err := jsonschema.For[Input]()
	if err != nil {
		return run.Descriptor{}, fmt.Errorf("%w: input schema: %w", ErrInvalidConfig, err)
	}
	outputSchema, err := jsonschema.For[Output]()
	if err != nil {
		return run.Descriptor{}, fmt.Errorf("%w: output schema: %w", ErrInvalidConfig, err)
	}
	signalSchema, err := jsonschema.For[steerSignal]()
	if err != nil {
		return run.Descriptor{}, fmt.Errorf("%w: signal schema: %w", ErrInvalidConfig, err)
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name:         name,
		Description:  description,
		InputSchema:  inputSchema,
		OutputSchema: outputSchema,
		SignalSchema: signalSchema,
	})
	if err != nil {
		return run.Descriptor{}, fmt.Errorf("%w: descriptor: %w", ErrInvalidConfig, err)
	}
	return descriptor, nil
}

func indexDelegates(delegates []Delegate, tools toolManifest) (map[string]int, error) {
	names := make(map[string]int, len(delegates))
	for index, delegate := range delegates {
		if !delegate.Valid() {
			return nil, fmt.Errorf("%w: Delegates[%d]: %w", ErrInvalidConfig, index, ErrInvalidDelegate)
		}
		name := delegate.definition.Name
		if _, duplicate := tools.entries[name]; duplicate {
			return nil, fmt.Errorf("%w: Delegate name %q collides with a Tool", ErrInvalidConfig, name)
		}
		if _, duplicate := names[name]; duplicate {
			return nil, fmt.Errorf("%w: duplicate Delegate name %q", ErrInvalidConfig, name)
		}
		names[name] = index
	}
	return names, nil
}

func (d *definition) concurrencyLimit(kind callKind, count int) int {
	if kind == callDelegate {
		return count
	}
	return min(count, d.maxConcurrentToolCalls)
}

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	decoded, err := input.Decode[Input]()
	if err != nil {
		return nil, fmt.Errorf("%w: decode: %w", ErrInvalidInput, err)
	}
	if err := decoded.Validate(); err != nil {
		return nil, err
	}
	if _, err := d.tools.visibleTools(decoded.Messages); err != nil {
		return nil, err
	}
	return &execution{
		definition: d,
		state:      executionState{WorkingContext: decoded},
	}, nil
}

// Restore recreates an Interaction solely from its opaque state. It accepts
// the current Interaction state schema and rejects unknown fields.
func (d *definition) Restore(ctx context.Context, state run.ExecutionState) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, state, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded executionState) error {
		return decoded.validate(ctx, d)
	})
	if err != nil {
		return nil, err
	}
	return &execution{definition: d, state: decoded}, nil
}

// callKind classifies the batch that starts with call: a run of Delegate
// calls or a window of Tool calls.
func (d *definition) callKind(call chat.ToolCall) callKind {
	if _, delegated := d.delegate(call.Name); delegated {
		return callDelegate
	}
	return callTool
}

func (d *definition) delegate(name string) (Delegate, bool) {
	index, found := d.delegatesByName[name]
	if !found {
		return Delegate{}, false
	}
	return d.delegates[index], true
}

var _ run.Definition = (*definition)(nil)

// definitionOf returns the definition an Interaction Program binds; any other
// Program is run.ErrInvalidProgram.
func definitionOf[I, O any](program run.Program[I, O]) (*definition, error) {
	definition, bound := program.Definition().(*definition)
	if !program.Valid() || !bound {
		return nil, fmt.Errorf("%w: not an Interaction Program", run.ErrInvalidProgram)
	}
	return definition, nil
}

// Portable discovery publishes admitted names in deterministic order. Native
// discovery carries the directory on the request.
func (d *definition) modelDefinitions(messages []chat.Message) ([]tool.Definition, error) {
	tools := d.tools
	advertisedToolNames, err := tools.visibleTools(messages)
	if err != nil {
		return nil, err
	}
	definitions := tools.initialDefinitions()
	for _, delegate := range d.delegates {
		definitions = append(definitions, delegate.definition.Clone())
	}
	if tools.discovery == nil {
		for _, name := range slices.Sorted(maps.Keys(advertisedToolNames)) {
			definitions = append(definitions, tools.entries[name].modelDefinition())
		}
	}
	return definitions, nil
}

func (d *definition) settleModelResponse(response *chat.Response, cause error, receipts []metering.Receipt) (run.Settlement, error) {
	var outcome run.Settlement
	var err error
	if cause == nil {
		outcome, err = (resultEnvelope{ModelResult: &modelCallResult{Response: response}, Receipts: receipts}).settlement()
	} else {
		outcome, err = modelFailureSettlement(response, cause, receipts)
	}
	if err != nil {
		return run.Settlement{}, err
	}
	if err := d.validateSettlementSize(operationModelCall, outcome); err != nil {
		return run.Settlement{}, errors.Join(err, cause)
	}
	return outcome, nil
}

func (d *definition) validateSettlementSize(op operation, outcome run.Settlement) error {
	if (op == operationModelCall || op == operationPrepare) && outcome.Payload().Size() > d.maxResponseBytes {
		return ErrModelResponseTooLarge
	}
	return nil
}

// decodeSettlement reads the settlement a delivered Completion carries for an
// Effect of the expected operation; a delivered Completion is always definite.
// A failure keeps the classification its dispatcher recorded, so the Step that
// ends on it terminates with that same Failure.
func (d *definition) decodeSettlement(expected operation, settlement run.Settlement) (resultEnvelope, run.Failure, error) {
	if err := d.validateSettlementSize(expected, settlement); err != nil {
		return resultEnvelope{}, run.Failure{}, err
	}
	if failure, failed := settlement.Failure(); failed {
		_, err := expected.failedEvidence(settlement)
		return resultEnvelope{}, failure, err
	}
	envelope, err := expected.decodeResult(settlement.Payload())
	return envelope, run.Failure{}, err
}

func (d *definition) ValidateResolution(effect run.Effect, outcome run.Settlement) error {
	intent, err := decodeEffect(effect.Payload())
	if err != nil {
		return err
	}
	result, failure, err := d.decodeSettlement(intent.operation(), outcome)
	if err != nil || failure.Valid() {
		return err
	}
	switch {
	case result.Prepared != nil:
		_, err := intent.Preparation.prepared(d, *result.Prepared)
		return err
	case result.ToolResult != nil && result.ToolResult.Completion != nil:
		return d.validateCallResult(intent.ToolCall.Call.Name, *result.ToolResult.Completion, result.ToolResult.AdvertisementFailure)
	default:
		return nil
	}
}

// settlePreparedContext admits a preparation as the model call it bound, with
// its tool offering derived from the retained history. The settlement is
// encoded before return, so it borrows the prepared values.
func (d *definition) settlePreparedContext(preparation *modelCall, prepared PreparedContext, receipts []metering.Receipt) (run.Settlement, error) {
	wire, err := prepared.wire(d, preparation)
	if err != nil {
		return run.Settlement{}, err
	}
	if _, err = preparation.prepared(d, wire); err != nil {
		return run.Settlement{}, err
	}
	outcome, err := resultEnvelope{Prepared: &wire, Receipts: receipts}.settlement()
	if err != nil {
		return run.Settlement{}, err
	}
	if err := d.validateSettlementSize(operationPrepare, outcome); err != nil {
		return run.Settlement{}, err
	}
	return outcome, nil
}

// A committed settlement or checkpoint can carry an outcome supplied by the
// Host. Its successful output must satisfy the original Tool or child contract
// before the Interaction can expose it to a consumer.
func (d *definition) validateCallResult(name string, result toolCallResult, advertisementFailure string) error {
	if err := d.validateResultOutput(name, result); err != nil {
		return err
	}
	if result.Disposition == ResultSucceeded {
		return d.tools.validateProjection(name, result.Output, result.Discovery, advertisementFailure)
	}
	return nil
}

func (d *definition) validateResultOutput(name string, result toolCallResult) error {
	if err := result.validate(); err != nil {
		return err
	}
	if result.Disposition != ResultSucceeded {
		return nil
	}
	if delegate, found := d.delegate(name); found {
		if err := delegate.validateResultOutput(result.Output); err != nil {
			return fmt.Errorf("%w: delegate %q result: %w", ErrInvalidProtocol, name, err)
		}
		return nil
	}
	entry, found := d.tools.entries[name]
	if !found {
		return fmt.Errorf("%w: no bound Tool for successful result %q", ErrInvalidProtocol, name)
	}
	if err := entry.contract.ValidateResult(tool.Result{Output: result.Output}); err != nil {
		return fmt.Errorf("%w: tool %q result: %w", ErrInvalidProtocol, name, err)
	}
	return nil
}

// rejectedBatch tells the model that one refused call kept every call of its
// proposal from running, after the reason it can act on.
func rejectedBatch(reason string) string { return reason + "; no call in this batch ran" }

func (d *definition) admitToolCall(ctx context.Context, call chat.ToolCall, disclosed bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if delegate, ok := d.delegate(call.Name); ok {
		if _, err := delegate.prepareInput(call); err != nil {
			return rejectedBatch(invalidArguments(call.Name, err.Error())), nil
		}
		return "", nil
	}
	entry, found := d.tools.entries[call.Name]
	if !found || (entry.deferred() && !disclosed) {
		return rejectedBatch(d.tools.unavailable(call.Name)), nil
	}
	if _, err := entry.prepare(call, tool.Admission{}); err != nil {
		rejection, public := tool.ClassifyInputRejection(err)
		if !public {
			return "", errToolInputValidatorDefect
		}
		return rejectedBatch(invalidArguments(call.Name, rejection.Message())), nil
	}
	return "", nil
}

// A disclosure can authorize only later calls in the proposal. No sibling
// executes until the whole proposal has been admitted.
func (d *definition) admitOrderedProposal(ctx context.Context, message *chat.Message, visible toolNames) (string, error) {
	if message == nil {
		return "", nil
	}
	var disclosed toolNames
	var rejection string
	for _, part := range message.Parts {
		switch part.Kind {
		case chat.PartDiscovery:
			if err := d.tools.discloseHosted(part.Discovery, &disclosed); err != nil {
				return "", err
			}
		case chat.PartToolCall:
			if rejection == "" {
				call := part.ToolCall
				var err error
				rejection, err = d.admitToolCall(ctx, *call, visible[call.Name] || disclosed[call.Name])
				if err != nil {
					return "", err
				}
			}
		}
	}
	return rejection, nil
}
