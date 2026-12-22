package workflow

import (
	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run/runtest"

	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestTransformAndCallRunAsManagedChildProcess(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "test.child",
		mustTransform(t, "double", func(input numberInput) (numberOutput, error) {
			return numberOutput{Value: input.Value * 2}, nil
		}),
	), "child")
	call, err := Call(CallConfig{
		ID: "managed_child", Child: run.ChildBinding{Program: child, Budget: mustBudget(t)},
	})
	if err != nil {
		t.Fatal(err)
	}
	parent := mustProgram(t, mustDefinition(t, "test.parent",
		mustTransform(t, "increment", func(input numberInput) (numberInput, error) {
			return numberInput{Value: input.Value + 1}, nil
		}),
		call,
		mustTransform(t, "render", func(output numberOutput) (textValue, error) {
			return textValue{Text: strconv.Itoa(output.Value)}, nil
		}),
	), "parent")
	runtime, err := run.New(t.Context(), run.Config{Build: conformancetest.Build, Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	input, err := run.EncodePayload(numberInput{Value: 2})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtest.Observe(context.Background(), runtime, parent, input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Termination().Status() != run.StatusCompleted {
		t.Fatalf("Workflow status = %s, termination = %#v", result.Termination().Status(), result.Termination())
	}
	erased, present := result.Termination().Output()
	if !present {
		t.Fatal("Workflow completed without Output")
	}
	output, err := erased.Decode[textValue]()
	if err != nil {
		t.Fatal(err)
	}
	if output.Text != "6" {
		t.Fatalf("Workflow output = %#v", output)
	}
	if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

// A Step costs a durable commit, so finishing one Stage and starting the next
// share it.
func TestNoStepOnlyMovesToTheNextStage(t *testing.T) {
	increment := func(id string) Stage {
		return mustTransform(t, id, func(value int) (int, error) { return value + 1, nil })
	}
	leaf := mustProgram(t, mustDefinition(t, "test.leaf", increment("leaf")), "leaf")
	call := func(id string) Stage {
		stage, err := Call(CallConfig{ID: id, Child: run.ChildBinding{Program: leaf}})
		if err != nil {
			t.Fatal(err)
		}
		return stage
	}
	program := mustProgram(t, mustDefinition(t, "test.chain",
		increment("a"), increment("b"), call("first"), increment("c"), call("second"), increment("d"),
	), "chain")
	runtime := conformancetest.Runtime(t, run.Config{})
	result, err := runtest.Observe(t.Context(), runtime, program, mustPayload(t, 0))
	if err != nil || decodeCompleted[int](t, result) != 6 {
		t.Fatal(result.Termination(), err)
	}
	log, err := runtime.History(t.Context(), result.ProcessID())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range log.Entries {
		if step, ok := entry.Record.(run.Stepped); ok && step.Transition.Kind() == run.TransitionKindContinue {
			t.Fatalf("Step %d of %v committed no wait and no outcome", step.Step, step.Process)
		}
	}
}

func TestCallPropagatesChildFailure(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "test.failing_child",
		mustTransform(t, "fail", func(input numberInput) (numberOutput, error) {
			return numberOutput{}, errors.New("deliberate child failure")
		}),
	), "failing-child")
	call, err := Call(CallConfig{
		ID: "failing_child", Child: run.ChildBinding{Program: child, Budget: mustBudget(t)},
	})
	if err != nil {
		t.Fatal(err)
	}
	parent := mustProgram(t, mustDefinition(t, "test.failure_parent", call), "failure-parent")
	runtime, err := run.New(t.Context(), run.Config{Build: conformancetest.Build, Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	input, _ := run.EncodePayload(numberInput{Value: 2})
	result, err := runtest.Observe(context.Background(), runtime, parent, input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Termination().Status() != run.StatusFailed {
		t.Fatalf("Workflow status = %s", result.Termination().Status())
	}
	failure, present := result.Termination().Failure()
	if !present || failure.Kind() != run.FailureKindExecution || failure.Code() != "execution.step.failed" ||
		failure.Message() != `transform "fail": deliberate child failure` {
		t.Fatalf("Workflow failure = %#v", failure)
	}
	if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func mustProgram(t testing.TB, definition *definition, identity string) run.Program[run.Payload, run.Payload] {
	t.Helper()
	program, err := run.Bind[run.Payload, run.Payload](conformancetest.Compiler(t), run.BindingConfig{
		Definition:    definition,
		Children:      definition.boundPrograms(),
		Revision:      identity + "-implementation",
		Configuration: identity + "-configuration",
	})
	if err != nil {
		t.Fatal(err)
	}
	return program
}

// A Workflow's identity must follow its child bindings on its own: the Host
// configuration below is identical, only the bound child differs.
func TestDefinitionChildBindingsDistinguishPrograms(t *testing.T) {
	identity := func(input numberInput) (numberInput, error) { return input, nil }
	root := func(child run.Program[run.Payload, run.Payload]) run.Program[run.Payload, run.Payload] {
		stage, err := Call(CallConfig{ID: "child", Child: run.ChildBinding{Program: child}})
		if err != nil {
			t.Fatal(err)
		}
		definition := mustDefinition(t, "test.binding_root", stage)
		return mustProgram(t, definition, "binding-root")
	}
	first := mustProgram(t, mustDefinition(t, "test.first_child", mustTransform(t, "identity", identity)), "first-child")
	second := mustProgram(t, mustDefinition(t, "test.second_child", mustTransform(t, "identity", identity)), "second-child")
	if root(first).ProgramRef() == root(second).ProgramRef() {
		t.Fatal("Workflows bound to different children share one Program identity")
	}
}

// The same input flows through a typed transform, a bound child and the
// runtime. Include startup and recovery checks in each operation.
func BenchmarkBoundChildInput(b *testing.B) {
	leaf := mustProgram(b, mustDefinition(b, "test.count",
		mustTransform(b, "count", func(input []numberInput) (int, error) { return len(input), nil }),
	), "count")
	call, err := Call(CallConfig{ID: "child", Child: run.ChildBinding{Program: leaf}})
	if err != nil {
		b.Fatal(err)
	}
	parent := mustProgram(b, mustDefinition(b, "test.parent",
		mustTransform(b, "echo", func(input []numberInput) ([]numberInput, error) { return input, nil }), call,
	), "parent")
	for _, n := range []int{1, 512} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			input, encodeErr := run.EncodePayload(make([]numberInput, n))
			if encodeErr != nil {
				b.Fatal(encodeErr)
			}
			b.ReportAllocs()
			for b.Loop() {
				runtime, newErr := run.New(b.Context(), run.Config{Build: conformancetest.Build, Store: run.NewMemoryStore()})
				if newErr != nil {
					b.Fatal(newErr)
				}
				output, runErr := runtime.Run(b.Context(), parent, input)
				closeErr := runtime.Close(b.Context())
				if runErr != nil || closeErr != nil {
					b.Fatal(errors.Join(runErr, closeErr))
				}
				got, decodeErr := output.Decode[int]()
				if decodeErr != nil || got != n {
					b.Fatalf("output = %d, error = %v", got, decodeErr)
				}
			}
		})
	}
}
