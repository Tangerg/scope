package coordination

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/jsonschema"
)

func TestWaitingStrategiesReleaseInputsAfterHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := run.NewMemoryStore()
		programs := resolver{}
		config := run.Config{Store: store, ProgramResolver: programs, CheckpointInterval: 1}
		runtime := conformancetest.Runtime(t, config)
		schema := require(jsonschema.For[string]())
		gate := require(Compile[string, string](runtime.Compiler(), Config{Name: "test.handoff_gate", Description: "Wait for an answer.", Policy: InputGate{RequestSchema: schema, AnswerSchema: schema}}))
		programs[gate.ProgramRef()] = gate.Erase()
		contest := require(Compile[[]run.ChildSpec, FirstSuccessResult](runtime.Compiler(), Config{Name: "test.handoff_race", Description: "Choose a candidate.", Policy: FirstSuccess{MaxCandidates: 1, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}}))
		key := require(run.ParseChildKey("only"))
		question := strings.Repeat("handoff-question", 512)
		spec := run.ChildSpec{Key: key, ProgramRef: gate.ProgramRef(), Input: require(run.EncodePayload(question))}
		handle := require(runtime.Start(t.Context(), contest, run.StartRequest[[]run.ChildSpec]{ID: run.StartID{Scope: "test", Key: "handoff"}, Input: []run.ChildSpec{spec}}))
		synctest.Wait()
		cut, found, err := store.Load(t.Context(), handle.ID())
		if err != nil || !found || len(cut.Entries) == 0 {
			t.Fatalf("load recovery cut: found=%v err=%v", found, err)
		}
		checkpoint, ok := cut.Entries[0].Record.(run.Checkpoint)
		if !ok || len(checkpoint.Processes) != 2 {
			t.Fatal("missing competition or gate checkpoint")
		}
		for _, process := range checkpoint.Processes {
			progress := process.State.Payload()
			if bytes.Contains(progress.JSON(), []byte(question)) {
				t.Errorf("%s retained the published question in %d bytes of strategy state", process.Started.Program.Name(), progress.Size())
			}
			t.Logf("%s progress: %d bytes", process.Started.Program.Name(), progress.Size())
		}
		if err := runtime.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		reopened := conformancetest.Runtime(t, config)
		recovered := require(reopened.Recover(t.Context(), contest, handle.ID()))
		id := require(handle.ID().Child(key))
		gateHandle, found := reopened.Process(id)
		if !found {
			t.Fatal("recovery lost the candidate")
		}
		wait := waitFor(t, reopened, gateHandle.ID())
		if !wait.Question.Equal(spec.Input) {
			t.Fatal("recovery changed the published question")
		}
		if err := gateHandle.Answer(t.Context(), wait.Key, "accepted"); err != nil {
			t.Fatal(err)
		}
		result := require(require(recovered.Await(t.Context())).Output())
		if result.Winner == nil || *result.Winner != 0 || len(result.Candidates) != 1 || result.Candidates[0].Outcome == nil {
			t.Fatal("restored competition lost the winning outcome")
		}
		output, ok := result.Candidates[0].Outcome.Output()
		if !ok || require(output.Decode[string]()) != "accepted" {
			t.Fatal("winner lost the admitted answer")
		}
	})
}

func TestInputGateRestoresAnExplicitNullQuestion(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	schema := require(jsonschema.Parse([]byte(`{"type":["string","null"]}`)))
	gate := require(Compile[run.Payload, run.Payload](compiler, Config{Name: "test.null_question", Description: "Ask a nullable question.", Policy: InputGate{RequestSchema: schema, AnswerSchema: schema}}))
	question := require(run.EncodePayload((*string)(nil)))
	execution := require(gate.Definition().Start(question))
	state := require(execution.Snapshot())
	if _, err := gate.Definition().Restore(t.Context(), runtest.RestorePoint(state, turn(1).Process, turn(1).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Error("a wait-only input gate acquired an effect", err)
	}
	restored := require(gate.Definition().Restore(t.Context(), run.RestorePoint{State: state}))
	waits := require(restored.Step(t.Context(), turn(1))).Waits()
	if len(waits) != 1 || !waits[0].Question.Equal(question) {
		t.Fatal("explicit null question was treated as already published")
	}
}
