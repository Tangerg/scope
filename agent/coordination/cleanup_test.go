package coordination

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func cleanupChild[I, O any](build run.Build, name string, perform func(context.Context, I) (O, error)) run.ChildBinding {
	program := must(operation.Compile(build, operation.Config[I, O]{
		Name: name, Description: "Take part in a cleanup.", Safety: operation.ReadOnly,
		Perform: func(ctx context.Context, request operation.Request[I]) (O, error) { return perform(ctx, request.Input) },
	}))
	return run.ChildBinding{Program: program.Erase()}
}

func TestCleanupFollowsHoweverTheBodyEnded(t *testing.T) {
	hang := func(ctx context.Context, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	refuse := func(context.Context, string) (string, error) { return "", errors.New("refused") }
	echo := func(_ context.Context, input string) (string, error) { return input, nil }
	for _, test := range []struct {
		name      string
		body      func(context.Context, string) (string, error)
		broken    bool
		cancel    bool
		deadline  time.Duration
		bodyEnded run.Status
		ended     run.TerminationCause
		failure   run.FailureClassification
	}{
		{name: "completed", body: echo, bodyEnded: run.StatusCompleted, ended: run.TerminationCauseCompletion},
		{name: "failed", body: refuse, bodyEnded: run.StatusFailed, ended: run.TerminationCauseExternalFailure},
		{name: "canceled", body: hang, cancel: true, bodyEnded: run.StatusCanceled, ended: run.TerminationCauseHostCancellation},
		{name: "timed out", body: hang, deadline: time.Minute, bodyEnded: run.StatusCanceled, ended: run.TerminationCauseHostDeadline},
		{name: "completed with a broken cleanup", body: echo, broken: true, bodyEnded: run.StatusCompleted, ended: run.TerminationCauseExternalFailure},
		{name: "canceled with a broken cleanup", body: hang, broken: true, cancel: true, bodyEnded: run.StatusCanceled, ended: run.TerminationCauseExternalFailure},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
				var cleaned []CleanupInput[string]
				program := must(CompileCleanup[string, string](runtime.Build(), CleanupConfig{
					Name: "test.cleanup", Description: "Release what the body took.", Grace: time.Minute,
					Body: cleanupChild(runtime.Build(), "test.body", test.body),
					Cleanup: cleanupChild(runtime.Build(), "test.release", func(_ context.Context, input CleanupInput[string]) (string, error) {
						cleaned = append(cleaned, input)
						if test.broken {
							return "", errors.New("the cleanup broke")
						}
						return "released", nil
					}),
				}))
				request := run.StartRequest[string]{ID: run.StartID{Scope: "cleanup", Key: "one"}, Input: "workspace"}
				if test.deadline != 0 {
					request.Deadline = time.Now().Add(test.deadline)
				}
				handle := must(runtime.Start(t.Context(), program, request))
				synctest.Wait()
				if test.cancel {
					if err := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "user stopped"}); err != nil {
						t.Fatal(err)
					}
				}
				termination := must(handle.Await(t.Context())).Termination()
				if len(cleaned) != 1 || cleaned[0].Input != "workspace" || cleaned[0].Termination.Status() != test.bodyEnded {
					t.Fatalf("cleanup ran with %+v", cleaned)
				}
				if termination.Cause() != test.ended {
					t.Fatalf("ended with %s (%s)", termination.Cause(), termination.Reason())
				}
				if output, completed := termination.Output(); completed && must(output.Decode[string]()) != "workspace" {
					t.Fatalf("completed with %s instead of the body's output", output.JSON())
				}
				if err := runtime.VerifyRecovery(t.Context(), program, must(runtime.History(t.Context(), handle.ID()))); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func cleanupDefinitionPoints(t testing.TB) (run.Definition, []run.RestorePoint, []run.Turn) {
	t.Helper()
	build := conformancetest.Build
	program := must(CompileCleanup[string, string](build, CleanupConfig{
		Name: "test.cleanup", Description: "Release what the body took.", Grace: time.Minute,
		Body:    cleanupChild(build, "test.body", func(_ context.Context, input string) (string, error) { return input, nil }),
		Cleanup: cleanupChild(build, "test.release", func(context.Context, CleanupInput[string]) (string, error) { return "", nil }),
	}))
	input := must(run.EncodePayload("workspace"))
	var stopped run.Termination
	if err := jsonv2.Unmarshal([]byte(`{"cause":"host_cancellation","reason":"user stopped"}`), &stopped); err != nil {
		t.Fatal(err)
	}
	process := turn(1).Process
	body := must(process.Child(must(run.ParseChildKey(bodyKey))))
	cleanup := must(process.Child(must(run.ParseChildKey(cleanupKey))))
	canceling := turn(2)
	canceling.RequestedTermination = stopped
	cleaning := turn(3, run.Completion{Effect: canceling.EffectID(0), Outcome: settled(struct{}{})}, run.Exit{Child: body, Termination: stopped})
	cleaning.RequestedTermination = stopped
	concluding := turn(4, run.Exit{Child: cleanup, Termination: ended("released")})
	concluding.RequestedTermination = stopped
	turns := []run.Turn{turn(1), canceling, cleaning, concluding}

	execution := must(program.Definition().Start(input))
	var points []run.RestorePoint
	for index, delivered := range turns[:3] {
		must(execution.Step(t.Context(), delivered))
		var pending []run.EffectPosition
		if index == 1 {
			pending = append(pending, canceling.EffectID(0).Position())
		}
		points = append(points, runtest.RestorePoint(input, must(execution.Snapshot()), process, pending...))
	}
	return program.Definition(), points, turns
}

func TestCleanupResumesFromEveryStep(t *testing.T) {
	definition, points, turns := cleanupDefinitionPoints(t)
	config := runtest.DefinitionConformanceConfig{Definition: definition, Input: points[0].Input, InitialTurn: turns[0], FollowingTurns: turns[1:]}
	for index, name := range []string{"body running", "body canceled", "cleaning up"} {
		config.RestoredCases = append(config.RestoredCases, runtest.ExecutionConformanceCase{
			Name: name, Point: points[index], Turn: turns[index+1], FollowingTurns: turns[index+2:],
		})
	}
	runtest.RunDefinitionConformance(t, config)
	conformancetest.CheckRestoreCancellation(t, definition, points[0])
}

func FuzzCleanupRestoreRoundTrip(f *testing.F) {
	definition, points, _ := cleanupDefinitionPoints(f)
	conformancetest.FuzzRestoreRoundTrip(f, definition, cleanupStateKind, points...)
}
