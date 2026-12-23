package run

import (
	"context"
	"fmt"
	"slices"
)

// Handle addresses one process. It holds only the address, so it stays usable
// across recovery and shutdown.
//
// The writer of the tree in this Runtime decides a command. If there is none,
// or it stops first, the log decides: a finished process is an
// [ErrProcessFinished], an unknown one an [ErrTreeNotFound] or
// [ErrProcessNotFound], and an exact retry of admitted Signals succeeds.
// Anything else is an [ErrProcessNotActive], and a [WriterError] if the writer
// stopped. If reading the log fails, the command may have been admitted.
type Handle[O any] struct {
	runtime *Runtime
	id      ProcessID
}

func (h *Handle[O]) ID() ProcessID { return h.id }

// DeliverSignals admits signals as one batch. It returns true if at least one
// is new, and false if all of them had been admitted before with the same
// payload. A SignalID with another Wait or payload than before is an
// ErrSignalConflict.
func (h *Handle[O]) DeliverSignals(ctx context.Context, signals ...Signal) (bool, error) {
	response, err := h.request(ctx, h.id, signalCommand(signalBatch(slices.Clone(signals)).unadmitted))
	return response.accepted, err
}

// Answer delivers value to a Wait of this process or a descendant. Repeating an
// admitted answer succeeds, even one that DeliverSignals admitted under its own
// SignalID; changing it is an ErrSignalConflict. A value the Wait rejects is an
// ErrSignalRejected, and a Wait the process does not offer is an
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

// Pause holds this process and its descendants, including later ones, before
// their next Step. Dispatched Effects settle and Signals are admitted. A
// process that has been asked to terminate is not held, nor is anything below
// it.
func (h *Handle[O]) Pause(ctx context.Context, reason string) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlKindPause, reason: reason})
}

// TryQuiesce pauses the tree if its head is still the observed one and no Step,
// child start, dispatch, or requested termination is open. Otherwise it returns
// false and changes nothing. Unknown Effects are not open.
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

// Resume ends the pause of this process. Descendants and ancestors that were
// paused themselves stay paused.
func (h *Handle[O]) Resume(ctx context.Context) error {
	return h.control(ctx, h.id, controlCommand{kind: ControlKindResume})
}

// Cancellation names a process in the subtree of a Handle. The Termination
// carries the optional CorrelationID.
type Cancellation struct {
	Target        ProcessID
	Reason        string
	CorrelationID string
}

// Cancel ends the target as canceled, at once or within its TerminationGrace.
// It returns before the target exits. Canceling again changes nothing.
func (h *Handle[O]) Cancel(ctx context.Context, request Cancellation) error {
	return h.control(ctx, request.Target, controlCommand{kind: ControlKindCancel, reason: request.Reason, correlationID: request.CorrelationID})
}

// Kill ends the process and its descendants at once, without a
// TerminationGrace.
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

// ResolveUnknownEffect records the outcome a Host found for an Unknown Effect.
// A [ResolutionValidator] may reject it, which leaves the Effect Unknown. The
// Effects of an exited process stay Unknown, and resolving one is an
// ErrProcessFinished.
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

// ReplayUnknownEffect dispatches an Unknown Effect of a running process again
// under its ID. Its policy must be ReplayPolicySameIdentity.
func (h *Handle[O]) ReplayUnknownEffect(ctx context.Context, id EffectID) error {
	if !h.id.Contains(id.Process) {
		return ErrEffectNotPending
	}
	_, err := h.request(ctx, id.Process, replayCommand{position: id.Position()})
	return err
}

// Await waits for the process and its descendants to exit. It follows the log
// of a tree this Runtime does not write. If the writer in this Runtime stops
// first, Await returns its [WriterError]. If ctx is canceled, Await returns its
// error even if the process has exited.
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
