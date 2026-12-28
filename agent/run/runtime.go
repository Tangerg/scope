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

const (
	defaultCheckpointInterval uint64 = 1024
	defaultStoreTimeout              = 30 * time.Second
)

type Config struct {
	Store           Store
	Build           Build
	ProgramResolver ProgramResolver
	ProcessAdmitter ProcessAdmitter
	// Deltas receives the progress Dispatchers publish. A full channel drops
	// it. Keep the channel open until Close returns.
	Deltas       chan<- Delta
	Budget       Budget
	TreeLimits   TreeLimits
	Capabilities CapabilitySet
	// CheckpointInterval is the number of Steps of a tree between two
	// Checkpoints. Zero selects a default. New Steps of the tree wait for a
	// Checkpoint that is due.
	CheckpointInterval uint64
	StoreTimeout       time.Duration
	// DispatchMiddlewares decorate every dispatch of every Program: the first
	// one, one after recovery, and one of ReplayUnknownEffect. Effects that
	// start, signal, or cancel a child are not dispatched. The first middleware
	// is outermost, and nil ones are skipped. They are applied anew for each
	// dispatch, so state shared between dispatches lives outside the Dispatcher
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

// Runtime runs Programs of one Build with one Store.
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

func (r *Runtime) Build() Build { return r.config.Build }

// Start starts a root process and returns once the log holds it. The process
// does not depend on ctx. A retry with the same StartID and request returns the
// process already started, whichever Runtime writes it; a different request is
// a [StartConflictError]. A process without a writer needs [Runtime.Recover] to
// continue.
func (r *Runtime) Start[I, O any](ctx context.Context, program Program[I, O], request StartRequest[I]) (*Handle[O], error) {
	if !request.ID.Valid() {
		return nil, ErrInvalidStartID
	}
	input, err := program.Descriptor().EncodeInput(request.Input)
	if err != nil {
		return nil, err
	}
	if _, err := r.startErased(ctx, context.WithoutCancel(ctx), program.Erase(), StartRequest[Payload]{
		ID: request.ID, Input: input, Deadline: request.Deadline, RequireExisting: request.RequireExisting,
	}); err != nil {
		return nil, err
	}
	return &Handle[O]{runtime: r, id: request.ID.Root()}, nil
}

// Run starts a root process and waits for its output. If ctx is canceled, the
// Runtime cancels the process, or ends it as timed out if a deadline ended ctx,
// and Run returns once it has exited, which a TerminationGrace or a dispatch
// can delay.
//
// Run cannot answer a Wait or resolve an Unknown Effect; use [Runtime.Start]
// when that may be needed. An interrupted Run returns a [WriterError], which
// names the process.
func (r *Runtime) Run[I, O any](ctx context.Context, program Program[I, O], input I) (O, error) {
	var zero O
	payload, err := program.Descriptor().EncodeInput(input)
	if err != nil {
		return zero, err
	}
	id := foregroundStartID()
	writer, err := r.startErased(ctx, ctx, program.Erase(), StartRequest[Payload]{ID: id, Input: payload})
	if err != nil {
		return zero, err
	}
	result, err := (&Handle[O]{runtime: r, id: id.Root()}).Await(ctx)
	if writer != nil {
		<-writer.done
		r.writers.remove(writer)
	}
	if err == nil {
		return result.Output()
	}
	if _, stopped := errors.AsType[*WriterError](err); stopped || writer == nil {
		return zero, err
	}
	return zero, writer.interrupted(err)
}

func (r *Runtime) startErased(ctx, work context.Context, program Program[Payload, Payload], request StartRequest[Payload]) (*treeWriter, error) {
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
		return nil, log.confirmStart(intent)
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

func (r *Runtime) launch(ctx, work context.Context, program Program[Payload, Payload], execution Execution, started Started, intent Digest) (*treeWriter, error) {
	state := newTreeState(started)
	writer := newTreeWriter(work, r, state)
	if err := writer.record(ctx, started, newActivation()); err != nil {
		writer.cancel()
		if isAppendConflict(err) {
			if current, exists, loadErr := r.store.load(ctx, started.Process); loadErr == nil && exists {
				return nil, current.confirmStart(intent)
			}
		}
		return nil, writer.interrupted(err)
	}
	state.rootProcess.program, state.rootProcess.execution = program, execution
	if err := r.attach(writer); err != nil {
		return nil, err
	}
	return writer, nil
}

func (r *Runtime) attach(writer *treeWriter) error {
	if err := r.writers.add(writer); err != nil {
		writer.cancel()
		return writer.interrupted(err)
	}
	return nil
}

// Recover takes over the tree at root and continues it. The previous writer can
// append no more. If several Runtimes take over at once, one succeeds and the
// others get an [ErrEpochConflict]. While this Runtime writes the tree, Recover
// returns [ErrTreeActive], and for an unknown tree [ErrTreeNotFound].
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
	if previous := r.writers.lookup(root); previous != nil && previous.active() {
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
	if err = r.attach(writer); err != nil {
		return nil, err
	}
	return &Handle[O]{runtime: r, id: root}, nil
}

// VerifyRecovery reports whether Recover would accept log for program, without
// taking over the tree.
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

// Process returns the Handle of any process in the Store, whether or not this
// Runtime writes its tree. It does not check that the process exists.
func (r *Runtime) Process(id ProcessID) *Handle[Payload] {
	return &Handle[Payload]{runtime: r, id: id}
}

func (r *Runtime) await(ctx context.Context, id ProcessID) (Result[Payload], error) {
	if writer := r.writers.lookup(id.Root()); writer != nil {
		if process := writer.process(id); process != nil {
			result, err := writer.await(ctx, process)
			if !isAppendConflict(err) {
				return result, err
			}
		}
	}
	var process *processState
	err := r.watch(ctx, id.Root(), func(state *treeState) bool {
		process = state.lookup(id)
		return process != nil && !process.exited()
	})
	switch {
	case err != nil:
		return Result[Payload]{}, err
	case process != nil:
		return process.result(), nil
	default:
		reaped, err := r.store.process(ctx, id)
		return reaped.result, err
	}
}

// Inspect returns the newest committed state of the tree at root, whichever
// Runtime writes it. An unknown tree is an ErrTreeNotFound.
func (r *Runtime) Inspect(ctx context.Context, root ProcessID) (TreeInspection, error) {
	state, err := r.store.committedState(ctx, root)
	if err != nil {
		return TreeInspection{}, err
	}
	return state.inspect(), nil
}

// Watch yields the committed state of the tree at root, and then each newer
// state until the root exits. A slow reader skips states in between.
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

// Follow yields the committed entries of the tree at root after position after,
// whichever Runtime writes them, and ends with the root's exit. If the root has
// exited already, Follow ends at what is the head when it begins.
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

// Close stops the writers of this Runtime and waits for their work. The trees
// can be recovered elsewhere. The Runtime can start none afterwards.
func (r *Runtime) Close(ctx context.Context) error { return r.writers.close(ctx) }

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

// History returns the complete log of the tree at root.
func (r *Runtime) History(ctx context.Context, root ProcessID) (Log, error) {
	log, _, err := r.store.history(ctx, root, openEnded, nil)
	return log, err
}

// Fold reads the complete log of the tree at root as Log.Walk does, and returns
// a Fold that continues from its end.
func (r *Runtime) Fold(ctx context.Context, root ProcessID, visit func(Entry, Inbox) error) (*Fold, error) {
	_, state, err := r.store.history(ctx, root, openEnded, visit)
	if err != nil {
		return nil, err
	}
	return &Fold{state: state, store: r.store}, nil
}
