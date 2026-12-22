package interaction

import (
	"context"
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
	output                 OutputContract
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
	if format := config.Output.format; format != nil {
		if _, bounded := config.MaxModelCalls.Maximum(); !bounded {
			return nil, fmt.Errorf("%w: typed output requires a finite MaxModelCalls", ErrInvalidConfig)
		}
		if err = format.Validate(); err != nil {
			return nil, fmt.Errorf("%w: output format: %w", ErrInvalidConfig, err)
		}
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
		output:                 config.Output,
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
	minimum, err := (resultEnvelope{ModelResult: &chat.Response{FinishReason: chat.FinishReasonStop}}).settlement()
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

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	decoded, err := decodeInput(input)
	if err != nil {
		return nil, err
	}
	current := workingContext{Input: decoded}
	if err := current.admit(d); err != nil {
		return nil, err
	}
	return &execution{
		definition: d,
		state:      executionState{initial: decoded.Messages, WorkingContext: current, recorded: recordedContext{messages: decoded.Messages}},
	}, nil
}

func (d *definition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	input, err := decodeInput(point.Input)
	if err != nil {
		return nil, err
	}
	state := executionState{initial: input.Messages}
	if _, err := restore.Decode(ctx, point.State, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, record *executionRecord) error {
		messages, err := record.Conversation.apply(input.Messages)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		state.executionProgress = record.executionProgress
		state.WorkingContext = workingContext{Input: Input{Messages: messages, Options: input.Options}}
		return state.restore(ctx, d, point)
	}); err != nil {
		return nil, err
	}
	return &execution{definition: d, state: state}, nil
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

// The bound prefix is shared. Extending one offer must never write into
// the slice another process reads. Native discovery uses its own directory.
func (d *definition) modelDefinitions(visible toolNames) []tool.Definition {
	if d.tools.discovery != nil {
		visible = nil
	}
	definitions := slices.Grow(slices.Clip(d.tools.initial), len(d.delegates)+len(visible))
	for _, delegate := range d.delegates {
		definitions = append(definitions, delegate.definition)
	}
	for _, name := range slices.Sorted(maps.Keys(visible)) {
		definitions = append(definitions, d.tools.modelDefinition(name))
	}
	return definitions
}

func (d *definition) offering(context workingContext) offering {
	return offering{
		Options:   d.output.project(context.Input).Options,
		Tools:     d.modelDefinitions(context.visible),
		Discovery: d.tools.discovery,
	}
}

// recordPrepared describes prepared against the messages its preparation was
// offered. A Host settling without them records every message.
func (d *definition) recordPrepared(offered []chat.Message, prepared PreparedContext) preparedRecord {
	record := preparedRecord{Annotation: prepared.Annotation}
	if prepared.Messages != nil {
		record.Context = new(changeMessages(offered, prepared.Messages))
		offered = prepared.Messages
	}
	if prepared.Request != nil {
		record.Request = &requestChange{messageChange: changeMessages(offered, prepared.Request.Messages), Options: d.output.project(*prepared.Request).Options}
	}
	return record
}

func (d *definition) settleModelResponse(response *chat.Response, cause error, receipts []metering.Receipt) (run.Settlement, error) {
	var outcome run.Settlement
	var err error
	if cause == nil {
		outcome, err = (resultEnvelope{ModelResult: response, Receipts: receipts}).settlement()
	} else {
		outcome, err = modelFailureSettlement(response, cause, receipts)
	}
	if err != nil {
		return run.Settlement{}, err
	}
	if err := d.validateSettlementSize(operationModelCall, outcome); err != nil {
		return run.Settlement{}, err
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

func (d *definition) ValidateResolution(effect run.Effect, operand any, unknown, outcome run.Settlement) error {
	intent, err := decodeEffect(effect.Payload())
	if err != nil {
		return err
	}
	result, failure, err := d.decodeSettlement(intent.operation(), outcome)
	if err != nil {
		return err
	}
	switch {
	case failure.Valid():
		return checkModelResolution(unknown, failure)
	case result.Prepared != nil:
		// A terminated process has no conversation left to change.
		offered, live := operand.(modelRequest)
		if !live {
			return nil
		}
		retained, once, err := offered.accept(d, *result.Prepared)
		if err == nil {
			err = retained.context.Validate()
		}
		if err == nil && once != nil {
			err = once.Validate()
		}
		return err
	case result.ToolResult != nil && result.ToolResult.Completion != nil:
		return d.validateCallResult(intent.ToolCall.Call.Name, *result.ToolResult.Completion, result.ToolResult.AdvertisementFailure)
	default:
		return nil
	}
}

// settlePreparedContext records a validated preparation against the messages it
// was offered. The settlement is encoded before return, so it borrows the
// prepared values.
func (d *definition) settlePreparedContext(offered []chat.Message, prepared PreparedContext, receipts []metering.Receipt) (run.Settlement, error) {
	outcome, err := resultEnvelope{Prepared: new(d.recordPrepared(offered, prepared)), Receipts: receipts}.settlement()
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
