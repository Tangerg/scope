package run

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

type operandDefinition struct {
	*boundaryDefinition
	supply func(EffectID) any

	mu        sync.Mutex
	validated []any
}

func (o *operandDefinition) Start(input Payload) (Execution, error) {
	execution, err := o.boundaryDefinition.Start(input)
	return operandExecution{Execution: execution, supply: o.supply}, err
}

func (o *operandDefinition) Restore(ctx context.Context, point RestorePoint) (Execution, error) {
	execution, err := o.boundaryDefinition.Restore(ctx, point)
	return operandExecution{Execution: execution, supply: o.supply}, err
}

func (o *operandDefinition) ValidateResolution(_ Effect, operand any, _, _ Settlement) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.validated = append(o.validated, operand)
	return nil
}

func (o *operandDefinition) validations() []any {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.validated)
}

type operandExecution struct {
	Execution
	supply func(EffectID) any
}

func (o operandExecution) Operand(effect EffectID) any { return o.supply(effect) }

func TestDispatchReceivesItsOperandWithoutRecordingIt(t *testing.T) {
	const operand = "conversation held by the execution"
	settled := controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(EncodePayload(7))))
	for name, interval := range map[string]uint64{"log": defaultCheckpointInterval, "checkpoint": 1} {
		t.Run("restored from "+name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
			defer cancel()
			store := NewMemoryStore()
			definition := &operandDefinition{
				boundaryDefinition: lifecycleCallDefinition(t, replaySameIdentity),
				supply:             func(EffectID) any { return operand },
			}
			bind := func(runtime *Runtime, dispatcher DispatcherFunc) Program[int, int] {
				return controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one", Dispatcher: dispatcher}))
			}
			received := make(chan any, 2)

			first := kernelRuntime(t, Config{Store: store, CheckpointInterval: interval})
			handle := controlValue(first.Start(ctx, bind(first, func(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error) {
				received <- request.Operand()
				return unknownDispatch(ctx, request, emit)
			}), StartRequest[int]{ID: hostStartID()}))
			effect := lifecycleUnknown(t, ctx, handle)
			if err := first.Close(ctx); err != nil {
				t.Fatal(err)
			}

			second := kernelRuntime(t, Config{Store: store, CheckpointInterval: interval})
			program := bind(second, func(_ context.Context, request EffectRequest, _ DeltaEmitter) (Settlement, error) {
				received <- request.Operand()
				return settled, nil
			})
			recovered := controlValue(second.Recover(ctx, program, handle.ID()))
			if err := recovered.ReplayUnknownEffect(ctx, effect); err != nil {
				t.Fatal(err)
			}
			if output := controlValue(controlValue(recovered.Await(ctx)).Output()); output != 7 {
				t.Fatalf("output = %d", output)
			}
			if live, restored := <-received, <-received; live != operand || restored != operand {
				t.Fatalf("dispatcher received %v, then %v after recovery", live, restored)
			}
			if got := definition.validations(); !slices.Equal(got, []any{operand}) {
				t.Fatalf("resolution validated against %v", got)
			}
			for _, entry := range controlValue(second.History(ctx, handle.ID())).Entries {
				if encoded := controlValue(EncodePayload(entry)).JSON(); bytes.Contains(encoded, []byte(operand)) {
					t.Fatalf("the log holds the operand: %s", encoded)
				}
			}
		})
	}
}

func TestATerminatedProcessKeepsNoOperand(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	runtime := kernelRuntime(t, Config{})
	const completes, unknown, draining = 0, 1, 2
	call := controlValue(NewDispatcherEffect(nullPayload, replaySameIdentity))
	definition := &operandDefinition{
		boundaryDefinition: &boundaryDefinition{descriptor: kernelDescriptor(t, "test.operand"), step: func(_ context.Context, turn Turn) (Transition, error) {
			if turn.Step == 1 {
				return Yield(0, []Effect{completes: call, unknown: call, draining: call})
			}
			return Complete(uint32(turn.Messages.Len()), controlValue(EncodePayload(7)))
		}},
		supply: func(EffectID) any { return "held" },
	}
	succeeded := controlValue(NewSettlement(SettlementStatusSucceeded, nullPayload))
	release := [...]chan struct{}{completes: make(chan struct{}), draining: make(chan struct{})}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one", Dispatcher: DispatcherFunc(
		func(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error) {
			if request.ID().Index == unknown {
				return unknownDispatch(ctx, request, emit)
			}
			<-release[request.ID().Index]
			return succeeded, nil
		})}))
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	effect := lifecycleUnknown(t, ctx, handle)
	close(release[completes])
	for entry, err := range runtime.Observe(ctx, handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if stepped, ok := entry.Record.(Stepped); ok && stepped.Step == 2 {
			break
		}
	}
	if err := handle.ResolveUnknownEffect(ctx, effect, succeeded); err != nil {
		t.Fatal(err)
	}
	close(release[draining])
	if output := controlValue(controlValue(handle.Await(ctx)).Output()); output != 7 {
		t.Fatalf("output = %d", output)
	}
	if got := definition.validations(); !slices.Equal(got, []any{nil}) {
		t.Fatalf("a terminated process validated against %v", got)
	}
}

func TestAFailingOperandSourceRejectsItsStep(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	runtime := kernelRuntime(t, Config{})
	definition := &operandDefinition{
		boundaryDefinition: lifecycleCallDefinition(t, replayNever),
		supply:             func(EffectID) any { panic("conversation lost") },
	}
	program := controlValue(Bind[int, int](runtime.Compiler(), BindingConfig{Definition: definition, Revision: "one", Dispatcher: DispatcherFunc(
		func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
			t.Error("dispatched an effect without its operand")
			return Settlement{}, errors.New("unexpected dispatch")
		})}))
	handle := controlValue(runtime.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	result := controlValue(handle.Await(ctx))
	if result.Termination().Status() != StatusFailed {
		t.Fatalf("termination = %+v", result.Termination())
	}
	for _, entry := range controlValue(runtime.History(ctx, handle.ID())).Entries {
		if stepped, ok := entry.Record.(Stepped); ok && stepped.Transition.EffectCount() > 0 {
			t.Fatalf("committed a step whose operand failed: %+v", stepped)
		}
	}
}
