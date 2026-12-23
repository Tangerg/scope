package run

import (
	"errors"
	"fmt"
	"slices"
)

var (
	ErrInvalidConfig = errors.New("run: invalid runtime configuration")
	ErrClosed        = errors.New("run: runtime is closed")
	// ErrWriterStopped is the work context's cancellation cause when its local
	// writer ends. It does not declare cancellation of the durable Process.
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

// ErrEffectOutcomeUnknown reports an Effect whose result nobody established: a
// recovery that may not repeat it, or a replay that ended Unknown again.
var ErrEffectOutcomeUnknown = NewClassifiedError(FailureKindExternal, "runtime.effect.outcome_unknown", "run: effect outcome remains unknown")

// WriterError reports that a local writer stopped before its tree exited, so it
// is also an [ErrProcessNotActive]. It carries what recovery needs: the root, the
// writer's Epoch, the last acknowledged position and the Effects still pending
// there.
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
