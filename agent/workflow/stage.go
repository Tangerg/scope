package workflow

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	failureSuffixCaseUnknown      = "case_unknown"
	failureSuffixNotCompleted     = "not_completed"
	failureSuffixMaxItemsExceeded = "max_items_exceeded"
)

type StageKind string

const (
	StageKindInvalid   StageKind = ""
	StageKindTransform StageKind = "transform"
	StageKindCall      StageKind = "call"
	StageKindSwitch    StageKind = "switch"
	StageKindFork      StageKind = "fork"
	StageKindMap       StageKind = "map"
	StageKindLoop      StageKind = "loop"
)

// encodeConforming encodes a typed Stage value and holds it to the schema
// derived for its type, which a custom codec can still produce outside of.
func encodeConforming[T any](schema jsonschema.Schema, value T) (run.Payload, error) {
	payload, err := run.EncodePayload(value)
	if err != nil {
		return run.Payload{}, fmt.Errorf("encode: %w", err)
	}
	payload, err = payload.CheckedAgainst(schema)
	if err != nil {
		return run.Payload{}, fmt.Errorf("contract: %w", err)
	}
	return payload, nil
}

func (s StageKind) Valid() bool {
	return s == StageKindTransform || s == StageKindCall || s == StageKindSwitch || s == StageKindFork || s == StageKindMap || s == StageKindLoop
}

func (s StageKind) String() string { return enum.String(s) }

// TransformFunc is a bounded, deterministic, side-effect-free reduction. It
// runs inside the Step and is replayed on recovery, so it takes no context.
// External work, and computation long enough to need cancellation, belongs in
// a Call stage, whose child Process does it once as a recorded Effect.
type TransformFunc[I, O any] func(input I) (O, error)

type transformStage func(run.Payload) (run.Payload, error)

// Stage is an immutable operation in one Workflow definition. Values can only
// be constructed by this package, keeping the execution algebra closed.
type Stage struct {
	id           string
	kind         StageKind
	inputSchema  jsonschema.Schema
	outputSchema jsonschema.Schema
	transform    transformStage
	children     []stageChild
	selectCase   func(run.Payload) (string, error)
	fanout       fanoutStage
	loop         loopStage
}

// CallConfig declares one exact child Program and its non-renewable
// Framework resource allocation.
type CallConfig struct {
	ID    string
	Child run.ChildBinding
}

// Transform constructs one typed pure Stage. JSON schemas derived from I and O
// remain the authoritative erased boundary used by the Workflow definition.
func Transform[I, O any](id string, transform TransformFunc[I, O]) (Stage, error) {
	if !run.QualifiedName(id).Valid() || transform == nil {
		return Stage{}, ErrInvalidStage
	}
	inputSchema, err := jsonschema.For[I]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: transform %q input schema: %w", ErrInvalidStage, id, err)
	}
	outputSchema, err := jsonschema.For[O]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: transform %q output schema: %w", ErrInvalidStage, id, err)
	}
	apply := func(input run.Payload) (run.Payload, error) {
		// The value's producer and Restore already hold it to this Stage's input.
		decoded, err := input.Decode[I]()
		if err != nil {
			return run.Payload{}, fmt.Errorf("transform %q decode input: %w", id, err)
		}
		output, err := transform(decoded)
		if err != nil {
			return run.Payload{}, fmt.Errorf("transform %q: %w", id, err)
		}
		erased, err := encodeConforming(outputSchema, output)
		if err != nil {
			return run.Payload{}, fmt.Errorf("transform %q output: %w", id, err)
		}
		return erased, nil
	}
	return Stage{
		id: id, kind: StageKindTransform,
		inputSchema: inputSchema, outputSchema: outputSchema, transform: apply,
	}, nil
}

// Call constructs one managed child-Process Stage. No child Process is created
// until the Workflow Execution returns a Framework NewChildStartEffect Effect.
func Call(config CallConfig) (Stage, error) {
	binding := config.Child
	if !run.QualifiedName(config.ID).Valid() || !binding.Valid() {
		return Stage{}, ErrInvalidStage
	}
	descriptor := binding.Program.Descriptor()
	return Stage{
		id: config.ID, kind: StageKindCall,
		inputSchema: descriptor.InputSchema(), outputSchema: descriptor.OutputSchema(),
		children: []stageChild{{binding: binding}},
	}, nil
}

func (s Stage) Valid() bool { return s.kind.Valid() }

// follows reports whether s accepts exactly what previous produces, the one
// rule joining adjacent Stages.
func (s Stage) follows(previous Stage) bool {
	return s.inputSchema.Equal(previous.outputSchema)
}

// stageChild is one binding in declaration order. Only Switch cases and Fork
// branches have names; a Map binds one program for all item indices.
type stageChild struct {
	id      string
	binding run.ChildBinding
}

func namedChildren[T SwitchCase | ForkBranch](id string, declared []T, input, output jsonschema.Schema) ([]stageChild, error) {
	children := make([]stageChild, len(declared))
	names := make(map[string]struct{}, len(declared))
	for index, declaration := range declared {
		config := CallConfig(declaration)
		child := stageChild{id: config.ID, binding: config.Child}
		if !run.QualifiedName(child.id).Valid() || !child.binding.Valid() {
			return nil, fmt.Errorf("%w: stage %q child at index %d", ErrInvalidStage, id, index)
		}
		if _, duplicate := names[child.id]; duplicate {
			return nil, fmt.Errorf("%w: stage %q has duplicate child %q", ErrInvalidStage, id, child.id)
		}
		descriptor := child.binding.Program.Descriptor()
		if !output.Valid() {
			output = descriptor.OutputSchema()
		}
		if !input.Equal(descriptor.InputSchema()) || !output.Equal(descriptor.OutputSchema()) {
			return nil, fmt.Errorf("%w: stage %q child %q schema mismatch", ErrInvalidStage, id, child.id)
		}
		names[child.id] = struct{}{}
		children[index] = child
	}
	return children, nil
}

func (s Stage) caseBinding(id string) (run.ChildBinding, bool) {
	for _, child := range s.children {
		if child.id == id {
			return child.binding, true
		}
	}
	return run.ChildBinding{}, false
}

func (s Stage) prepareFanoutInput(ctx context.Context, input run.Payload) (*fanoutInput, error) {
	if s.kind == StageKindMap {
		return s.fanout.mapping.prepareInput(ctx, input)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &fanoutInput{count: uint32(len(s.children)), item: func(uint32) (run.Payload, error) { return input, nil }}, nil
}

// A Map names each invocation by input position; a Fork uses the declared branch ID.
func (s Stage) fanoutMember(index uint32) (stageChild, bool) {
	if s.kind == StageKindMap {
		return stageChild{id: strconv.FormatUint(uint64(index), 10), binding: s.children[0].binding}, true
	}
	if uint64(index) >= uint64(len(s.children)) {
		return stageChild{}, false
	}
	return s.children[index], true
}

func (s Stage) fanoutChild(index uint32) (stageChild, run.ChildKey, error) {
	member, found := s.fanoutMember(index)
	if !found {
		return stageChild{}, run.ChildKey{}, ErrInvalidExecutionState
	}
	key, err := workflowChildKey(string(s.kind), s.id, member.id)
	return member, key, err
}

func (s Stage) fanoutSpec(ctx context.Context, source *fanoutInput, index uint32) (run.ChildSpec, error) {
	input, err := source.itemAt(ctx, index)
	if err != nil {
		return run.ChildSpec{}, err
	}
	member, key, err := s.fanoutChild(index)
	if err != nil {
		return run.ChildSpec{}, err
	}
	return member.binding.Spec(key, input)
}

func (s Stage) fanoutMemberLabel(index uint32) string {
	member, present := s.fanoutMember(index)
	if !present {
		panic("workflow: fanout diagnostic refers to an absent member")
	}
	return s.kind.fanoutMemberNoun() + " " + member.id
}

func (s Stage) fanoutFailureCode(suffix string) string {
	return s.failureCode(s.kind.fanoutMemberNoun() + "_" + suffix)
}

func (s Stage) failureCode(suffix string) string {
	return fmt.Sprintf("workflow.%s.%s", string(s.kind), suffix)
}

// fanoutMemberNoun names one member of a fan-out Stage of this kind.
func (s StageKind) fanoutMemberNoun() string {
	if s == StageKindFork {
		return "branch"
	}
	return "item"
}

// carriesCallbacks reports whether this Stage runs opaque Host code, whose
// identity a Program's Revision must cover; Call and Map only bind Programs.
func (s Stage) carriesCallbacks() bool {
	return s.kind != StageKindCall && s.kind != StageKindMap
}

func (s Stage) fanoutOutcome(index uint32, outcome run.Termination) (*run.Failure, run.Payload, error) {
	subject := string(s.kind) + " Stage " + s.id + " " + s.fanoutMemberLabel(index)
	return childOutcome(outcome, s.fanoutFailureCode, subject)
}

// childOutcome classifies a finished child that subject names: the Output it
// completed with, or the Failure that ends the Workflow. Single-child and
// fan-out bindings both decide with it and differ only in code and subject.
func childOutcome(outcome run.Termination, code func(suffix string) string, subject string) (*run.Failure, run.Payload, error) {
	if outcome.Status() != run.StatusCompleted {
		if failure, failed := outcome.Failure(); failed {
			return &failure, run.Payload{}, nil
		}
		failure, err := run.NewFailure(run.FailureKindExternal, code(failureSuffixNotCompleted), subject+" terminated with status "+outcome.Status().String())
		return &failure, run.Payload{}, err
	}
	// A validated Completed termination always carries Output.
	output, _ := outcome.Output()
	return nil, output, nil
}

func (s Stage) topology() StageTopology {
	projected := StageTopology{ID: s.id, Kind: s.kind, InputSchema: s.inputSchema, OutputSchema: s.outputSchema}
	var role BindingRole
	switch s.kind {
	case StageKindCall:
		role = BindingRoleCall
	case StageKindSwitch:
		role = BindingRoleCase
	case StageKindFork:
		role = BindingRoleBranch
	case StageKindMap:
		role = BindingRoleItem
		projected.MaxItems = s.fanout.mapping.maxItems
	case StageKindLoop:
		role = BindingRoleBody
		projected.MaxIterations = new(s.loop.maxIterations)
	}
	projected.WindowSize = s.fanout.windowSize
	for _, child := range s.children {
		projected.Bindings = append(projected.Bindings, child.topology(role))
	}
	return projected
}

func (s stageChild) topology(role BindingRole) BindingTopology {
	descriptor := s.binding.Program.Descriptor()
	return BindingTopology{Role: role, ID: s.id, ProgramRef: s.binding.Program.ProgramRef(),
		InputSchema: descriptor.InputSchema(), OutputSchema: descriptor.OutputSchema(),
		Budget: s.binding.Budget, Capabilities: s.binding.Capabilities}
}
