package run

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"time"
)

type Handle[O any] struct {
	runtime *Runtime
	tree    *treeRuntime
	process *processState
	id      ProcessID
	program ProgramRef
	epoch   Epoch
}

func typedHandle[O any](h *Handle[Payload]) *Handle[O] {
	return &Handle[O]{runtime: h.runtime, tree: h.tree, process: h.process, id: h.id, program: h.program, epoch: h.epoch}
}

func (h *Handle[O]) ID() ProcessID          { return h.id }
func (h *Handle[O]) ProgramRef() ProgramRef { return h.program }
func (h *Handle[O]) Epoch() Epoch           { return h.epoch }

// Writes reports whether this Handle's local writer committed head and can
// still act on it: the same tree, at head's writer Epoch, with the writer
// running. Only such a Handle can admit input or controls for that head;
// another Runtime that recovered the tree, or a writer Close stopped, cannot.
func (h *Handle[O]) Writes(head TreeInspection) bool {
	if h.tree == nil || head.Root != h.id.Root() || head.Epoch != h.epoch {
		return false
	}
	select {
	case <-h.tree.done:
		return false
	default:
		return true
	}
}

func (h *Handle[O]) Inspect(ctx context.Context) (TreeInspection, error) {
	return h.runtime.Inspect(ctx, h.id.Root())
}

// DeliverSignals admits signals to this process as one batch. It reports true
// when the batch admitted at least one new Signal, and false with a nil error
// when every Signal was already admitted with the same payload, so an exact
// retry after a lost acknowledgment is confirmed rather than repeated. Reusing
// a SignalID with a different wait or payload is ErrSignalConflict. Once this writer
// can no longer admit input, only an exact retry succeeds.
func (h *Handle[O]) DeliverSignals(ctx context.Context, signals ...Signal) (bool, error) {
	return h.deliver(ctx, signalBatch(slices.Clone(signals)).unadmitted)
}

func (h *Handle[O]) deliver(ctx context.Context, delivery signalCommand) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if h.admissionClosed() {
		err := h.committedSignals(ctx, delivery)
		if err != nil && h.tree != nil {
			h.tree.mu.RLock()
			failed := h.tree.failure != nil
			h.tree.mu.RUnlock()
			if failed {
				err = errors.Join(err, h.tree.failureError())
			}
		}
		return false, err
	}
	response, err := h.request(ctx, h.id, delivery)
	if err != nil && ctx.Err() == nil && h.admissionClosed() {
		if confirmation := h.committedSignals(ctx, delivery); confirmation != nil {
			return false, errors.Join(err, confirmation)
		}
		return false, nil
	}
	return response.accepted, err
}

func (h *Handle[O]) admissionClosed() bool {
	if h.tree == nil {
		return true
	}
	h.tree.mu.RLock()
	process := h.tree.state.lookup(h.id)
	finished := process == nil || process.exited()
	h.tree.mu.RUnlock()
	if finished {
		return true
	}
	select {
	case <-h.tree.done:
		return true
	default:
		return false
	}
}

// A stopped writer can acknowledge an exact retry from committed facts. It has
// no authority to admit another input, even if another writer has recovered it.
func (h *Handle[O]) committedSignals(ctx context.Context, delivery signalCommand) error {
	receipts, exited, err := h.runtime.receipts(ctx, h.id)
	if err != nil {
		return err
	}
	fresh, err := delivery(receipts)
	if err != nil || len(fresh) == 0 {
		return err
	}
	if exited {
		return ErrProcessFinished
	}
	return ErrProcessNotActive
}

// Answer delivers value to the pending Wait. An existing answer is confirmed
// by WaitKey even when DeliverSignals supplied its own SignalID. Changing that
// answer is ErrSignalConflict. A value the Wait rejects is ErrSignalRejected.
func (h *Handle[O]) Answer[A any](ctx context.Context, wait WaitKey, value A) error {
	if !wait.Valid() {
		return ErrSignalRejected
	}
	payload, err := EncodePayload(value)
	if err != nil {
		return err
	}
	signal, err := answerSignal(wait, payload)
	if err != nil {
		return err
	}
	_, err = h.deliver(ctx, func(receipts signalReceipts) ([]Signal, error) {
		if answered, conflict := receipts.confirmAnswer(wait, signal.receipt.PayloadDigest); conflict != nil || answered {
			return nil, conflict
		}
		return signalBatch{signal}.unadmitted(receipts)
	})
	return err
}

func answerSignal(wait WaitKey, payload Payload) (Signal, error) {
	return NewSignal(SignalConfig{ID: SignalID{identity{value: ComputeDigest([]byte(wait.String())).hex()}}, Wait: wait, Payload: payload})
}

func (h *Handle[O]) Pause(ctx context.Context, reason string) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlPause, reason: reason})
}

// TryQuiesce pauses every live member in one commit and returns history up
// to that cut. It returns false without changing the tree if the observed
// head moved or a step, child start or external dispatch can still advance it.
// Unknown effects remain unknown and need no synthetic settlement.
func (h *Handle[O]) TryQuiesce(ctx context.Context, observed TreeInspection, reason string) (Log, bool, error) {
	if !h.id.IsRoot() || observed.Root != h.id || observed.Epoch != h.epoch || !ControlPause.admits(reason, "") {
		return Log{}, false, ErrInvalidProcessControl
	}
	reply, err := h.request(ctx, h.id, quiesceCommand{head: observed.Head, reason: reason})
	if err != nil || reply.head == 0 {
		return Log{}, false, err
	}
	history, _, err := h.runtime.history(ctx, h.id, reply.head, nil)
	return history, err == nil, err
}

func (h *Handle[O]) Resume(ctx context.Context) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlResume})
}

// Cancellation identifies a process in the handle's subtree. The optional
// CorrelationID is a host identity token carried through the durable outcome.
type Cancellation struct {
	Target        ProcessID
	Reason        string
	CorrelationID string
}

// Cancel resolves the target on the tree command queue after earlier commits.
func (h *Handle[O]) Cancel(ctx context.Context, request Cancellation) error {
	return h.control(ctx, request.Target, controlCommand{kind: ControlCancel, reason: request.Reason, correlationID: request.CorrelationID})
}

func (h *Handle[O]) Kill(ctx context.Context, reason string) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlKill, reason: reason})
}

func (h *Handle[O]) control(ctx context.Context, target ProcessID, command controlCommand) error {
	if !h.id.Contains(target) {
		return fmt.Errorf("%w: target %q is outside process %q", ErrInvalidProcessControl, target, h.id)
	}
	if !command.kind.admits(command.reason, command.correlationID) {
		return fmt.Errorf("%w: invalid %s control", ErrInvalidProcessControl, command.kind)
	}
	_, err := h.request(ctx, target, command)
	return err
}

// ResolveUnknownEffect records the definite outcome the Host established for
// an Effect that settled Unknown. An exited process closed its history, so
// its Unknown Effects stay Unknown and resolution fails with
// ErrProcessFinished. A bound [ResolutionValidator] may reject the evidence,
// leaving the same Effect pending for a corrected resolution.
func (h *Handle[O]) ResolveUnknownEffect(ctx context.Context, id EffectID, outcome Settlement) error {
	if !outcome.Valid() || outcome.Status() == SettlementStatusUnknown {
		return fmt.Errorf("%w: a resolution must be a definite outcome", ErrInvalidSettlement)
	}
	if !h.id.Contains(id.Process) {
		return ErrEffectNotPending
	}
	_, err := h.request(ctx, id.Process, resolveCommand{position: id.Position(), outcome: outcome})
	return err
}

// ReplayUnknownEffect redispatches an Unknown Effect under its own identity.
// Only a ReplayPolicySameIdentity Effect of a running process may repeat.
func (h *Handle[O]) ReplayUnknownEffect(ctx context.Context, id EffectID) error {
	if !h.id.Contains(id.Process) {
		return ErrEffectNotPending
	}
	_, err := h.request(ctx, id.Process, replayCommand{position: id.Position()})
	return err
}

func (h *Handle[O]) Await(ctx context.Context) (Result[O], error) {
	if err := ctx.Err(); err != nil {
		return Result[O]{}, err
	}
	var result Result[O]
	var err error
	if h.tree != nil {
		result, err = h.awaitLocal(ctx)
	} else {
		result, err = h.awaitCommitted(ctx)
	}
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return Result[O]{}, err
	}
	return result, nil
}

func (h *Handle[O]) awaitLocal(ctx context.Context) (Result[O], error) {
	select {
	case <-h.process.done:
	case <-h.tree.done:
	case <-ctx.Done():
		return Result[O]{}, ctx.Err()
	}
	h.tree.mu.RLock()
	result := Result[O](h.process.result())
	h.tree.mu.RUnlock()
	if !result.Valid() {
		return Result[O]{}, h.tree.failureError()
	}
	return result, nil
}

// Only an idempotent Start on another writer returns a read-only Handle.
// Its root's Exit and usage come from the same committed snapshot.
func (h *Handle[O]) awaitCommitted(ctx context.Context) (Result[O], error) {
	var result Result[O]
	err := h.runtime.watch(ctx, h.id, func(state *treeState) bool {
		if !state.rootProcess.exited() {
			return true
		}
		result = Result[O](state.rootProcess.result())
		return false
	})
	return result, err
}

// Observe yields committed history after the given LSN and remains valid
// across recovery. A terminal tree may acquire later writer epochs without
// another Exit, so the first pull fixes its committed head as this
// observation's endpoint; further recovery cannot extend it. An active observation ends after the snapshot
// containing the root's exit. Local commits wake readers; other writers are
// polled, with each read starting after the last delivered position.
func (h *Handle[O]) Observe(ctx context.Context, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		through, err := h.terminalHead(ctx, after)
		if err != nil {
			yield(Entry{}, err)
			return
		}
		for entries, err := range h.runtime.follow(ctx, h.id.Root(), after, through) {
			if err != nil {
				yield(Entry{}, err)
				return
			}
			for _, entry := range entries {
				if err := ctx.Err(); err != nil {
					yield(Entry{}, err)
					return
				}
				if !yield(entry, nil) {
					return
				}
			}
		}
	}
}

func (h *Handle[O]) terminalHead(ctx context.Context, position LSN) (LSN, error) {
	state, err := h.runtime.committed(ctx, h.id.Root())
	if err != nil {
		return 0, err
	}
	if position > state.head {
		return 0, ErrCommitConflict
	}
	if state.rootProcess.exited() {
		return state.head, nil
	}
	return 0, nil
}

func (h *Handle[O]) request(ctx context.Context, process ProcessID, operation command) (commandResponse, error) {
	if err := ctx.Err(); err != nil {
		return commandResponse{}, err
	}
	if h.tree == nil {
		return commandResponse{}, ErrProcessNotActive
	}
	request := treeCommand{process: process, operation: operation, reply: make(chan commandResponse, 1), ctx: ctx}
	select {
	case h.tree.commands <- request:
	case <-h.tree.done:
		return commandResponse{}, h.tree.failureError()
	case <-ctx.Done():
		return commandResponse{}, ctx.Err()
	}
	select {
	case response := <-request.reply:
		return response, response.err
	case <-h.tree.done:
		select {
		case response := <-request.reply:
			return response, response.err
		default:
			return commandResponse{}, h.tree.failureError()
		}
	case <-ctx.Done():
		return commandResponse{}, ctx.Err()
	}
}

type Result[O any] struct {
	process     ProcessID
	startedAt   time.Time
	finishedAt  time.Time
	termination Termination
	usage       Usage
}

func (r Result[O]) Output() (O, error) {
	var zero O
	if !r.Valid() {
		return zero, errors.New("run: no terminal result")
	}
	if output, ok := r.termination.Output(); ok {
		return output.Decode[O]()
	}
	return zero, &TerminationError{ID: r.process, Termination: r.termination}
}

func (r Result[O]) ProcessID() ProcessID     { return r.process }
func (r Result[O]) StartedAt() time.Time     { return r.startedAt }
func (r Result[O]) FinishedAt() time.Time    { return r.finishedAt }
func (r Result[O]) Termination() Termination { return r.termination }
func (r Result[O]) Usage() Usage             { return r.usage }

func (r Result[O]) Valid() bool {
	return r.process.Valid() && !r.startedAt.IsZero() && !r.finishedAt.IsZero() && r.termination.Valid()
}

type TerminationError struct {
	ID          ProcessID
	Termination Termination
}

func (t *TerminationError) Error() string {
	return fmt.Sprintf("run %s: %s", t.ID, t.Termination.Status())
}

// command is one Handle request applied by the tree owner. A recordingCommand
// answers with the records it commits; a replayCommand answers when the
// redispatched Effect settles.
type command interface{ command() }

type recordingCommand interface {
	command
	records(t *treeRuntime, p *processState) ([]Record, error)
}

// The same receipt decision applies at the writer and after its last commit.
// Only the writer can turn new signals into records.
type signalCommand func(signalReceipts) ([]Signal, error)

func (signalCommand) command() {}

func (s signalCommand) records(t *treeRuntime, p *processState) ([]Record, error) {
	fresh, err := s(p.receipts)
	if err != nil || len(fresh) == 0 {
		return nil, err
	}
	if err := p.admitSignals(fresh, t.state.limits); err != nil {
		return nil, err
	}
	records := make([]Record, len(fresh))
	for index, signal := range fresh {
		records[index] = SignalAdmitted{Process: p.started.Process, Signal: signal, At: recordedNow()}
	}
	return records, nil
}

type controlCommand struct {
	kind          ControlKind
	reason        string
	correlationID string
}

func (controlCommand) command() {}

func (c controlCommand) records(_ *treeRuntime, p *processState) ([]Record, error) {
	if err := p.admitControl(c.kind); err != nil {
		return nil, err
	}
	return []Record{ControlRequested{Process: p.started.Process, Kind: c.kind, Reason: c.reason, CorrelationID: c.correlationID, At: recordedNow()}}, nil
}

type quiesceCommand struct {
	head   LSN
	reason string
}

func (quiesceCommand) command() {}

type resolveCommand struct {
	position EffectPosition
	outcome  Settlement
}

func (resolveCommand) command() {}

func (r resolveCommand) records(t *treeRuntime, p *processState) ([]Record, error) {
	id := r.position.ID(p.started.Process)
	pending, err := t.unresolved(p, id)
	if err != nil {
		return nil, err
	}
	if err := p.validateResolution(pending, r.outcome); err != nil {
		return nil, err
	}
	return []Record{EffectSettled{ID: id, Outcome: r.outcome, At: recordedNow()}}, nil
}

type replayCommand struct{ position EffectPosition }

func (replayCommand) command() {}

type treeCommand struct {
	process   ProcessID
	operation command
	reply     chan commandResponse
	ctx       context.Context
}

type commandResponse struct {
	head     LSN
	accepted bool
	err      error
}
