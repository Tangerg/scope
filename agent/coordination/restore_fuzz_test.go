package coordination

import (
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func FuzzFirstSuccessRestoreRoundTrip(f *testing.F) {
	compiler := conformancetest.Compiler(f)
	candidate := require(Compile[time.Time, time.Time](compiler, Config{Name: "test.candidate", Description: "Wait.", Policy: Deadline{}}))
	program := require(Compile[[]run.ChildSpec, FirstSuccessResult](compiler, Config{Name: "test.competition", Description: "Choose a candidate.", Policy: FirstSuccess{MaxCandidates: 2, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}}))
	specs := []run.ChildSpec{
		{Key: require(run.ParseChildKey("a")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Unix(0, 0).UTC()))},
		{Key: require(run.ParseChildKey("b")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Unix(0, 0).UTC()))},
	}
	execution := require(program.Definition().Start(require(run.EncodePayload(specs))))
	initial := require(execution.Snapshot())
	require(execution.Step(f.Context(), turn(1)))
	requested := require(execution.Snapshot())
	process := require(turn(1).Process.Child(specs[0].Key))
	require(execution.Step(f.Context(), turn(2, run.Completion{Effect: turn(1).EffectID(0), Outcome: settled(process)})))
	started := require(execution.Snapshot())
	other := require(turn(1).Process.Child(specs[1].Key))
	require(execution.Step(f.Context(), turn(3,
		run.Completion{Effect: turn(1).EffectID(1), Outcome: settled(other)},
		run.Exit{Child: process, Termination: ended("winner")},
	)))
	draining := require(execution.Snapshot())
	conformancetest.FuzzRestoreRoundTrip(f, program.Definition(), firstSuccessStateKind, run.RestorePoint{State: initial}, runtest.RestorePoint(requested, turn(1).Process, turn(1).EffectID(0).Position(), turn(1).EffectID(1).Position()), runtest.RestorePoint(started, turn(1).Process, turn(1).EffectID(1).Position()), runtest.RestorePoint(draining, turn(1).Process, turn(3).EffectID(0).Position()))
}
