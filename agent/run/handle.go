package run

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

type Handle[O any] struct {
	runtime *Runtime
	writer  *treeWriter
	process *processState
	id      ProcessID
	program ProgramRef
	epoch   Epoch
}

func (h *Handle[O]) ID() ProcessID          { return h.id }
func (h *Handle[O]) ProgramRef() ProgramRef { return h.program }
func (h *Handle[O]) Epoch() Epoch           { return h.epoch }

// Owns reports whether this Handle's local writer owns the tree at head: the
// same tree, at head's writer Epoch, with the writer still running. Only an
// owner can admit input or controls for that head; a Handle whose tree another
// Runtime recovered, or whose writer Close stopped, cannot.
func (h *Handle[O]) Owns(head TreeInspection) bool {
	if h.writer == nil || head.Root != h.id.Root() || head.Epoch != h.epoch {
		return false
	}
	select {
	case <-h.writer.done:
		return false
	default:
		return true
	}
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
		if err != nil && h.writer != nil {
			h.writer.mu.RLock()
			failed := h.writer.failure != nil
			h.writer.mu.RUnlock()
			if failed {
				err = errors.Join(err, h.writer.stoppedError())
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
	if h.writer == nil {
		return true
	}
	h.writer.mu.RLock()
	process := h.writer.state.lookup(h.id)
	finished := process == nil || process.exited()
	h.writer.mu.RUnlock()
	if finished {
		return true
	}
	select {
	case <-h.writer.done:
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
	return h.control(ctx, h.id, controlCommand{kind: ControlKindPause, reason: reason})
}

// TryQuiesce pauses every live member in one commit and returns history up
// to that cut. It returns false without changing the tree if the observed
// head moved or a step, child start or external dispatch can still advance it.
// Unknown effects remain unknown and need no synthetic settlement.
func (h *Handle[O]) TryQuiesce(ctx context.Context, observed TreeInspection, reason string) (Log, bool, error) {
	if !h.id.IsRoot() || observed.Root != h.id || observed.Epoch != h.epoch || !ControlKindPause.admits(reason, "") {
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
	return h.control(ctx, h.id, controlCommand{kind: ControlKindResume})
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
	return h.control(ctx, request.Target, controlCommand{kind: ControlKindCancel, reason: request.Reason, correlationID: request.CorrelationID})
}

func (h *Handle[O]) Kill(ctx context.Context, reason string) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlKindKill, reason: reason})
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
	if h.writer != nil {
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
	case <-h.writer.done:
	case <-ctx.Done():
		return Result[O]{}, ctx.Err()
	}
	h.writer.mu.RLock()
	result := Result[O](h.process.result())
	h.writer.mu.RUnlock()
	if !result.Valid() {
		return Result[O]{}, h.writer.stoppedError()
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

func (h *Handle[O]) request(ctx context.Context, process ProcessID, operation command) (commandResponse, error) {
	if err := ctx.Err(); err != nil {
		return commandResponse{}, err
	}
	if h.writer == nil {
		return commandResponse{}, ErrProcessNotActive
	}
	request := commandRequest{process: process, command: operation, reply: make(chan commandResponse, 1), ctx: ctx}
	select {
	case h.writer.commands <- request:
	case <-h.writer.done:
		return commandResponse{}, h.writer.stoppedError()
	case <-ctx.Done():
		return commandResponse{}, ctx.Err()
	}
	select {
	case response := <-request.reply:
		return response, response.err
	case <-h.writer.done:
		select {
		case response := <-request.reply:
			return response, response.err
		default:
			return commandResponse{}, h.writer.stoppedError()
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
	return zero, &TerminationError{Process: r.process, Termination: r.termination}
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
	Process     ProcessID
	Termination Termination
}

func (t *TerminationError) Error() string {
	return fmt.Sprintf("run %s: %s", t.Process, t.Termination.Status())
}

// command is one Handle request applied by the tree owner. A recordingCommand
// answers with the records it commits; a replayCommand answers when the
// redispatched Effect settles.
type command interface{ command() }

type recordingCommand interface {
	command
	records(t *treeWriter, p *processState) ([]Record, error)
}

// The same receipt decision applies at the writer and after its last commit.
// Only the writer can turn new signals into records.
type signalCommand func(signalReceipts) ([]Signal, error)

func (signalCommand) command() {}

func (s signalCommand) records(t *treeWriter, p *processState) ([]Record, error) {
	fresh, err := s(p.receipts)
	if err != nil || len(fresh) == 0 {
		return nil, err
	}
	for index, signal := range fresh {
		if fresh[index], err = p.conformSignal(signal); err != nil {
			return nil, err
		}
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

func (c controlCommand) records(_ *treeWriter, p *processState) ([]Record, error) {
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

func (r resolveCommand) records(t *treeWriter, p *processState) ([]Record, error) {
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

type commandRequest struct {
	process ProcessID
	command command
	reply   chan commandResponse
	ctx     context.Context
}

type commandResponse struct {
	head     LSN
	accepted bool
	err      error
}
