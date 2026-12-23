package run

import (
	"context"
	"fmt"
	"slices"
)

// Handle addresses one process. It holds nothing but that address, so it stays
// usable across recovery, reaping and shutdown.
//
// A command needs the tree's writer in this Runtime. When there is none, or it
// stops before it decides, the log answers: [ErrProcessFinished] for a finished
// process, [ErrTreeNotFound] or [ErrProcessNotFound] for an unknown one, and
// success for an exact retry of admitted Signals. A command the log leaves open
// fails with [ErrProcessNotActive], a [WriterError] when the writer here stopped.
// An error reading the log leaves open whether the command was admitted.
type Handle[O any] struct {
	runtime *Runtime
	id      ProcessID
}

func (h *Handle[O]) ID() ProcessID { return h.id }

// DeliverSignals admits signals to this process as one batch. It reports true
// when the batch admitted at least one new Signal, and false with a nil error
// when every Signal was already admitted with the same payload, so an exact
// retry after a lost acknowledgment is confirmed rather than repeated. Reusing
// a SignalID with a different wait or payload is ErrSignalConflict.
func (h *Handle[O]) DeliverSignals(ctx context.Context, signals ...Signal) (bool, error) {
	response, err := h.request(ctx, h.id, signalCommand(signalBatch(slices.Clone(signals)).unadmitted))
	return response.accepted, err
}

// Answer delivers value to a pending Wait of this process or a descendant. An
// answer already admitted is confirmed even when DeliverSignals gave it its own
// SignalID. Changing that answer is ErrSignalConflict, a value the Wait rejects
// is ErrSignalRejected, and a Wait the process does not offer is
// ErrWaitNotPending.
func (h *Handle[O]) Answer[A any](ctx context.Context, wait WaitID, value A) error {
	if !wait.Valid() || !h.id.Contains(wait.Process) {
		return ErrWaitNotPending
	}
	payload, err := EncodePayload(value)
	if err != nil {
		return err
	}
	signal, err := answerSignal(wait.Key, payload)
	if err != nil {
		return err
	}
	_, err = h.request(ctx, wait.Process, signalCommand(func(receipts signalReceipts) ([]Signal, error) {
		if answered, conflict := receipts.confirmAnswer(wait.Key, signal.receipt.PayloadDigest); conflict != nil || answered {
			return nil, conflict
		}
		return signalBatch{signal}.unadmitted(receipts)
	}))
	return err
}

func answerSignal(wait WaitKey, payload Payload) (Signal, error) {
	return NewSignal(SignalConfig{ID: SignalID{identity{value: ComputeDigest([]byte(wait.String())).hex()}}, Wait: wait, Payload: payload})
}

// Pause holds this process and all its descendants, including children started
// later, before their next Step. Work already dispatched settles, and Signals
// are still admitted. A process asked to terminate is no longer held, and
// neither is anything below it, so that it can clean up.
func (h *Handle[O]) Pause(ctx context.Context, reason string) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlKindPause, reason: reason})
}

// TryQuiesce pauses the tree if it is at rest in the state observed shows. It
// reports false and changes nothing when the head has moved, or while a Step, a
// child start, a dispatch or a requested termination is still open. Unknown
// Effects do not count: they stay Unknown and need no synthetic settlement.
func (h *Handle[O]) TryQuiesce(ctx context.Context, observed TreeInspection, reason string) (bool, error) {
	if !h.id.IsRoot() || observed.Root != h.id {
		return false, fmt.Errorf("%w: quiescing needs a root Handle and an inspection of its tree", ErrInvalidProcessControl)
	}
	if !ControlKindPause.admits(reason, "") {
		return false, fmt.Errorf("%w: invalid pause reason", ErrInvalidProcessControl)
	}
	response, err := h.request(ctx, h.id, quiesceCommand{head: observed.Head, reason: reason})
	return response.accepted, err
}

// Resume ends the pause of this process. A descendant paused in its own right
// stays paused, and an ancestor's pause can only be ended there.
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

// Cancel ends the target as canceled, at once or within its Program's
// TerminationGrace. It resolves the target on the tree command queue after
// earlier commits and returns before the target exits. Canceling again changes
// nothing.
func (h *Handle[O]) Cancel(ctx context.Context, request Cancellation) error {
	return h.control(ctx, request.Target, controlCommand{kind: ControlKindCancel, reason: request.Reason, correlationID: request.CorrelationID})
}

// Kill ends the process and its descendants at once, without the
// TerminationGrace a cancellation leaves them.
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

// Await waits for the process to exit and its descendants to drain. It follows
// the log of a tree this Runtime does not write, including one it learns another
// Runtime took over, and reads the result of a reaped process there. When the
// writer here stops first, Await returns its [WriterError]. It checks ctx again
// before returning, so a concurrent completion cannot hide the caller's
// cancellation.
func (h *Handle[O]) Await(ctx context.Context) (Result[O], error) {
	if err := ctx.Err(); err != nil {
		return Result[O]{}, err
	}
	result, err := h.runtime.await(ctx, h.id)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return Result[O]{}, err
	}
	return Result[O](result), nil
}

func (h *Handle[O]) request(ctx context.Context, target ProcessID, operation command) (commandResponse, error) {
	if err := ctx.Err(); err != nil {
		return commandResponse{}, err
	}
	response := undecided(ErrProcessNotActive)
	if writer := h.runtime.writers.lookup(h.id.Root()); writer != nil {
		response = writer.request(ctx, target, operation)
	}
	if !response.undecided {
		return response, response.err
	}
	process, err := h.runtime.store.process(ctx, target)
	if err != nil {
		return commandResponse{}, err
	}
	if decided, verdict := process.decides(operation); decided {
		return commandResponse{}, verdict
	}
	return commandResponse{}, response.err
}
