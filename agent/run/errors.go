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
	ErrEffectNotPending      = errors.New("run: effect is not pending")
	ErrEffectReplayForbidden = errors.New("run: effect cannot be replayed under the same identity")
	ErrEffectOutcomeUnknown  = errors.New("run: effect outcome remains unknown")
	ErrInvalidProcessControl = errors.New("run: invalid process control")
)

type WriterError struct {
	root    ProcessID
	epoch   Epoch
	head    LSN
	pending []EffectID
	cause   error
}

func (r *WriterError) Error() string {
	return fmt.Sprintf("run: writer for %s stopped at %d: %v", r.root, r.head, r.cause)
}

func (r *WriterError) Unwrap() error                { return r.cause }
func (r *WriterError) Root() ProcessID              { return r.root }
func (r *WriterError) Epoch() Epoch                 { return r.epoch }
func (r *WriterError) Head() LSN                    { return r.head }
func (r *WriterError) PendingEffectIDs() []EffectID { return slices.Clone(r.pending) }
