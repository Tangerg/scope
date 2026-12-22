package coordination

import (
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func FuzzFirstSuccessRestoreRoundTrip(f *testing.F) {
	build := conformancetest.Build
	candidate := must(CompileDeadline(build, DeadlineConfig{Name: "test.candidate", Description: "Wait."}))
	program := must(CompileFirstSuccess(build, FirstSuccessConfig{Name: "test.competition", Description: "Choose a candidate.", MaxCandidates: 2, Revision: "accept", Accept: func(run.ChildKey, run.Termination) (bool, error) { return true, nil }}))
	specs := []run.ChildSpec{
		{Key: must(run.ParseChildKey("a")), Program: candidate.Ref(), Input: must(run.EncodePayload(time.Unix(0, 0).UTC()))},
		{Key: must(run.ParseChildKey("b")), Program: candidate.Ref(), Input: must(run.EncodePayload(time.Unix(0, 0).UTC()))},
	}
	input := must(run.EncodePayload(specs))
	execution := must(program.Definition().Start(input))
	must(execution.Step(f.Context(), turn(1)))
	racing := must(execution.Snapshot())
	process := must(turn(1).Process.Child(specs[0].Key))
	must(execution.Step(f.Context(), turn(2, run.Exit{Child: process, Termination: ended("winner")})))
	draining := must(execution.Snapshot())
	conformancetest.FuzzRestoreRoundTrip(f, program.Definition(), firstSuccessStateKind,
		runtest.RestorePoint(input, racing, turn(1).Process),
		runtest.RestorePoint(input, draining, turn(1).Process, turn(2).EffectID(0).Position()),
	)
}
