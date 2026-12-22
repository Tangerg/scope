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
	candidate := require(CompileDeadline(compiler, DeadlineConfig{Name: "test.candidate", Description: "Wait."}))
	program := require(CompileFirstSuccess(compiler, FirstSuccessConfig{Name: "test.competition", Description: "Choose a candidate.", MaxCandidates: 2, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}))
	specs := []run.ChildSpec{
		{Key: require(run.ParseChildKey("a")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Unix(0, 0).UTC()))},
		{Key: require(run.ParseChildKey("b")), ProgramRef: candidate.ProgramRef(), Input: require(run.EncodePayload(time.Unix(0, 0).UTC()))},
	}
	input := require(run.EncodePayload(specs))
	execution := require(program.Definition().Start(input))
	require(execution.Step(f.Context(), turn(1)))
	racing := require(execution.Snapshot())
	process := require(turn(1).Process.Child(specs[0].Key))
	require(execution.Step(f.Context(), turn(2, run.Exit{Child: process, Termination: ended("winner")})))
	draining := require(execution.Snapshot())
	conformancetest.FuzzRestoreRoundTrip(f, program.Definition(), firstSuccessStateKind,
		runtest.RestorePoint(input, racing, turn(1).Process),
		runtest.RestorePoint(input, draining, turn(1).Process, turn(2).EffectID(0).Position()),
	)
}
