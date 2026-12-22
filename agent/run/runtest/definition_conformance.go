package runtest

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
)

var (
	errConformanceValuesDiffer         = errors.New("runtest: conformance values differ")
	errConformanceExecutionsShareState = errors.New("runtest: executions share mutable state")
)

// DefinitionConformanceConfig supplies representative cases, not a proof that
// arbitrary Definition code never reads hidden input or performs I/O.
type DefinitionConformanceConfig struct {
	Definition  run.Definition
	Input       run.Payload
	InitialTurn run.Turn
	// FollowingTurns exercises the original instance and each restored copy
	// through a representative multi-Step suffix.
	FollowingTurns []run.Turn
	RestoredCases  []ExecutionConformanceCase
	RejectedCases  []RejectedStepConformanceCase
}

// ExecutionConformanceCase continues a process that has committed a Step.
type ExecutionConformanceCase struct {
	Name           string
	Point          run.RestorePoint
	Turn           run.Turn
	FollowingTurns []run.Turn
}

// RejectedStepConformanceCase requires a stable domain classification instead
// of the generic execution.step.failed fallback. A Point without State rejects
// the first Step of a process started with its Input.
type RejectedStepConformanceCase struct {
	Name  string
	Point run.RestorePoint
	Turn  run.Turn
	// FailureKind and FailureCode are the exact persisted classification.
	FailureKind run.FailureKind
	FailureCode string
}

// RunDefinitionConformance verifies descriptor stability, concurrent Start
// isolation, exact Snapshot/Restore, byte-equivalent Step results, and stable
// rejection classifications for the supplied representative cases. Like the
// Runtime, it takes the first Snapshot after a committed Step.
//
// All configured turns are validated before the Definition runs. Restore and
// Step inherit the test context; each Step receives a child context canceled
// when that call returns. RestoredCases and the fresh turns must
// describe successful Steps; RejectedCases describe domain violations and
// assert the exact Failure the Definition persists for them. Cancellation paths
// remain ordinary tests owned by the Definition implementation.
func RunDefinitionConformance(t *testing.T, config DefinitionConformanceConfig) {
	t.Helper()
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}

	t.Run("descriptor is stable", func(t *testing.T) {
		if err := verifyDescriptorStability(config.Definition); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("fresh executions are isolated and deterministic", func(t *testing.T) {
		if err := verifyFreshExecutions(t.Context(), config); err != nil {
			t.Fatal(err)
		}
	})
	for _, sample := range config.RestoredCases {
		t.Run("restored "+sample.Name, func(t *testing.T) {
			if err := verifyRestoredExecutions(t.Context(), config.Definition, sample); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, sample := range config.RejectedCases {
		t.Run("rejected "+sample.Name, func(t *testing.T) {
			if err := verifyRejectedStep(t.Context(), config.Definition, sample); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func (d DefinitionConformanceConfig) Validate() error {
	if lo.IsNil(d.Definition) {
		return errors.New("runtest: Definition conformance Definition is nil")
	}
	if !d.Input.Valid() {
		return errors.New("runtest: Definition conformance Input is invalid")
	}
	if err := validateConformanceTurns(d.InitialTurn, d.FollowingTurns...); err != nil {
		return fmt.Errorf("runtest: Definition conformance fresh Turn: %w", err)
	}
	restored := conformanceCaseNames{kind: "restored"}
	for index, sample := range d.RestoredCases {
		if err := restored.claim(index, sample.Name); err != nil {
			return err
		}
		if !sample.Point.State.Valid() {
			return fmt.Errorf("runtest: Definition conformance restored case %q has an invalid state", sample.Name)
		}
		if err := validateConformanceTurns(sample.Turn, sample.FollowingTurns...); err != nil {
			return fmt.Errorf("runtest: Definition conformance restored case %q Turn: %w", sample.Name, err)
		}
	}
	rejected := conformanceCaseNames{kind: "rejected"}
	for index, sample := range d.RejectedCases {
		if err := rejected.claim(index, sample.Name); err != nil {
			return err
		}
		if !sample.Point.State.Valid() && !sample.Point.Input.Valid() {
			return fmt.Errorf("runtest: Definition conformance rejected case %q has neither state nor input", sample.Name)
		}
		if err := validateConformanceTurns(sample.Turn); err != nil {
			return fmt.Errorf("runtest: Definition conformance rejected case %q Turn: %w", sample.Name, err)
		}
		if !sample.FailureKind.Valid() || !run.QualifiedName(sample.FailureCode).Valid() {
			return fmt.Errorf("runtest: Definition conformance rejected case %q must name the exact Failure kind and code", sample.Name)
		}
	}
	return nil
}

type conformanceCaseNames struct {
	kind  string
	names map[string]struct{}
}

func (c *conformanceCaseNames) claim(index int, name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return fmt.Errorf("runtest: Definition conformance %s case %d has an invalid name", c.kind, index)
	}
	if _, exists := c.names[name]; exists {
		return fmt.Errorf("runtest: Definition conformance %s case name %q is duplicated", c.kind, name)
	}
	if c.names == nil {
		c.names = make(map[string]struct{})
	}
	c.names[name] = struct{}{}
	return nil
}

// verifyRejectedStep opens a fresh Execution per attempt because a failed
// Step discards its instance. Repeating the attempt proves the classification
// is a function of the captured state and input rather than of one instance.
func verifyRejectedStep(
	ctx context.Context,
	definition run.Definition,
	sample RejectedStepConformanceCase,
) error {
	for attempt := range 2 {
		execution, err := openExecution(ctx, definition, sample.Point)
		if err != nil {
			return err
		}
		transition, stepErr := callStep(ctx, execution, sample.Turn)
		if stepErr == nil {
			return fmt.Errorf(
				"runtest: rejected case %q attempt %d returned Transition %v instead of a classified Failure",
				sample.Name, attempt, transition,
			)
		}
		failure, classified := run.StepFailure(stepErr)
		if !classified {
			return fmt.Errorf(
				"runtest: rejected case %q attempt %d returned an unclassified error, which the Runtime records as execution.step.failed: %w",
				sample.Name, attempt, stepErr,
			)
		}
		if failure.Kind() != sample.FailureKind || failure.Code() != sample.FailureCode {
			return fmt.Errorf(
				"runtest: rejected case %q attempt %d classified as %s/%s, want %s/%s",
				sample.Name, attempt,
				failure.Kind(), failure.Code(),
				sample.FailureKind, sample.FailureCode,
			)
		}
	}
	return nil
}

func validateConformanceTurns(first run.Turn, following ...run.Turn) error {
	for index, turn := range append([]run.Turn{first}, following...) {
		if !turn.Valid() {
			return fmt.Errorf("runtest: turn %d is invalid", index)
		}
	}
	return nil
}

// callConcurrently runs call twice at once so a Definition that shares
// unsynchronized state is exposed to the race detector and to divergence.
func callConcurrently[T any](call func() (T, error)) ([2]T, error) {
	var values [2]T
	var errs [2]error
	var group sync.WaitGroup
	for index := range values {
		group.Go(func() { values[index], errs[index] = call() })
	}
	group.Wait()
	return values, errors.Join(errs[:]...)
}

func verifyDescriptorStability(definition run.Definition) error {
	encoded, err := callConcurrently(func() ([]byte, error) {
		descriptor, err := callDescriptor(definition)
		if err != nil {
			return nil, err
		}
		return jsonv2.Marshal(descriptor)
	})
	if err != nil {
		return err
	}
	if !bytes.Equal(encoded[0], encoded[1]) {
		return fmt.Errorf("runtest: concurrent Descriptor results differ:\nfirst:  %s\nsecond: %s", encoded[0], encoded[1])
	}
	return nil
}

func verifyFreshExecutions(ctx context.Context, config DefinitionConformanceConfig) error {
	descriptorBefore, descriptorErr := callDescriptor(config.Definition)
	if descriptorErr != nil {
		return descriptorErr
	}
	checked, validationErr := descriptorBefore.AdmitInput(config.Input)
	if validationErr != nil {
		return fmt.Errorf("runtest: conformance Input does not satisfy Descriptor: %w", validationErr)
	}
	executions, err := callConcurrently(func() (run.Execution, error) {
		return callStart(config.Definition, checked)
	})
	if err != nil {
		return err
	}
	if pairErr := verifyExecutionPair(ctx,
		config.Definition,
		executions[0],
		executions[1],
		run.RestorePoint{Input: checked}, config.InitialTurn, config.FollowingTurns...,
	); pairErr != nil {
		return pairErr
	}
	descriptorAfter, descriptorErr := callDescriptor(config.Definition)
	if descriptorErr != nil {
		return descriptorErr
	}
	return requireEquivalent(
		"Descriptor before and after execution", descriptorBefore, descriptorAfter,
	)
}

func verifyRestoredExecutions(
	ctx context.Context,
	definition run.Definition,
	sample ExecutionConformanceCase,
) error {
	var pair [2]run.Execution
	for index := range pair {
		execution, err := callRestore(ctx, definition, sample.Point)
		if err != nil {
			return err
		}
		if err := requireState("restored state", sample.Point.State, execution); err != nil {
			return err
		}
		pair[index] = execution
	}
	return verifyExecutionPair(ctx, definition, pair[0], pair[1], sample.Point, sample.Turn, sample.FollowingTurns...)
}

func verifyExecutionPair(ctx context.Context, definition run.Definition, left, right run.Execution, point run.RestorePoint, turn run.Turn, following ...run.Turn) error {
	turns := append([]run.Turn{turn}, following...)
	for index, batch := range turns {
		terminal, err := verifyExecutionStep(ctx, definition, left, right, &point, batch)
		if err != nil {
			return err
		}
		if terminal && index < len(turns)-1 {
			return errors.New("runtest: a Turn follows a terminal Transition, which the Runtime never steps")
		}
	}
	return nil
}

// verifyExecutionStep reports whether the Step terminated. The Runtime never
// snapshots, restores or steps an Execution after a terminal Transition, so a
// Definition owes no state beyond it and the comparison ends there.
func verifyExecutionStep(
	ctx context.Context,
	definition run.Definition,
	left run.Execution,
	right run.Execution,
	point *run.RestorePoint,
	turn run.Turn,
) (bool, error) {
	if lo.IsNil(left) || lo.IsNil(right) {
		return false, errors.New("runtest: Definition returned a nil Execution")
	}
	recovered, err := openExecution(ctx, definition, *point)
	if err != nil {
		return false, err
	}
	transition, state, err := stepIsolatedPair(ctx, left, right, turn)
	if err != nil {
		return false, err
	}
	recoveredTransition, err := callStep(ctx, recovered, turn)
	if err != nil {
		return false, err
	}
	if checkErr := requireEquivalent("original versus recovered Step Transition", transition, recoveredTransition); checkErr != nil {
		return false, checkErr
	}
	if ends(transition) {
		return true, nil
	}
	if checkErr := requireState("original versus recovered resulting state", state, recovered); checkErr != nil {
		return false, checkErr
	}
	*point = RestorePoint(point.Input, state, turn.Process, UnconsumedEffects(*point, turn, transition)...)
	restored, err := callRestore(ctx, definition, *point)
	if err != nil {
		return false, err
	}
	return false, requireState("Snapshot/Restore state", state, restored)
}

func ends(transition run.Transition) bool {
	return transition.Kind() == run.TransitionKindComplete || transition.Kind() == run.TransitionKindFail
}

// RestorePoint supplies the kernel side of a hand-written conformance case.
// All outstanding positions belong to process, including queued completions.
func RestorePoint(input run.Payload, state run.ExecutionState, process run.ProcessID, effects ...run.EffectPosition) run.RestorePoint {
	checkpoint := run.ProcessCheckpoint{State: state, Started: run.Started{Process: process, Input: input}}
	checkpoint.Pending = make([]run.PendingCheckpoint, len(effects))
	for index, position := range effects {
		checkpoint.Pending[index].Position = position
	}
	return checkpoint.RestorePoint()
}

// UnconsumedEffects projects the outstanding positions after a successful
// Step. A Completion remains outstanding until the Step consumes its message;
// a child start never is, because its answer names the child.
func UnconsumedEffects(before run.RestorePoint, turn run.Turn, transition run.Transition) []run.EffectPosition {
	consumed := make(map[run.EffectID]struct{})
	for i, message := range turn.Messages.All {
		if uint32(i) == transition.Consumed() {
			break
		}
		if completion, ok := message.(run.Completion); ok {
			consumed[completion.Effect] = struct{}{}
		}
	}
	var remaining []run.EffectPosition
	for id := range before.Effects {
		if _, done := consumed[id]; !done {
			remaining = append(remaining, id.Position())
		}
	}
	for i, effect := range transition.Effects() {
		if _, start := effect.ChildStart(); !start {
			remaining = append(remaining, turn.EffectID(uint32(i)).Position())
		}
	}
	return remaining
}

// stepIsolatedPair steps right after left has settled into its resulting state,
// so a Step that mutates state shared with its sibling changes left again.
func stepIsolatedPair(ctx context.Context, left, right run.Execution, turn run.Turn) (run.Transition, run.ExecutionState, error) {
	fail := func(err error) (run.Transition, run.ExecutionState, error) {
		return run.Transition{}, run.ExecutionState{}, err
	}
	transition, err := callValidStep(ctx, left, turn)
	if err != nil {
		return fail(err)
	}
	var state run.ExecutionState
	if !ends(transition) {
		if state, err = callSnapshot(left); err != nil {
			return fail(err)
		}
	}
	sibling, err := callValidStep(ctx, right, turn)
	if err != nil {
		return fail(err)
	}
	if err := requireEquivalent("Step Transition", transition, sibling); err != nil {
		return fail(err)
	}
	if ends(transition) {
		return transition, state, nil
	}
	if err := requireState("Execution state after its sibling stepped", state, left); err != nil {
		if errors.Is(err, errConformanceValuesDiffer) {
			err = fmt.Errorf("%w: %w", errConformanceExecutionsShareState, err)
		}
		return fail(err)
	}
	if err := requireState("resulting Execution state", state, right); err != nil {
		return fail(err)
	}
	return transition, state, nil
}

// requireState compares want with the state execution captures now.
func requireState(label string, want run.ExecutionState, execution run.Execution) error {
	state, err := callSnapshot(execution)
	if err != nil {
		return err
	}
	return requireEquivalent(label, want, state)
}

func callValidStep(ctx context.Context, execution run.Execution, turn run.Turn) (run.Transition, error) {
	transition, err := callStep(ctx, execution, turn)
	if err != nil {
		return run.Transition{}, err
	}
	if err := validateTransition(transition, turn.Messages.Len()); err != nil {
		return run.Transition{}, err
	}
	return transition, nil
}

func validateTransition(transition run.Transition, messageCount int) error {
	if !transition.Valid() {
		return errors.New("runtest: Step returned an invalid Transition")
	}
	if uint64(transition.Consumed()) > uint64(messageCount) {
		return fmt.Errorf(
			"runtest: Step consumed %d messages from a prefix of %d",
			transition.Consumed(), messageCount,
		)
	}
	return nil
}

func requireEquivalent(label string, left, right any) error {
	leftData, err := jsonv2.Marshal(left, jsonv2.Deterministic(true))
	if err != nil {
		return fmt.Errorf("runtest: encode first %s: %w", label, err)
	}
	rightData, err := jsonv2.Marshal(right, jsonv2.Deterministic(true))
	if err != nil {
		return fmt.Errorf("runtest: encode second %s: %w", label, err)
	}
	if !bytes.Equal(leftData, rightData) {
		return fmt.Errorf("%w: %s:\nfirst:  %s\nsecond: %s", errConformanceValuesDiffer, label, leftData, rightData)
	}
	return nil
}

// contain runs one Host callback the way the Runtime does, so a panic reaches
// the suite as the CallbackPanicError a Runtime would report.
func contain[T any](operation string, call func() (T, error)) (value T, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			var zero T
			value, err = zero, &run.CallbackPanicError{Operation: operation, Value: recovered}
		}
	}()
	return call()
}

func callDescriptor(definition run.Definition) (run.Descriptor, error) {
	descriptor, err := contain("Definition.Descriptor", func() (run.Descriptor, error) { return definition.Descriptor(), nil })
	if err != nil {
		return run.Descriptor{}, err
	}
	if !descriptor.Valid() {
		return run.Descriptor{}, errors.New("runtest: Definition.Descriptor returned an invalid Descriptor")
	}
	return descriptor, nil
}

func callStart(definition run.Definition, input run.Payload) (run.Execution, error) {
	execution, err := contain("Definition.Start", func() (run.Execution, error) { return definition.Start(input) })
	if err != nil {
		return nil, fmt.Errorf("runtest: Definition.Start: %w", err)
	}
	if lo.IsNil(execution) {
		return nil, errors.New("runtest: Definition.Start returned a nil Execution")
	}
	return execution, nil
}

// openExecution mirrors recovery: a process without State starts again.
func openExecution(ctx context.Context, definition run.Definition, point run.RestorePoint) (run.Execution, error) {
	if !point.State.Valid() {
		return callStart(definition, point.Input)
	}
	return callRestore(ctx, definition, point)
}

func callRestore(ctx context.Context, definition run.Definition, point run.RestorePoint) (run.Execution, error) {
	execution, err := contain("Definition.Restore", func() (run.Execution, error) { return definition.Restore(ctx, point) })
	if err != nil {
		return nil, fmt.Errorf("runtest: Definition.Restore: %w", err)
	}
	if lo.IsNil(execution) {
		return nil, errors.New("runtest: Definition.Restore returned a nil Execution")
	}
	return execution, nil
}

func callStep(ctx context.Context, execution run.Execution, turn run.Turn) (run.Transition, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	transition, err := contain("Execution.Step", func() (run.Transition, error) { return execution.Step(ctx, turn) })
	if err != nil {
		return run.Transition{}, fmt.Errorf("runtest: Execution.Step: %w", err)
	}
	return transition, nil
}

func callSnapshot(execution run.Execution) (run.ExecutionState, error) {
	state, err := contain("Execution.Snapshot", execution.Snapshot)
	if err != nil {
		return run.ExecutionState{}, fmt.Errorf("runtest: Execution.Snapshot: %w", err)
	}
	if !state.Valid() {
		return run.ExecutionState{}, errors.New("runtest: Execution.Snapshot returned an invalid state")
	}
	return state, nil
}
