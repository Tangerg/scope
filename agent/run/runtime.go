package run

import (
	"cmp"
	"context"
	"fmt"
	"iter"
	"slices"
	"sync"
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
	Deltas          chan<- Delta
	Budget          Budget
	TreeLimits      TreeLimits
	Capabilities    CapabilitySet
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

type Runtime struct {
	store               Store
	build               Build
	resolver            ProgramResolver
	admitter            ProcessAdmitter
	deltas              chan<- Delta
	budget              Budget
	limits              TreeLimits
	capabilities        CapabilitySet
	checkpointInterval  uint64
	storeTimeout        time.Duration
	dispatchMiddlewares []DispatchMiddleware
	mu                  sync.RWMutex
	writers             map[ProcessID]*treeWriter
	starting            map[ProcessID]*startup
	closeDone           chan struct{}
}

func New(ctx context.Context, config Config) (*Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lo.IsNil(config.Store) || !config.Build.Valid() || config.ProgramResolver != nil && lo.IsNil(config.ProgramResolver) || config.ProcessAdmitter != nil && lo.IsNil(config.ProcessAdmitter) || config.StoreTimeout < 0 {
		return nil, ErrInvalidConfig
	}
	limits, err := config.TreeLimits.resolve()
	if err != nil {
		return nil, err
	}
	return &Runtime{
		store:               config.Store,
		build:               config.Build,
		resolver:            config.ProgramResolver,
		admitter:            config.ProcessAdmitter,
		deltas:              config.Deltas,
		budget:              config.Budget,
		limits:              limits,
		capabilities:        config.Capabilities,
		checkpointInterval:  cmp.Or(config.CheckpointInterval, defaultCheckpointInterval),
		storeTimeout:        cmp.Or(config.StoreTimeout, defaultStoreTimeout),
		dispatchMiddlewares: slices.Clone(config.DispatchMiddlewares),
		writers:             make(map[ProcessID]*treeWriter),
		starting:            make(map[ProcessID]*startup),
	}, nil
}

// Build returns the Build this Runtime runs, which binds the Programs it accepts.
func (r *Runtime) Build() Build {
	if r == nil {
		return ""
	}
	return r.build
}

func (r *Runtime) Start[I, O any](ctx context.Context, program Program[I, O], request StartRequest[I]) (*Handle[O], error) {
	if r == nil {
		return nil, ErrInvalidConfig
	}
	if !request.ID.Valid() {
		return nil, ErrInvalidStartID
	}
	input, err := program.Descriptor().EncodeInput(request.Input)
	if err != nil {
		return nil, err
	}
	handle, err := r.startErased(ctx, context.WithoutCancel(ctx), program.Erase(), StartRequest[Payload]{
		ID: request.ID, Input: input, RequireExisting: request.RequireExisting,
	})
	if err != nil {
		return nil, err
	}
	return (*Handle[O])(handle), nil
}

// Run waits for the result and stops local work when ctx is canceled.
// Without cancellation it can wait indefinitely for an answer or resolution
// of an unknown effect. When intervention is expected, use [Runtime.Start],
// follow committed changes with [Runtime.Watch] and call [Handle.Await] for
// the final result.
func (r *Runtime) Run[I, O any](ctx context.Context, program Program[I, O], input I) (O, error) {
	var zero O
	if r == nil {
		return zero, ErrInvalidConfig
	}
	payload, err := program.Descriptor().EncodeInput(input)
	if err != nil {
		return zero, err
	}
	handle, err := r.startErased(ctx, ctx, program.Erase(), StartRequest[Payload]{ID: foregroundStartID(), Input: payload})
	if err != nil {
		return zero, err
	}
	result, err := (*Handle[O])(handle).Await(ctx)
	// Run owns the anonymous writer; only Start and Recover transfer that
	// lifetime to a Handle. The durable log remains available for recovery.
	if handle.writer != nil {
		handle.writer.stop()
		<-handle.writer.done
		r.unpublish(handle.writer)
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
	claimed, release, err := r.claim(ctx, root)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx = claimed
	started := Started{Process: root, Program: program.Ref(), Input: request.Input, Budget: r.budget, Capabilities: r.capabilities, Limits: r.limits, At: recordedNow()}
	intent, err := started.IntentDigest()
	if err != nil {
		return nil, err
	}
	log, found, err := r.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if found {
		return r.reconnect(log, intent)
	}
	if request.RequireExisting {
		return nil, ErrTreeNotFound
	}
	admission := ProcessAdmission{start: request.ID, process: root, program: program.Ref(), descriptor: program.descriptor, budget: r.budget, capabilities: r.capabilities}
	if admissionErr := admitProcess(ctx, r.admitter, admission); admissionErr != nil {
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

// launch commits a new tree and starts its owner. Losing the commit race to
// another writer is not an error when that writer accepted the same intent.
func (r *Runtime) launch(ctx, work context.Context, program Program[Payload, Payload], execution Execution, started Started, intent Digest) (*Handle[Payload], error) {
	root := started.Process
	state := newTreeState(started)
	writer := newTreeWriter(work, r, state)
	if err := writer.record(ctx, started, Activated{}); err != nil {
		writer.cancel()
		if appendConflict(err) {
			if current, exists, loadErr := r.load(ctx, root); loadErr == nil && exists {
				return r.reconnect(current, intent)
			}
		}
		return nil, writer.interrupted(err)
	}
	p := state.rootProcess
	p.execution, p.program = execution, program
	if err := r.publish(writer); err != nil {
		writer.cancel()
		return nil, writer.interrupted(err)
	}
	handle := writer.handle(p)
	go writer.run()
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

func (r *Runtime) Recover[I, O any](ctx context.Context, program Program[I, O], root ProcessID) (*Handle[O], error) {
	if r == nil {
		return nil, ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.validateProgram(program.Erase()); err != nil {
		return nil, err
	}
	claimed, release, err := r.claim(ctx, root)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx = claimed
	previous := r.localWriter(root)
	if previous != nil {
		select {
		case <-previous.done:
		default:
			return nil, ErrTreeActive
		}
	}
	log, found, err := r.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrTreeNotFound
	}
	state, err := r.restore(ctx, program.Erase(), log)
	if err != nil {
		return nil, err
	}
	writer := newTreeWriter(context.WithoutCancel(ctx), r, state)
	if err := writer.record(ctx, Activated{}); err != nil {
		writer.cancel()
		return nil, err
	}
	if err := r.publish(writer); err != nil {
		writer.cancel()
		return nil, err
	}
	handle := writer.handle(state.rootProcess)
	go writer.run()
	return (*Handle[O])(handle), nil
}

// VerifyRecovery reports whether Recover would accept log for program. It
// replays log exactly as Recover does but neither claims the tree nor activates
// a writer, so the current writer keeps its Epoch.
func (r *Runtime) VerifyRecovery[I, O any](ctx context.Context, program Program[I, O], log Log) error {
	if r == nil {
		return ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.validateProgram(program.Erase()); err != nil {
		return err
	}
	_, err := r.restore(ctx, program.Erase(), log)
	return err
}

func (r *Runtime) localWriter(root ProcessID) *treeWriter {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.writers[root]
}

// Process returns a Handle for an unreaped process of a tree this Runtime
// holds: one it started or recovered, until ReleaseTree or the end of Run
// releases it. It reports false for any other tree; read such a tree through
// Inspect or History instead.
func (r *Runtime) Process(id ProcessID) (*Handle[Payload], bool) {
	if r == nil {
		return nil, false
	}
	writer := r.localWriter(id.Root())
	if writer == nil {
		return nil, false
	}
	writer.mu.RLock()
	defer writer.mu.RUnlock()
	p := writer.state.lookup(id)
	if p == nil {
		return nil, false
	}
	return writer.handle(p), true
}

// Inspect projects the tree's recovery segment from the Store, so it reports the
// newest state any writer acknowledged, including trees another Runtime writes.
// A missing root returns ErrTreeNotFound.
func (r *Runtime) Inspect(ctx context.Context, root ProcessID) (TreeInspection, error) {
	state, err := r.committedState(ctx, root)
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

// watch publishes only complete, admitted snapshots. The projection borrows
// the fold until it returns; subsequent committed entries advance that fold.
func (r *Runtime) watch(ctx context.Context, root ProcessID, visit func(*treeState) bool) error {
	state, err := r.committedState(ctx, root)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !visit(state) || state.rootProcess.exited() {
		return nil
	}
	for entries, readErr := range r.snapshots(ctx, root, state.head, 0) {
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
// recovery cannot extend it. Following an active tree ends after
// the snapshot containing the root's exit. Local commits wake readers; other
// writers are polled, with each read starting after the last delivered position.
func (r *Runtime) Follow(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		through, err := r.terminalHead(ctx, root, after)
		if err != nil {
			yield(Entry{}, err)
			return
		}
		for entries, err := range r.snapshots(ctx, root, after, through) {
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
	state, err := r.committedState(ctx, root)
	if err != nil {
		return 0, err
	}
	if position > state.head {
		return 0, ErrPositionConflict
	}
	if state.rootProcess.exited() {
		return state.head, nil
	}
	return 0, nil
}

func (r *Runtime) Close(ctx context.Context) error {
	if r == nil {
		return ErrInvalidConfig
	}
	r.mu.Lock()
	done := r.closeDone
	if done == nil {
		done = make(chan struct{})
		r.closeDone = done
		writers := make([]*treeWriter, 0, len(r.writers))
		for _, writer := range r.writers {
			writers = append(writers, writer)
		}
		pending := make([]*startup, 0, len(r.starting))
		for _, start := range r.starting {
			pending = append(pending, start)
			start.cancel()
		}
		go func() {
			for _, writer := range writers {
				writer.stop()
			}
			for _, writer := range writers {
				<-writer.done
			}
			for _, start := range pending {
				<-start.done
			}
			close(done)
		}()
	}
	r.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReleaseTree joins an exited root's local writer before relinquishing it. A
// writer already stopped by Close can be released without a root Exit.
func (r *Runtime) ReleaseTree(ctx context.Context, root ProcessID) error {
	if r == nil {
		return ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	writer := r.localWriter(root)
	if writer == nil {
		return ErrTreeNotFound
	}
	select {
	case <-writer.done:
	default:
		writer.mu.RLock()
		exited := writer.state.rootProcess.exited()
		writer.mu.RUnlock()
		if !exited {
			return ErrTreeActive
		}
	}
	select {
	case <-writer.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !r.unpublish(writer) {
		return ErrTreeNotFound
	}
	return nil
}

func (r *Runtime) claim(ctx context.Context, root ProcessID) (context.Context, func(), error) {
	if !root.IsRoot() {
		return nil, nil, ErrInvalidIdentity
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		r.mu.Lock()
		if r.closeDone != nil {
			r.mu.Unlock()
			return nil, nil, ErrClosed
		}
		pending := r.starting[root]
		if pending == nil {
			work, cancel := context.WithCancel(ctx)
			pending = &startup{done: make(chan struct{}), cancel: cancel}
			r.starting[root] = pending
			r.mu.Unlock()
			return work, func() {
				cancel()
				r.mu.Lock()
				delete(r.starting, root)
				close(pending.done)
				r.mu.Unlock()
			}, nil
		}
		r.mu.Unlock()
		select {
		case <-pending.done:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

func (r *Runtime) publish(writer *treeWriter) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closeDone != nil {
		return ErrClosed
	}
	r.writers[writer.state.root] = writer
	return nil
}

// unpublish removes writer unless a recovering writer has replaced it.
func (r *Runtime) unpublish(writer *treeWriter) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writers[writer.state.root] != writer {
		return false
	}
	delete(r.writers, writer.state.root)
	return true
}

func (r *Runtime) validateProgram(program Program[Payload, Payload]) error {
	if !program.Valid() {
		return ErrInvalidProgram
	}
	if program.Ref().Build() != r.build {
		return fmt.Errorf("%w: program build differs from runtime build", ErrInvalidProgram)
	}
	return nil
}

func (r *Runtime) load(ctx context.Context, root ProcessID) (Log, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.storeTimeout)
	defer cancel()
	type loaded struct {
		log   Log
		found bool
	}
	value, err := invokeCallback("Store.Load", func() (loaded, error) {
		log, found, err := r.store.Load(ctx, root)
		return loaded{log: log, found: found}, err
	})
	if err == nil && value.found && value.log.Root != root {
		return Log{}, false, ErrInvalidLog
	}
	return value.log, value.found, err
}

const remotePollInterval = 250 * time.Millisecond

// snapshots hands each reader a whole snapshot after the Store has released it.
// Capture the local wakeup before reading. A different writer can commit
// without waking this Runtime, even while the old writer is still attached.
func (r *Runtime) snapshots(ctx context.Context, root ProcessID, after, through LSN) iter.Seq2[[]Entry, error] {
	return func(yield func([]Entry, error) bool) {
		var poll *time.Timer
		for through == 0 || after < through {
			commit := r.localWriter(root).nextCommit()
			entries, err := r.readEntries(ctx, root, after, through)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(entries) != 0 {
				after = entries[len(entries)-1].LSN
				terminal := through != 0 || slices.ContainsFunc(entries, func(entry Entry) bool {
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
			case <-commit:
			case <-poll.C:
			}
		}
	}
}

// A zero through reads to the store snapshot's head.
func (r *Runtime) readEntries(ctx context.Context, root ProcessID, after, through LSN) ([]Entry, error) {
	var entries []Entry
	reached, err := r.scanUntil(ctx, root, after, func(entry Entry) (bool, error) {
		entries = append(entries, entry)
		return entry.LSN == through, nil
	})
	if err != nil {
		return nil, err
	}
	if through != 0 && !reached {
		return nil, ErrInvalidLog
	}
	return entries, nil
}

// scanUntil reports whether the reader reached its requested boundary.
// Exhausting the store snapshot alone does not prove a bounded read complete.
func (r *Runtime) scanUntil(ctx context.Context, root ProcessID, after LSN, visit func(Entry) (bool, error)) (bool, error) {
	if !root.IsRoot() {
		return false, ErrInvalidIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, r.storeTimeout)
	defer cancel()
	return invokeCallback("Store.Read", func() (bool, error) {
		next := after + 1
		for entry, err := range r.store.Read(ctx, root, after) {
			if err != nil {
				return false, err
			}
			if err := entry.admitAt(root, next); err != nil {
				return false, err
			}
			next++
			if reached, err := visit(entry); err != nil || reached {
				return reached, err
			}
		}
		return false, nil
	})
}

// Answered reports whether wait already admitted exactly this answer, so a
// caller can confirm a delivery whose acknowledgment was lost without sending
// it twice. A different answer to the same wait is ErrSignalConflict.
func (r *Runtime) Answered(ctx context.Context, process ProcessID, wait WaitKey, answer Payload) (bool, error) {
	if r == nil {
		return false, ErrInvalidConfig
	}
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
	receipts, _, err := r.receipts(ctx, process)
	if err != nil {
		return false, err
	}
	return receipts.confirmAnswer(wait, answer.digest())
}

// receipts reads a process's admitted Signals from the recovery segment,
// or from history once reaping has removed the process from that segment, so an
// acknowledged delivery stays acknowledged for the life of the log.
func (r *Runtime) receipts(ctx context.Context, process ProcessID) (signalReceipts, bool, error) {
	state, err := r.committedState(ctx, process.Root())
	if err != nil {
		return signalReceipts{}, false, err
	}
	if live := state.lookup(process); live != nil {
		return live.receipts, live.exited(), nil
	}
	subtree, started, found := state.reapedSubtree(process)
	if !found {
		return signalReceipts{}, false, ErrProcessNotFound
	}
	return r.reapedReceipts(ctx, process, subtree, started)
}

// reapedReceipts reads history only across the lifetime of the reaped subtree
// that contains process: from its Spawned record to its Exited record.
func (r *Runtime) reapedReceipts(ctx context.Context, process, subtree ProcessID, started LSN) (signalReceipts, bool, error) {
	var receipts signalReceipts
	found := false
	exited, err := r.scanUntil(ctx, process.Root(), started-1, func(entry Entry) (bool, error) {
		if entry.LSN == started {
			start, ok := entry.Record.(Spawned)
			if !ok || start.Process != subtree {
				return false, ErrInvalidLog
			}
		}
		switch record := entry.Record.(type) {
		case Spawned:
			if record.Process == process {
				if found {
					return false, ErrInvalidLog
				}
				found = true
			}
		case SignalAdmitted:
			if record.Process == process {
				if !found {
					return false, ErrInvalidLog
				}
				if err := receipts.admit(record.Signal); err != nil {
					return false, entry.rejected(err)
				}
				receipts.add(record.Signal.receipt, 1)
			}
		case Exited:
			if record.Process == process {
				return true, nil
			}
			if record.Process == subtree {
				// Only a complete subtree can establish a descendant never started.
				if !found {
					return false, ErrProcessNotFound
				}
				return false, ErrInvalidLog
			}
		}
		return false, nil
	})
	if err != nil {
		return signalReceipts{}, false, err
	}
	if !found || !exited {
		return signalReceipts{}, false, ErrInvalidLog
	}
	return receipts, true, nil
}

// committedState folds the recovery segment, the newest state any writer acknowledged.
func (r *Runtime) committedState(ctx context.Context, root ProcessID) (*treeState, error) {
	if r == nil {
		return nil, ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	log, found, err := r.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrTreeNotFound
	}
	return log.fold(nil)
}

// History reads the complete log of root's tree, for projections that need
// facts a checkpoint no longer carries, such as settled tool rounds.
func (r *Runtime) History(ctx context.Context, root ProcessID) (Log, error) {
	log, _, err := r.history(ctx, root, 0, nil)
	return log, err
}

// Fold reads a complete history as Log.Walk does, then keeps a cursor on
// the same Store and root. Advance reads only new entries, including across
// writer takeovers. A failed visit invalidates the whole projection.
func (r *Runtime) Fold(ctx context.Context, root ProcessID, visit func(Entry, Inbox) error) (*Fold, error) {
	_, state, err := r.history(ctx, root, 0, visit)
	if err != nil {
		return nil, err
	}
	return &Fold{state: &state, runtime: r}, nil
}

func (r *Runtime) history(ctx context.Context, root ProcessID, through LSN, visit func(Entry, Inbox) error) (Log, treeState, error) {
	if r == nil {
		return Log{}, treeState{}, ErrInvalidConfig
	}
	entries, err := r.readEntries(ctx, root, 0, through)
	if err != nil {
		return Log{}, treeState{}, err
	}
	if len(entries) == 0 {
		return Log{}, treeState{}, ErrTreeNotFound
	}
	history := Log{Root: root, Entries: entries}
	started, err := history.rootStarted()
	if err != nil {
		return Log{}, treeState{}, err
	}
	// scanUntil already admitted each entry and its position.
	state := newTreeState(started)
	if err := state.advance(entries, visit); err != nil {
		return Log{}, treeState{}, err
	}
	return history, *state, nil
}

func (r *Runtime) resolve(parent Program[Payload, Payload], reference ProgramRef) (Program[Payload, Payload], error) {
	if reference == parent.Ref() {
		return parent, nil
	}
	if child, found := parent.children.lookup(reference.Digest()); found {
		return child, nil
	}
	if r.resolver == nil {
		return Program[Payload, Payload]{}, ErrInvalidProgram
	}
	program, err := invokeCallback("ProgramResolver.Resolve", func() (Program[Payload, Payload], error) { return r.resolver.Resolve(reference) })
	if err != nil {
		return Program[Payload, Payload]{}, err
	}
	if !program.Valid() || program.reference != reference {
		return Program[Payload, Payload]{}, ErrInvalidProgram
	}
	return program, nil
}

// restore resumes from the Log's base and re-executes only the Steps after
// it, so recovery never pays to replay its covered history. Each replayed Step
// must reproduce its committed Transition.
func (r *Runtime) restore(ctx context.Context, program Program[Payload, Payload], log Log) (*treeState, error) {
	state, rest, err := log.base()
	if err != nil {
		return nil, err
	}
	if checkpoint, ok := log.Entries[0].Record.(Checkpoint); ok {
		if err := r.restoreCheckpoint(ctx, state, program, checkpoint); err != nil {
			return nil, err
		}
	}
	for _, entry := range rest {
		if err := r.replay(ctx, state, program, entry); err != nil {
			return nil, err
		}
	}
	return state, nil
}

func (r *Runtime) replay(ctx context.Context, state *treeState, program Program[Payload, Payload], entry Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entry, err := state.conform(entry)
	if err == nil {
		err = state.admit(entry)
	}
	if err != nil {
		return entry.rejected(err)
	}
	operands, err := state.verify(ctx, entry)
	if err != nil {
		return err
	}
	state.apply(entry)
	switch record := entry.Record.(type) {
	case Stepped:
		state.lookup(record.Process).supply(operands)
	case Started, Spawned:
		p := state.lookup(record.process())
		if err := r.bindRestoredProcess(state, p, program); err != nil {
			return err
		}
		return p.start()
	}
	return nil
}

func (r *Runtime) bindRestoredProcess(state *treeState, process *processState, root Program[Payload, Payload]) error {
	bound := root
	if parentID, isChild := process.started.Process.Parent(); isChild {
		parent := state.lookup(parentID)
		if parent == nil {
			return ErrInvalidLog
		}
		var err error
		bound, err = r.resolve(parent.program, process.started.Program)
		if err != nil {
			return err
		}
	} else if process.started.Program != root.Ref() {
		return ErrInvalidProgram
	}
	input, err := bound.descriptor.AdmitInput(process.started.Input)
	if err != nil {
		return err
	}
	process.started.Input = input
	if output, completed := process.terminal.Output(); completed {
		result, outputErr := bound.descriptor.AdmitOutput(output)
		if outputErr != nil {
			return outputErr
		}
		process.terminal.output = result
	}
	process.program = bound
	original := process.inbox()
	inbox := original
	for index, message := range original.All {
		if signal, ok := message.(Signal); ok {
			conformed, err := process.conformSignal(signal)
			if err != nil {
				return err
			}
			inbox.retainCheck(original, index, conformed)
		}
	}
	process.messages = inbox.messages
	return nil
}

func (r *Runtime) restoreCheckpoint(ctx context.Context, state *treeState, root Program[Payload, Payload], checkpoint Checkpoint) error {
	for _, captured := range checkpoint.Processes {
		if err := ctx.Err(); err != nil {
			return err
		}
		process := state.lookup(captured.Started.Process)
		if err := r.bindRestoredProcess(state, process, root); err != nil {
			return err
		}
		if process.terminal.Valid() {
			continue
		}
		if !captured.State.Valid() {
			if err := process.start(); err != nil {
				return err
			}
			continue
		}
		point := captured.RestorePoint()
		point.Input = process.started.Input
		execution, err := restoreExecution(ctx, process.program.definition, point)
		if err != nil {
			return err
		}
		process.execution = execution
		operands, err := operandsOf(execution, captured.intents)
		if err != nil {
			return err
		}
		process.supply(operands)
	}
	return nil
}

type startup struct {
	done   chan struct{}
	cancel context.CancelFunc
}
