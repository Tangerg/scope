package trajectory

import (
	"fmt"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
)

type callProjection struct {
	models     []interaction.ModelCall
	tools      []interaction.ToolCall
	usage      []interaction.UsageEntry
	paths      processPaths
	undeclared run.EffectID
}

func projectCalls(log run.Log, coverage *Coverage) (callProjection, error) {
	if coverage == nil {
		return callProjection{}, nil
	}
	undeclared, err := coverage.undeclaredEffect(log)
	if err != nil {
		return callProjection{}, err
	}
	history, err := interaction.ProjectHistory(log, coverage.Interactions...)
	if err != nil {
		return callProjection{}, fmt.Errorf("%w: %w", ErrInvalidTrajectory, err)
	}
	usage, err := history.UsageEntries()
	if err != nil {
		return callProjection{}, fmt.Errorf("%w: %w", ErrInvalidTrajectory, err)
	}
	calls := callProjection{
		models: history.ModelCalls(), tools: history.ToolCalls(), usage: usage,
		paths: newProcessPaths(log, history.DelegateAttributions()), undeclared: undeclared,
	}
	calls.paths.sort(calls.models, func(call interaction.ModelCall) run.EffectID { return call.EffectID })
	calls.paths.sort(calls.tools, func(call interaction.ToolCall) run.EffectID { return call.EffectID })
	calls.paths.sort(calls.usage, func(entry interaction.UsageEntry) run.EffectID { return entry.EffectID })
	return calls, nil
}
