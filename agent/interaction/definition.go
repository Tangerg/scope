package interaction

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

const executionStateKind = "interaction"

type definition struct {
	descriptor             run.Descriptor
	maxResponseBytes       int
	contextPolicy          ContextPolicy
	preparesContext        bool
	preparationTrigger     PreparationTrigger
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
	if config.ContextPreparer == nil {
		if config.PreparationTrigger != nil {
			return nil, fmt.Errorf("%w: PreparationTrigger requires a ContextPreparer", ErrInvalidConfig)
		}
	} else if lo.IsNil(config.ContextPreparer) {
		return nil, fmt.Errorf("%w: ContextPreparer is typed nil", ErrInvalidConfig)
	}
	delegates := slices.Clone(config.Delegates)
	tools := config.Tools.manifest()
	names, err := indexDelegates(delegates, tools)
	if err != nil {
		return nil, err
	}
	return &definition{
		descriptor:             descriptor,
		maxResponseBytes:       limit,
		contextPolicy:          config.ContextPolicy,
		preparesContext:        config.ContextPreparer != nil,
		preparationTrigger:     config.PreparationTrigger,
		maxModelCalls:          config.MaxModelCalls,
		delegates:              delegates,
		delegatesByName:        names,
		completionValidator:    config.CompletionValidator,
		output:                 config.Output,
		tools:                  tools,
		maxConcurrentToolCalls: config.Tools.concurrencyLimit(),
	}, nil
}

func responseLimit(configured int) (int, error) {
	if configured < 0 || configured > run.MaxPayloadBytes {
		return 0, fmt.Errorf("%w: invalid MaxResponseBytes", ErrInvalidConfig)
	}
	if configured == 0 {
		return run.MaxPayloadBytes, nil
	}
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

func (d *definition) boundPrograms() []run.Program[run.Payload, run.Payload] {
	var programs []run.Program[run.Payload, run.Payload]
	for _, delegate := range d.delegates {
		programs = append(programs, delegate.child.Program)
	}
	return programs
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

func definitionOf[I, O any](program run.Program[I, O]) (*definition, error) {
	definition, bound := program.Definition().(*definition)
	if !program.Valid() || !bound {
		return nil, fmt.Errorf("%w: not an Interaction Program", run.ErrInvalidProgram)
	}
	return definition, nil
}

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

func (d *definition) prepares(sequence uint64, request *chat.Request) bool {
	return d.preparesContext && (d.preparationTrigger == nil || d.preparationTrigger(sequence, request.Clone()))
}

func (d *definition) offering(current workingContext) offering {
	return offering{
		Options:   d.output.project(current.Input).Options,
		Tools:     d.modelDefinitions(current.visible),
		Discovery: d.tools.discovery,
	}
}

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

func (d *definition) settle(result resultEnvelope) (run.Settlement, error) {
	settled, err := result.settlement()
	if err == nil {
		err = d.admitSize(result.operation(), settled)
	}
	if err != nil {
		return run.Settlement{}, err
	}
	return settled, nil
}

func (d *definition) settleFailure(op operation, cause error, observed observedWork) (run.Settlement, error) {
	if observed.confirmsExecution() {
		cause = invocation.OutputObserved.Reconcile(cause)
	}
	return d.settleFailureAs(op, op.classify(cause), cause, observed)
}

func (d *definition) settleFailureAs(op operation, class run.FailureClassification, cause error, observed observedWork) (run.Settlement, error) {
	settled, err := op.settleFailure(class, cause, observed)
	if err != nil {
		return run.Settlement{}, err
	}
	if err := d.admitSize(op, settled); err != nil {
		return run.Settlement{}, errors.Join(err, cause)
	}
	return settled, nil
}

func (d *definition) admitSize(op operation, settled run.Settlement) error {
	if op != operationToolCall && settled.Payload().Size() > d.maxResponseBytes {
		return ErrModelResponseTooLarge
	}
	return nil
}

func (d *definition) readDelivered(op operation, settled run.Settlement) (attempt, error) {
	if settled.Status() == run.SettlementStatusUnknown {
		return attempt{}, ErrInvalidProtocol
	}
	if err := d.admitSize(op, settled); err != nil {
		return attempt{}, err
	}
	return op.read(settled)
}

func (d *definition) ValidateResolution(effect run.Effect, operand any, unknown, outcome run.Settlement) error {
	intent, err := decodeEffect(effect.Payload())
	if err != nil {
		return err
	}
	op := intent.operation()
	resolved, err := d.readDelivered(op, outcome)
	if err != nil {
		return err
	}
	switch result := resolved.result; {
	case resolved.failure.Classification() == FailureModelNotExecuted && unknown.Valid():
		previous, err := op.read(unknown)
		if err != nil {
			return err
		}
		return op.admit(FailureModelNotExecuted, previous.observedWork)
	case result.Prepared != nil:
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

func (d *definition) settlePreparedContext(offered []chat.Message, prepared PreparedContext, receipts []metering.Receipt) (run.Settlement, error) {
	return d.settle(resultEnvelope{Prepared: new(d.recordPrepared(offered, prepared)), Receipts: receipts})
}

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
