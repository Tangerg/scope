package run

import (
	"errors"
	"fmt"
	"slices"
)

var (
	ErrInvalidConfig = errors.New("run: invalid runtime configuration")
	ErrClosed        = errors.New("run: runtime is closed")
	// ErrWriterStopped is the cause of a context canceled because the writer of
	// the tree in this Runtime stopped. The process itself is not canceled.
	ErrWriterStopped         = errors.New("run: local writer stopped")
	ErrProcessNotFound       = errors.New("run: process not found")
	ErrProcessNotActive      = errors.New("run: process has no active local writer")
	ErrProcessFinished       = errors.New("run: process has finished")
	ErrTreeActive            = errors.New("run: tree has an active local writer")
	ErrTreeNotFound          = errors.New("run: tree not found")
	ErrWaitNotPending        = errors.New("run: wait is not pending")
	ErrEffectNotPending      = errors.New("run: effect is not pending")
	ErrEffectReplayForbidden = errors.New("run: effect cannot be replayed under the same identity")
	ErrInvalidProcessControl = errors.New("run: invalid process control")
)

// ErrEffectOutcomeUnknown reports an Effect that recovery may not dispatch
// again, or whose next dispatch settled Unknown too.
var ErrEffectOutcomeUnknown = NewClassifiedError(FailureKindExternal, "runtime.effect.outcome_unknown", "run: effect outcome remains unknown")

// WriterError reports that the writer in this Runtime stopped before its tree
// exited, and where. It is also an [ErrProcessNotActive].
type WriterError struct {
	root    ProcessID
	epoch   Epoch
	head    LSN
	pending []EffectID
	cause   error
}

func (w *WriterError) Error() string {
	return fmt.Sprintf("run: writer for %s stopped at %d: %v", w.root, w.head, w.cause)
}

func (w *WriterError) Unwrap() error                { return w.cause }
func (w *WriterError) Is(target error) bool         { return target == ErrProcessNotActive }
func (w *WriterError) Root() ProcessID              { return w.root }
func (w *WriterError) Epoch() Epoch                 { return w.epoch }
func (w *WriterError) Head() LSN                    { return w.head }
func (w *WriterError) PendingEffectIDs() []EffectID { return slices.Clone(w.pending) }
