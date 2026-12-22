package trajectory

import (
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/eval"
)

const rootProcessPath = "root"

type behaviorProjection struct {
	Termination behaviorTermination `json:"termination"`
	Output      json.RawMessage     `json:"output,omitzero"`
	Processes   []behaviorProcess   `json:"processes"`
	Steps       []behaviorStep      `json:"steps"`
	Effects     []behaviorEffect    `json:"effects"`
	Controls    []behaviorControl   `json:"controls"`
	Models      []behaviorModel     `json:"models"`
	Tools       []behaviorTool      `json:"tools"`
}

type behaviorTermination struct {
	Status      run.Status           `json:"status"`
	Cause       run.TerminationCause `json:"cause"`
	FailureKind run.FailureKind      `json:"failure_kind,omitzero"`
	FailureCode string               `json:"failure_code,omitzero"`
}

func behaviorTerminationOf(termination run.Termination) behaviorTermination {
	value := behaviorTermination{Status: termination.Status(), Cause: termination.Cause()}
	if failure, present := termination.Failure(); present {
		value.FailureKind, value.FailureCode = failure.Kind(), failure.Code()
	}
	return value
}

type behaviorProcess struct {
	Path        string              `json:"path"`
	Program     string              `json:"program"`
	Termination behaviorTermination `json:"termination"`
}

type behaviorStep struct {
	Process string             `json:"process"`
	Step    uint64             `json:"step"`
	Kind    run.TransitionKind `json:"kind"`
}

type behaviorEffect struct {
	Process string               `json:"process"`
	Step    uint64               `json:"step"`
	Index   uint32               `json:"index"`
	Target  run.EffectTarget     `json:"target"`
	Status  run.SettlementStatus `json:"status"`
}

type behaviorControl struct {
	Process  string          `json:"process"`
	Sequence uint64          `json:"sequence"`
	Kind     run.ControlKind `json:"kind"`
}

type behaviorModel struct {
	Process   string                   `json:"process"`
	Step      uint64                   `json:"step"`
	Index     uint32                   `json:"index"`
	Outcome   interaction.ModelOutcome `json:"outcome"`
	ToolCalls []behaviorToolDecision   `json:"tool_calls"`
}

type behaviorToolDecision struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitzero"`
}

func behaviorModelOf(call *ModelCall, path string) behaviorModel {
	value := behaviorModel{Process: path, Step: call.EffectID.Step, Index: call.EffectID.Index, Outcome: call.Settlement.Outcome}
	decisions := call.toolDecisions()
	value.ToolCalls = make([]behaviorToolDecision, len(decisions))
	for i, decision := range decisions {
		value.ToolCalls[i] = behaviorToolDecision{Name: decision.Name, Arguments: json.RawMessage(decision.Request().Input())}
	}
	return value
}

type behaviorTool struct {
	Process        string                  `json:"process"`
	Step           uint64                  `json:"step"`
	Index          uint32                  `json:"index"`
	ContinuationOf run.EffectPosition      `json:"continuation_of,omitzero"`
	Name           string                  `json:"name"`
	Arguments      json.RawMessage         `json:"arguments,omitzero"`
	Outcome        interaction.ToolOutcome `json:"outcome,omitzero"`
	Result         *behaviorToolResult     `json:"result,omitzero"`
}

type behaviorToolResult struct {
	Output  toolcontract.Output `json:"output"`
	IsError bool                `json:"is_error,omitzero"`
}

func behaviorToolOf(call ToolCall, path string) (behaviorTool, error) {
	value := behaviorTool{
		Process: path, Step: call.EffectID.Step, Index: call.EffectID.Index,
		Name: call.Call.Name, Arguments: json.RawMessage(call.Call.Request().Input()), Outcome: call.Outcome(),
	}
	if call.ContinuationOf.Valid() {
		if call.ContinuationOf.Process != call.EffectID.Process {
			return behaviorTool{}, fmt.Errorf("%w: tool continuation belongs to another process", ErrInvalidTrajectory)
		}
		value.ContinuationOf = call.ContinuationOf.Position()
	}
	if call.Settlement != nil && call.Settlement.Result != nil {
		result := call.Settlement.Result
		value.Result = &behaviorToolResult{Output: result.Output, IsError: result.IsError}
	}
	return value, nil
}

func projectBehavior(trajectory Trajectory, project eval.Projection[run.Payload, json.RawMessage]) (behaviorProjection, error) {
	output, err := projectOutput(trajectory.Termination(), project)
	if err != nil {
		return behaviorProjection{}, err
	}
	paths := trajectory.calls.paths
	projection := behaviorProjection{
		Termination: behaviorTerminationOf(trajectory.Termination()), Output: output,
		Processes: make([]behaviorProcess, 0, len(paths)),
		Steps:     make([]behaviorStep, 0, trajectory.treeUsage.CommittedSteps),
		Effects:   make([]behaviorEffect, 0, trajectory.treeUsage.PreparedEffects),
		Models:    make([]behaviorModel, len(trajectory.calls.models)),
		Tools:     make([]behaviorTool, len(trajectory.calls.tools)),
	}
	projection.foldLog(trajectory.log, paths)
	if len(paths) > 1 {
		projection.sortRecords()
	}
	for i, call := range trajectory.calls.models {
		projection.Models[i] = behaviorModelOf(call, paths[call.EffectID.Process])
	}
	for i, call := range trajectory.calls.tools {
		value, projectionErr := behaviorToolOf(*call, paths[call.EffectID.Process])
		if projectionErr != nil {
			return behaviorProjection{}, projectionErr
		}
		projection.Tools[i] = value
	}
	return projection, nil
}

// Reject invalid host data as a sample error before encoding the trajectory.
func projectOutput(termination run.Termination, project eval.Projection[run.Payload, json.RawMessage]) (json.RawMessage, error) {
	output, ok := termination.Output()
	if !ok {
		return nil, nil
	}
	encoded, err := project(output)
	if err != nil {
		return nil, fmt.Errorf("project output: %w", err)
	}
	if !jsontext.Value(encoded).IsValid() {
		return nil, fmt.Errorf("%w: output projection must return JSON", ErrInvalidSample)
	}
	return encoded, nil
}

// foldLog projects processes, steps, effects and controls from the log by
// semantic process path.
func (b *behaviorProjection) foldLog(log run.Log, paths processPaths) {
	processes := make(map[run.ProcessID]int)
	effects := make(map[run.EffectID]int)
	controlCounts := make(map[run.ProcessID]uint64)
	control := func(id run.ProcessID, kind run.ControlKind) {
		controlCounts[id]++
		b.Controls = append(b.Controls, behaviorControl{Process: paths[id], Sequence: controlCounts[id], Kind: kind})
	}
	settle := func(id run.EffectID, status run.SettlementStatus) {
		b.Effects[effects[id]].Status = status
		if status != run.SettlementStatusUnknown {
			delete(effects, id)
		}
	}
	for _, entry := range log.Entries {
		if start, ok := entry.Start(); ok {
			processes[start.Process] = len(b.Processes)
			b.Processes = append(b.Processes, behaviorProcess{Path: paths[start.Process], Program: start.Program.Name()})
		}
		switch record := entry.Record.(type) {
		case run.Spawned:
			settle(record.EffectID(), run.SettlementStatusSucceeded)
		case run.ChildCanceled:
			settle(record.EffectID(), run.SettlementStatusSucceeded)
			control(record.Process, run.ControlKindCancel)
		case run.Exited:
			b.Processes[processes[record.Process]].Termination = behaviorTerminationOf(record.Termination)
			delete(processes, record.Process)
		case run.Stepped:
			b.Steps = append(b.Steps, behaviorStep{Process: paths[record.Process], Step: record.Step, Kind: record.Transition.Kind()})
			for intent := range record.Intents() {
				effects[intent.ID] = len(b.Effects)
				b.Effects = append(b.Effects, behaviorEffect{Process: paths[intent.ID.Process], Step: intent.ID.Step, Index: intent.ID.Index, Target: intent.Effect.Target()})
			}
		case run.EffectSettled:
			settle(record.ID, record.Outcome.Status())
		case run.ControlRequested:
			control(record.Process, record.Kind)
		}
	}
}

// sortRecords puts every folded record set in its canonical order.
func (b *behaviorProjection) sortRecords() {
	slices.SortFunc(b.Processes, func(left, right behaviorProcess) int { return cmp.Compare(left.Path, right.Path) })
	slices.SortFunc(b.Steps, func(left, right behaviorStep) int {
		return cmp.Or(cmp.Compare(left.Process, right.Process), cmp.Compare(left.Step, right.Step))
	})
	slices.SortFunc(b.Effects, func(left, right behaviorEffect) int {
		return cmp.Or(cmp.Compare(left.Process, right.Process), cmp.Compare(left.Step, right.Step), cmp.Compare(left.Index, right.Index))
	})
	slices.SortFunc(b.Controls, func(left, right behaviorControl) int {
		return cmp.Or(cmp.Compare(left.Process, right.Process), cmp.Compare(left.Sequence, right.Sequence))
	})
}

// canonicalArguments reads arguments as the JSON document core assigns them,
// so blank arguments and an explicit empty object are the same call.
func canonicalArguments(arguments string) (json.RawMessage, error) {
	value := jsontext.Value(toolcontract.Request{Arguments: arguments}.Input())
	if err := value.Format(jsontext.ReorderRawObjects(true)); err != nil {
		return nil, err
	}
	return json.RawMessage(value), nil
}
