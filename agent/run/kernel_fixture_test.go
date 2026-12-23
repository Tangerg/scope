package run

import (
	"bytes"
	"context"
	"crypto/rand"
	jsonv2 "encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Tangerg/scope/jsonschema"
)

const kernelTestBuild Build = "kernel-contracts"
const kernelTestTimeout = 5 * time.Second

func kernelRuntime(t testing.TB, config Config) *Runtime {
	t.Helper()
	if config.Store == nil {
		config.Store = NewMemoryStore()
	}
	if config.Build == "" {
		config.Build = kernelTestBuild
	}
	runtime, err := New(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), kernelTestTimeout)
		defer cancel()
		if closeErr := runtime.Close(ctx); closeErr != nil {
			t.Error(closeErr)
		}
		if store, ok := config.Store.(*MemoryStore); ok {
			if _, benchmark := t.(*testing.B); !benchmark {
				checkStoredLogs(t, store)
			}
		}
	})
	return runtime
}

func checkStoredLogs(t testing.TB, store *MemoryStore) {
	t.Helper()
	store.mu.Lock()
	logs := maps.Clone(store.logs)
	store.mu.Unlock()
	for root, log := range logs {
		checkCheckpoints(t, Log{Root: root, Entries: log.after(0)})
	}
}

// checkCheckpoints proves that a Checkpoint can stand for the records before it:
// a recorded one equals its prefix folded, and a log cut wherever a Checkpoint
// may stand continues to the same tree.
func checkCheckpoints(t testing.TB, log Log) {
	t.Helper()
	whole := treeFacts(t, must(log.fold(nil)))
	prefix := newTreeState(log.Entries[0].Record.(Started))
	stride := 1 + len(log.Entries)/64
	for index, entry := range log.Entries {
		if recorded, ok := entry.Record.(Checkpoint); ok {
			for position, process := range materialized(t, prefix).Processes {
				if process.State.Valid() != recorded.Processes[position].State.Valid() {
					t.Fatalf("record %d of %s holds state for the wrong processes", entry.LSN, log.Root)
				}
				process.State = recorded.Processes[position].State
				if !bytes.Equal(wireOf(t, process), wireOf(t, recorded.Processes[position])) {
					t.Fatalf("record %d of %s:\n%s\nis not its prefix:\n%s", entry.LSN, log.Root, wireOf(t, recorded.Processes[position]), wireOf(t, process))
				}
			}
		}
		if _, err := prefix.fold(entry); err != nil {
			t.Fatal(err)
		}
		stand := Entry{LSN: entry.LSN, Epoch: entry.Epoch, Record: Checkpoint{}}
		if index%stride != 0 || !stand.belongsTo(log.Root) {
			continue
		}
		stand.Record = materialized(t, prefix)
		cut := Log{Root: log.Root, Entries: slices.Concat([]Entry{stand}, log.Entries[index+1:])}
		if resumed := treeFacts(t, must(cut.fold(nil))); !slices.EqualFunc(whole, resumed, bytes.Equal) {
			t.Fatalf("%s cut at record %d continues to\n%s\nnot to\n%s", log.Root, entry.LSN, bytes.Join(resumed, []byte("\n")), bytes.Join(whole, []byte("\n")))
		}
	}
}

func treeFacts(t testing.TB, state *treeState) [][]byte {
	t.Helper()
	facts := [][]byte{strconv.AppendUint(nil, state.startedProcesses, 10)}
	recorded := materialized(t, state)
	for index, p := range state.rootProcess.orderedSubtree() {
		facts = append(facts, wireOf(t, recorded.Processes[index]), wireOf(t, struct {
			Status    string
			Usage     Usage
			Allocated allocation
		}{p.status().String(), p.usage(), p.allocated}))
	}
	return facts
}

func wireOf(t testing.TB, value any) []byte {
	t.Helper()
	encoded, err := jsonv2.Marshal(value, jsonv2.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// materialized is the Checkpoint a writer records at state, read back from its
// wire form, with a stand-in for each opaque ExecutionState.
func materialized(t testing.TB, state *treeState) Checkpoint {
	t.Helper()
	var checkpoint Checkpoint
	for _, p := range state.rootProcess.orderedSubtree() {
		var opaque ExecutionState
		if p.stateful() {
			opaque = must(NewExecutionState("fixture", p.started.Input))
		}
		checkpoint.Processes = append(checkpoint.Processes, p.materialize(opaque))
	}
	kind, body, err := EncodeRecord(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	return must(DecodeRecord(kind, body)).(Checkpoint)
}

// compacted replaces log by the Checkpoint that stands for it.
func compacted(t testing.TB, log Log) Log {
	t.Helper()
	return Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: materialized(t, must(log.fold(nil)))}}}
}

func kernelDescriptor(t testing.TB, name string) Descriptor {
	t.Helper()
	schema := must(jsonschema.For[int]())
	return must(NewDescriptor(DescriptorConfig{Name: name, Description: "Exercise durable kernel contracts.", InputSchema: schema, OutputSchema: schema, SignalSchema: schema}))
}

func kernelWait() Wait {
	return Wait{Key: must(ParseWaitKey("input")), Question: must(EncodePayload("Continue?")), AnswerSchema: must(jsonschema.For[int]()), MaxAnswerBytes: 128}
}

type treeFixtureDefinition struct {
	descriptor Descriptor
	children   []Program[Payload, Payload]
	budget     Budget
	hold       bool
}

func (t *treeFixtureDefinition) Descriptor() Descriptor { return t.descriptor }

func (t *treeFixtureDefinition) Start(Payload) (Execution, error) {
	return &treeFixtureExecution{definition: t}, nil
}

func (t *treeFixtureDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	value, err := point.State.Decode[treeFixtureState]("test.tree")
	if err != nil {
		return nil, err
	}
	return &treeFixtureExecution{definition: t, state: value}, nil
}

type treeFixtureState struct {
	ChildStarted bool
	Exits        int
}

type treeFixtureExecution struct {
	definition *treeFixtureDefinition
	state      treeFixtureState
}

func (t *treeFixtureExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("test.tree", t.state)
}

func (t *treeFixtureExecution) Step(_ context.Context, turn Turn) (Transition, error) {
	if !t.state.ChildStarted && len(t.definition.children) > 0 {
		t.state.ChildStarted = true
		effects := make([]Effect, len(t.definition.children))
		for index, child := range t.definition.children {
			effects[index] = must(NewChildStartEffect(ChildSpec{Key: must(ParseChildKey("child-" + strconv.Itoa(index))), Program: child.Ref(), Input: must(EncodePayload(0)), Budget: t.definition.budget}))
		}
		return Yield(effects)
	}
	for _, message := range turn.Inbox.Messages() {
		if _, ok := message.(Exit); ok {
			t.state.Exits++
		}
	}
	if t.state.Exits < len(t.definition.children) {
		return Yield(nil)
	}
	if t.definition.hold {
		return Yield(nil, kernelWait())
	}
	return Complete(must(EncodePayload(t.state.Exits)))
}

func consuming(transition Transition, signals ...Signal) Transition {
	ids := make([]SignalID, len(signals))
	for index, signal := range signals {
		ids[index] = signal.ID()
	}
	return must(transition.ConsumeSignals(ids...))
}

func treeFixtureProgram(t testing.TB, runtime *Runtime, count int, holdRoot, holdChildren bool, budget Budget) Program[int, int] {
	t.Helper()
	child := must(runtime.Build().Bind[int, int](BindingConfig{Definition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.leaf"), hold: holdChildren}, Revision: "leaf", Configuration: holdChildren}))
	children := make([]Program[Payload, Payload], count)
	for index := range children {
		children[index] = child.Erase()
	}
	return treeFixtureParent(t, runtime, holdRoot, budget, children...)
}

func treeFixtureParent(t testing.TB, runtime *Runtime, hold bool, budget Budget, children ...Program[Payload, Payload]) Program[int, int] {
	t.Helper()
	return must(runtime.Build().Bind[int, int](BindingConfig{
		Definition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.parent"), children: children, budget: budget, hold: hold},
		Children:   children,
		Revision:   "parent",
		Configuration: struct {
			Count  int
			Hold   bool
			Budget Budget
		}{len(children), hold, budget},
	}))
}

func fixtureChild(parent ProcessID, name string) ProcessID {
	return must(parent.Child(must(ParseChildKey(name))))
}

func processAt(t testing.TB, view TreeInspection, id ProcessID) ProcessInspection {
	t.Helper()
	process, found := view.Process(id)
	if !found {
		t.Fatalf("%s is missing from its tree", id)
	}
	return process
}

type boundaryDefinition struct {
	descriptor Descriptor
	step       func(context.Context, Turn) (Transition, error)
}

func (b *boundaryDefinition) Descriptor() Descriptor { return b.descriptor }

func (b *boundaryDefinition) Start(Payload) (Execution, error) {
	return &boundaryExecution{step: b.step}, nil
}

func (b *boundaryDefinition) Restore(_ context.Context, point RestorePoint) (Execution, error) {
	if _, err := point.State.Decode[int]("test.boundary"); err != nil {
		return nil, err
	}
	return &boundaryExecution{step: b.step}, nil
}

type boundaryExecution struct {
	step func(context.Context, Turn) (Transition, error)
}

func (b *boundaryExecution) Step(ctx context.Context, turn Turn) (Transition, error) {
	return b.step(ctx, turn)
}

func (*boundaryExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("test.boundary", 0)
}

var (
	replayNever        = EffectPolicy{Replay: ReplayPolicyNever}
	replaySameIdentity = EffectPolicy{Replay: ReplayPolicySameIdentity}
)

func hostStartID() StartID { return StartID{Scope: "test", Key: rand.Text()} }

type typedFixtureDefinition struct {
	descriptor Descriptor
	starts     int
}

func (t *typedFixtureDefinition) Descriptor() Descriptor { return t.descriptor }

func (t *typedFixtureDefinition) Start(input Payload) (Execution, error) {
	t.starts++
	return &typedFixtureExecution{state: input}, nil
}

func (t *typedFixtureDefinition) Restore(ctx context.Context, point RestorePoint) (Execution, error) {
	return &typedFixtureExecution{state: point.State.Payload()}, nil
}

type typedFixtureExecution struct {
	state Payload
}

func (t *typedFixtureExecution) Step(context.Context, Turn) (Transition, error) {
	return Complete(t.state)
}

func (t *typedFixtureExecution) Snapshot() (ExecutionState, error) {
	return NewExecutionState("fixture", t.state)
}

func newTypedFixtureDefinition[T any](t *testing.T, name string) *typedFixtureDefinition {
	t.Helper()
	schema, err := jsonschema.For[T]()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := NewDescriptor(DescriptorConfig{
		Name: name, Description: "A typed edge contract test fixture.",
		InputSchema: schema, OutputSchema: schema,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &typedFixtureDefinition{descriptor: descriptor}
}

func unknownDispatch(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) {
	return NewSettlement(SettlementStatusUnknown, nullPayload)
}
