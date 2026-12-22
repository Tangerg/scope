package planning_test

import (
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/run"
)

func TestActionInputDerivesFromTheObservationThatSelectedIt(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	done, goal, _ := domain()
	ready := require(planning.NewCondition("world.ready", planning.TruthTrue))
	prepare := require(planning.NewAction(planning.ActionConfig{Name: "prepare", Description: "Prepare the work.", Effects: []planning.Condition{ready}}))
	finish := require(planning.NewAction(planning.ActionConfig{Name: "finish", Description: "Finish prepared work.", Preconditions: []planning.Condition{ready}, Effects: []planning.Condition{done}}))
	world := &observedWorld{}
	type work struct {
		Task  string `json:"task"`
		Ready bool   `json:"ready"`
	}
	var prepared, finished []any
	config := baseConfig(goal, world.sensor(runtime.Compiler()),
		planning.ActionBinding{Action: finish,
			Child: performing(runtime.Compiler(), "test.finish", func(request operation.Request[work]) error {
				finished = append(finished, request.Input)
				world.apply(done)
				return nil
			}),
			Input: func(input run.Payload, observed planning.WorldState) (run.Payload, error) {
				task, err := input.Decode[string]()
				if err != nil {
					return run.Payload{}, err
				}
				return run.EncodePayload(work{Task: task, Ready: observed.Satisfies(ready)})
			},
		},
		planning.ActionBinding{Action: prepare, Child: performing(runtime.Compiler(), "test.prepare", func(request operation.Request[string]) error {
			prepared = append(prepared, request.Input)
			world.apply(ready)
			return nil
		})},
	)
	program := require(planning.Compile[string](runtime.Compiler(), config))
	config.Actions[0], config.Actions[1] = config.Actions[1], config.Actions[0]
	output := require(runtime.Run(t.Context(), program, "work"))
	if output.Outcome != planning.OutcomeAchieved || len(output.Attempts) != 2 || string(output.Attempts[0].ActionName) != prepare.Name() || string(output.Attempts[1].ActionName) != finish.Name() {
		t.Fatalf("execution order disagrees with the frozen declarations: %+v", output)
	}
	if len(prepared) != 1 || prepared[0] != "work" || len(finished) != 1 || finished[0] != (work{Task: "work", Ready: true}) {
		t.Fatalf("children received other inputs: prepare=%v finish=%v", prepared, finished)
	}
}
