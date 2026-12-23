package run

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"time"

	"github.com/samber/lo"
)

const defaultCheckpointInterval uint64 = 1024
const defaultStoreTimeout = 30 * time.Second

type Config struct {
	Store           Store
	Build           Build
	ProgramResolver ProgramResolver
	ProcessAdmitter ProcessAdmitter
	// Deltas receives best-effort increments: a full channel drops them, and
	// they never change committed results. Keep it open until Close returns.
	Deltas       chan<- Delta
	Budget       Budget
	TreeLimits   TreeLimits
	Capabilities CapabilitySet
	// Tree-wide snapshots cannot read an Execution during its Step. At this
	// interval, new Steps wait for existing Steps to drain; controls and
	// settlements stay live.
	CheckpointInterval uint64
	StoreTimeout       time.Duration
	// DispatchMiddlewares decorate every dispatcher Effect of every Program
	// this Runtime runs, root or child: its first dispatch, its redispatch
	// during recovery, and ReplayUnknownEffect. Framework Effects, such as a
	// child start, are not dispatched and never reach them. The first is
	// outermost and nil entries are skipped. The Runtime applies them for each
	// dispatch, so state shared across dispatches lives outside the Dispatcher
	// a middleware returns.
	DispatchMiddlewares []DispatchMiddleware
}

func (c Config) validate() error {
	switch {
	case lo.IsNil(c.Store):
		return errors.New("Store is required")
	case !c.Build.Valid():
		return fmt.Errorf("Build must be non-empty, trimmed UTF-8, and at most %d bytes", MaxDescriptionBytes)
	case c.ProgramResolver != nil && lo.IsNil(c.ProgramResolver):
		return errors.New("ProgramResolver is typed nil")
	case c.ProcessAdmitter != nil && lo.IsNil(c.ProcessAdmitter):
		return errors.New("ProcessAdmitter is typed nil")
	case c.StoreTimeout < 0:
		return errors.New("StoreTimeout must not be negative")
	default:
		return nil
	}
}

func (c Config) resolve() (Config, error) {
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	limits, err := c.TreeLimits.resolve()
	if err != nil {
		return Config{}, err
	}
	c.TreeLimits = limits
	c.CheckpointInterval = cmp.Or(c.CheckpointInterval, defaultCheckpointInterval)
	c.StoreTimeout = cmp.Or(c.StoreTimeout, defaultStoreTimeout)
	c.DispatchMiddlewares = slices.Clone(c.DispatchMiddlewares)
	return c, nil
}

// Runtime runs Programs of one Build against one Store. Its configuration never
// changes after New; only the registry of the trees it writes does.
type Runtime struct {
	config  Config
	store   boundedStore
	writers writerRegistry
}

func New(ctx context.Context, config Config) (*Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config, err := config.resolve()
	if err != nil {
		return nil, err
	}
	r := &Runtime{config: config}
	r.store = boundedStore{store: config.Store, timeout: config.StoreTimeout, writers: &r.writers}
	return r, nil
}

// Build returns the Build this Runtime runs, which binds the Programs it accepts.
func (r *Runtime) Build() Build { return r.config.Build }

// Start admits a root process and returns once its log owns it, detaching the
// work from ctx. Retrying with the same StartID and intent reconnects to the
// accepted process, and another intent is a [StartConflictError]. A duplicate
// Start never takes over another writer; [Runtime.Recover] does.
func (r *Runtime) Start[I, O any](ctx context.Context, program Program[I, O], request StartRequest[I]) (*Handle[O], error) {
	if !request.ID.Valid() {
		return nil, ErrInvalidStartID
	}
	input, err := program.Descriptor().EncodeInput(request.Input)
	if err != nil {
		return nil, err
	}
	handle, err := r.startErased(ctx, context.WithoutCancel(ctx), program.Erase(), StartRequest[Payload]{
		ID: request.ID, Input: input, Deadline: request.Deadline, RequireExisting: request.RequireExisting,
	})
	if err != nil {
		return nil, err
	}
	return (*Handle[O])(handle), nil
}

// Run waits for the result. When ctx is canceled the Runtime ends the process,
// as timed out if a deadline ended ctx, and Run returns once it has exited, so a
// TerminationGrace or a dispatch that ignores its context delays it. Without
// cancellation it can wait indefinitely for an answer or resolution of an
// unknown effect. When intervention is expected, use [Runtime.Start], follow
// committed changes with [Runtime.Watch] and call [Handle.Await] for the final
// result. An interrupted Run releases its local writer and returns a
// [WriterError] that carries the identity to inspect, or to recover when its
// Store failed.
func (r *Runtime) Run[I, O any](ctx context.Context, program Program[I, O], input I) (O, error) {
	var zero O
	payload, err := program.Descriptor().EncodeInput(input)
	if err != nil {
		return zero, err
	}
	handle, err := r.startErased(ctx, ctx, program.Erase(), StartRequest[Payload]{ID: foregroundStartID(), Input: payload})
	if err != nil {
		return zero, err
	}
	result, err := (*Handle[O])(handle).Await(ctx)
	if handle.writer != nil {
		<-handle.writer.done
		r.writers.remove(handle.writer)
	}
	if err != nil {
		if handle.writer != nil {
			return zero, handle.writer.interrupted(err)
		}
		return zero, err
	}
	return result.Output()
}

func (r *Runtime) startErased(ctx, work context.Context, program Program[Payload, Payload], request StartRequest[Payload]) (*Handle[Payload], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.validateProgram(program); err != nil {
		return nil, err
	}
	root := request.ID.Root()
	ctx, release, err := r.writers.claim(ctx, root)
	if err != nil {
		return nil, err
	}
	defer release()
	started := Started{Process: root, Program: program.Ref(), Input: request.Input, Budget: r.config.Budget, Capabilities: r.config.Capabilities, Limits: r.config.TreeLimits, At: recordedNow()}
	if !request.Deadline.IsZero() {
		started.Deadline = recordedTime(request.Deadline)
	}
	intent, err := started.IntentDigest()
	if err != nil {
		return nil, err
	}
	log, found, err := r.store.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if found {
		return r.reconnect(log, intent)
	}
	if request.RequireExisting {
		return nil, ErrTreeNotFound
	}
	admission := ProcessAdmission{start: request.ID, started: started, descriptor: program.descriptor}
	if admissionErr := admitProcess(ctx, r.config.ProcessAdmitter, admission); admissionErr != nil {
		return nil, admissionErr
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	execution, err := startExecution(program.definition, request.Input)
	if err != nil {
		return nil, err
	}
	return r.launch(ctx, work, program, execution, started, intent)
}

func (r *Runtime) launch(ctx, work context.Context, program Program[Payload, Payload], execution Execution, started Started, intent Digest) (*Handle[Payload], error) {
	root := started.Process
	state := newTreeState(started)
	writer := newTreeWriter(work, r, state)
	if err := writer.record(ctx, started, newActivation()); err != nil {
		writer.cancel()
		if isAppendConflict(err) {
			if current, exists, loadErr := r.store.load(ctx, root); loadErr == nil && exists {
				return r.reconnect(current, intent)
			}
		}
		return nil, writer.interrupted(err)
	}
	state.rootProcess.program, state.rootProcess.execution = program, execution
	return r.attach(writer)
}

func (r *Runtime) attach(writer *treeWriter) (*Handle[Payload], error) {
	handle := writer.newHandle(writer.state.rootProcess)
	if err := r.writers.add(writer); err != nil {
		writer.cancel()
		return nil, writer.interrupted(err)
	}
	return handle, nil
}

func (r *Runtime) reconnect(log Log, intent Digest) (*Handle[Payload], error) {
	state, err := log.fold(nil)
	if err != nil {
		return nil, err
	}
	started := state.rootProcess.started
	acceptedIntent, err := started.IntentDigest()
	if err != nil {
		return nil, err
	}
	if acceptedIntent != intent {
		return nil, &StartConflictError{Root: log.Root, Intent: acceptedIntent}
	}
	if local, ok := r.Process(log.Root); ok && local.Epoch() == state.epoch {
		return local, nil
	}
	return &Handle[Payload]{runtime: r, id: log.Root, program: started.Program, epoch: state.epoch}, nil
}

// Recover takes over the tree at root under a new writer Epoch, which fences
// the previous writer. Of several Runtimes that take over at once one succeeds
// and the others get [ErrEpochConflict]. It returns [ErrTreeActive] while this
// Runtime still writes the tree and [ErrTreeNotFound] when the Store holds no
// log for it.
// Every retained input, output and unaddressed Signal must satisfy its
// Program's Descriptor before the writer changes; [Runtime.VerifyRecovery]
// checks that without taking over.
func (r *Runtime) Recover[I, O any](ctx context.Context, program Program[I, O], root ProcessID) (*Handle[O], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.validateProgram(program.Erase()); err != nil {
		return nil, err
	}
	ctx, release, err := r.writers.claim(ctx, root)
	if err != nil {
		return nil, err
	}
	defer release()
	log, found, err := r.store.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if previous := r.writers.lookup(root); previous != nil && !previous.stopped() {
		return nil, ErrTreeActive
	}
	if !found {
		return nil, ErrTreeNotFound
	}
	state, err := restoreTree(ctx, r.config.ProgramResolver, program.Erase(), log)
	if err != nil {
		return nil, err
	}
	writer := newTreeWriter(context.WithoutCancel(ctx), r, state)
	if err = writer.record(ctx, newActivation()); err != nil {
		writer.cancel()
		return nil, writer.interrupted(err)
	}
	handle, err := r.attach(writer)
	return (*Handle[O])(handle), err
}

// VerifyRecovery reports whether Recover would accept log for program. It
// replays log exactly as Recover does but neither claims the tree nor activates
// a writer, so the current writer keeps its Epoch.
func (r *Runtime) VerifyRecovery[I, O any](ctx context.Context, program Program[I, O], log Log) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.validateProgram(program.Erase()); err != nil {
		return err
	}
	_, err := restoreTree(ctx, r.config.ProgramResolver, program.Erase(), log)
	return err
}

// Process returns a Handle for an unreaped process of a tree this Runtime
// holds: one it started or recovered, until ReleaseTree or the end of Run
// releases it. It reports false for any other tree; read such a tree through
// Inspect or History instead.
func (r *Runtime) Process(id ProcessID) (*Handle[Payload], bool) {
	writer := r.writers.lookup(id.Root())
	if writer == nil {
		return nil, false
	}
	writer.mu.RLock()
	defer writer.mu.RUnlock()
	p := writer.state.lookup(id)
	if p == nil {
		return nil, false
	}
	return writer.newHandle(p), true
}

// Inspect projects the tree's recovery segment from the Store, so it reports the
// newest state any writer acknowledged, including trees another Runtime writes.
// A missing root returns ErrTreeNotFound.
func (r *Runtime) Inspect(ctx context.Context, root ProcessID) (TreeInspection, error) {
	state, err := r.store.committedState(ctx, root)
	if err != nil {
		return TreeInspection{}, err
	}
	return state.inspect(), nil
}

// Watch yields the current committed inspection, then one inspection per new
// Store.Read snapshot until the root exits. A slow reader may skip intermediate
// heads. Reads start at the previous head and require no writer ownership.
func (r *Runtime) Watch(ctx context.Context, root ProcessID) iter.Seq2[TreeInspection, error] {
	return func(yield func(TreeInspection, error) bool) {
		err := r.watch(ctx, root, func(state *treeState) bool { return yield(state.inspect(), nil) })
		if err != nil {
			yield(TreeInspection{}, err)
		}
	}
}

func (r *Runtime) watch(ctx context.Context, root ProcessID, visit func(*treeState) bool) error {
	state, err := r.store.committedState(ctx, root)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !visit(state) || state.rootProcess.exited() {
		return nil
	}
	for entries, readErr := range r.segments(ctx, root, state.head, openEnded) {
		if readErr != nil {
			return readErr
		}
		if err = state.advance(entries, nil); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if !visit(state) {
			break
		}
	}
	return nil
}

// Follow yields root's committed entries after the given LSN, across writers
// and recovery. A terminal tree may acquire later writer epochs without another
// Exit, so the first pull fixes its committed head as the endpoint; further
// recovery cannot extend it. Following an active tree ends after the snapshot
// containing the root's exit. Local commits wake readers; other writers are
// polled, with each read starting after the last delivered position.
func (r *Runtime) Follow(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		through, err := r.terminalHead(ctx, root, after)
		if err != nil {
			yield(Entry{}, err)
			return
		}
		for entries, err := range r.segments(ctx, root, after, through) {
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

func (r *Runtime) terminalHead(ctx context.Context, root ProcessID, position LSN) (LSN, error) {
	state, err := r.store.committedState(ctx, root)
	if err != nil {
		return 0, err
	}
	if position > state.head {
		return 0, ErrPositionConflict
	}
	if state.rootProcess.exited() {
		return state.head, nil
	}
	return openEnded, nil
}

// Close stops every local writer and joins its work, leaving the logs to be
// recovered. No tree can start here afterwards.
func (r *Runtime) Close(ctx context.Context) error { return r.writers.close(ctx) }

// ReleaseTree joins an exited root's local writer before relinquishing it. A
// writer already stopped by Close can be released without a root Exit.
func (r *Runtime) ReleaseTree(ctx context.Context, root ProcessID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	writer := r.writers.lookup(root)
	if writer == nil {
		return ErrTreeNotFound
	}
	if !writer.stopped() && !writer.rootExited() {
		return ErrTreeActive
	}
	select {
	case <-writer.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !r.writers.remove(writer) {
		return ErrTreeNotFound
	}
	return nil
}

func (r *Runtime) validateProgram(program Program[Payload, Payload]) error {
	if !program.Valid() {
		return ErrInvalidProgram
	}
	if program.Ref().Build() != r.config.Build {
		return fmt.Errorf("%w: program build differs from runtime build", ErrInvalidProgram)
	}
	return nil
}

const remotePollInterval = 250 * time.Millisecond

func (r *Runtime) segments(ctx context.Context, root ProcessID, after, through LSN) iter.Seq2[[]Entry, error] {
	return func(yield func([]Entry, error) bool) {
		var poll *time.Timer
		for through == openEnded || after < through {
			var nextCommit <-chan struct{}
			if writer := r.writers.lookup(root); writer != nil {
				nextCommit = writer.commits.next()
			}
			entries, err := r.store.entries(ctx, root, after, through)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(entries) != 0 {
				after = entries[len(entries)-1].LSN
				terminal := through != openEnded || slices.ContainsFunc(entries, func(entry Entry) bool {
					exit, ok := entry.Record.(Exited)
					return ok && exit.Process == root
				})
				if !yield(entries, nil) || terminal {
					return
				}
			}
			if poll == nil {
				poll = time.NewTimer(remotePollInterval)
				defer poll.Stop()
			} else {
				poll.Reset(remotePollInterval)
			}
			select {
			case <-ctx.Done():
				yield(nil, ctx.Err())
				return
			case <-nextCommit:
			case <-poll.C:
			}
		}
	}
}

// Answered reports whether wait already admitted exactly this answer, so a
// caller can confirm a delivery whose acknowledgment was lost without sending
// it twice. A different answer to the same wait is ErrSignalConflict.
func (r *Runtime) Answered(ctx context.Context, process ProcessID, wait WaitKey, answer Payload) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !process.Valid() {
		return false, ErrInvalidIdentity
	}
	if !wait.Valid() {
		return false, ErrSignalRejected
	}
	if !answer.Valid() {
		return false, ErrInvalidPayload
	}
	receipts, _, err := r.store.receipts(ctx, process)
	if err != nil {
		return false, err
	}
	return receipts.confirmAnswer(wait, answer.digest())
}

// History reads the complete log of root's tree, for projections that need
// facts a checkpoint no longer carries, such as settled tool rounds.
func (r *Runtime) History(ctx context.Context, root ProcessID) (Log, error) {
	log, _, err := r.store.history(ctx, root, openEnded, nil)
	return log, err
}

// Fold reads a complete history as Log.Walk does, then keeps a cursor on
// the same Store and root. Advance reads only new entries, including across
// writer takeovers. A failed visit invalidates the whole projection.
func (r *Runtime) Fold(ctx context.Context, root ProcessID, visit func(Entry, Inbox) error) (*Fold, error) {
	_, state, err := r.store.history(ctx, root, openEnded, visit)
	if err != nil {
		return nil, err
	}
	return &Fold{state: state, store: r.store}, nil
}
