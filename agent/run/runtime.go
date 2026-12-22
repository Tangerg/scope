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
	Build           string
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
	compiler            *Compiler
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
	roots               map[ProcessID]*treeRuntime
	starting            map[ProcessID]*startup
	closeDone           chan struct{}
}

func New(ctx context.Context, config Config) (*Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lo.IsNil(config.Store) || !ValidDescription(config.Build) || config.ProgramResolver != nil && lo.IsNil(config.ProgramResolver) || config.ProcessAdmitter != nil && lo.IsNil(config.ProcessAdmitter) || config.StoreTimeout < 0 {
		return nil, ErrInvalidConfig
	}
	limits, err := config.TreeLimits.resolve()
	if err != nil {
		return nil, err
	}
	return &Runtime{
		store:               config.Store,
		compiler:            &Compiler{build: config.Build},
		resolver:            config.ProgramResolver,
		admitter:            config.ProcessAdmitter,
		deltas:              config.Deltas,
		budget:              config.Budget,
		limits:              limits,
		capabilities:        config.Capabilities,
		checkpointInterval:  cmp.Or(config.CheckpointInterval, defaultCheckpointInterval),
		storeTimeout:        cmp.Or(config.StoreTimeout, defaultStoreTimeout),
		dispatchMiddlewares: slices.Clone(config.DispatchMiddlewares),
		roots:               make(map[ProcessID]*treeRuntime),
		starting:            make(map[ProcessID]*startup),
	}, nil
}

func (r *Runtime) Compiler() *Compiler {
	if r == nil {
		return nil
	}
	return r.compiler
}

func (r *Runtime) Start[I, O any](ctx context.Context, program Program[I, O], request StartRequest[I]) (*Handle[O], error) {
	if r == nil {
		return nil, ErrInvalidConfig
	}
	if !request.ID.Valid() {
		return nil, ErrInvalidStart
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
	return typedHandle[O](handle), nil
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
	result, err := typedHandle[O](handle).Await(ctx)
	// Run owns the anonymous writer; only Start and Recover transfer that
	// lifetime to a Handle. The durable log remains available for recovery.
	if handle.tree != nil {
		handle.tree.stop()
		<-handle.tree.done
		r.unpublish(handle.tree)
	}
	if err != nil {
		if handle.tree != nil {
			return zero, handle.tree.interrupted(err)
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
	started := Started{Process: root, Program: program.ProgramRef(), Input: request.Input, Budget: r.budget, Capabilities: r.capabilities, Limits: r.limits, At: recordedNow()}
	intent, err := started.IntentDigest()
	if err != nil {
		return nil, err
	}
	log, found, err := r.load(ctx, root)
	if err != nil {
		return nil, err
	}
	if found {
		return r.accepted(log, intent)
	}
	if request.RequireExisting {
		return nil, ErrTreeNotFound
	}
	admission := ProcessAdmission{start: request.ID, process: root, program: program.ProgramRef(), descriptor: program.descriptor, budget: r.budget, capabilities: r.capabilities}
	if admissionErr := requestProcessAdmission(ctx, r.admitter, admission); admissionErr != nil {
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
	tree := newTreeRuntime(work, r, state)
	if err := tree.append(ctx, []Record{started, Activated{}}); err != nil {
		tree.cancel()
		if appendConflict(err) {
			if current, exists, loadErr := r.load(ctx, root); loadErr == nil && exists {
				return r.accepted(current, intent)
			}
		}
		return nil, tree.interrupted(err)
	}
	p := state.rootProcess
	p.execution, p.program = execution, program
	if err := r.publish(tree); err != nil {
		tree.cancel()
		return nil, tree.interrupted(err)
	}
	handle := &Handle[Payload]{runtime: r, tree: tree, process: p, id: root, program: program.ProgramRef(), epoch: state.epoch}
	go tree.run()
	return handle, nil
}

func (r *Runtime) accepted(log Log, intent Digest) (*Handle[Payload], error) {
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
	previous := r.localTree(root)
	if previous != nil {
		select {
		case <-previous.done:
		default:
			return nil, ErrActiveProcesses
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
	tree := newTreeRuntime(context.WithoutCancel(ctx), r, state)
	if err := tree.append(ctx, []Record{Activated{}}); err != nil {
		tree.cancel()
		return nil, err
	}
	if err := r.publish(tree); err != nil {
		tree.cancel()
		return nil, err
	}
	handle := &Handle[O]{runtime: r, tree: tree, process: state.rootProcess, id: root, program: program.ProgramRef(), epoch: state.epoch}
	go tree.run()
	return handle, nil
}

// Restorable reports whether Recover would restore log against program,
// replaying it exactly as Recover does but without claiming the tree or
// activating a writer, so the current writer keeps its Epoch.
func (r *Runtime) Restorable[I, O any](ctx context.Context, program Program[I, O], log Log) error {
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

func (r *Runtime) localTree(root ProcessID) *treeRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.roots[root]
}

// Process returns a Handle for an unreaped process of a tree this Runtime
// holds: one it started or recovered, until ReleaseTree or the end of Run
// releases it. It reports false for any other tree; read such a tree through
// Inspect or History instead.
func (r *Runtime) Process(id ProcessID) (*Handle[Payload], bool) {
	if r == nil {
		return nil, false
	}
	tree := r.localTree(id.Root())
	if tree == nil {
		return nil, false
	}
	tree.mu.RLock()
	defer tree.mu.RUnlock()
	p := tree.state.lookup(id)
	if p == nil {
		return nil, false
	}
	return &Handle[Payload]{runtime: r, tree: tree, process: p, id: id, program: p.started.Program, epoch: tree.state.epoch}, true
}

// Inspect projects the tree's recovery cut from the Store, so it reports the
// newest state any writer acknowledged, including trees another Runtime writes.
// A missing root returns ErrTreeNotFound.
func (r *Runtime) Inspect(ctx context.Context, root ProcessID) (TreeInspection, error) {
	state, err := r.committed(ctx, root)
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
	state, err := r.committed(ctx, root)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if !visit(state) || state.rootProcess.exited() {
		return nil
	}
	for entries, readErr := range r.follow(ctx, root, state.head, 0) {
		if readErr != nil {
			return readErr
		}
		if err = state.advanceSnapshot(entries, nil); err != nil {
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

// Observe yields root's committed history after the given LSN, across writers
// and recovery. A terminal tree may acquire later writer epochs without another
// Exit, so the first pull fixes its committed head as this observation's
// endpoint; further recovery cannot extend it. An active observation ends after
// the snapshot containing the root's exit. Local commits wake readers; other
// writers are polled, with each read starting after the last delivered position.
func (r *Runtime) Observe(ctx context.Context, root ProcessID, after LSN) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		through, err := r.terminalHead(ctx, root, after)
		if err != nil {
			yield(Entry{}, err)
			return
		}
		for entries, err := range r.follow(ctx, root, after, through) {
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
	state, err := r.committed(ctx, root)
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

func (r *Runtime) Close(ctx context.Context) error {
	if r == nil {
		return ErrInvalidConfig
	}
	r.mu.Lock()
	done := r.closeDone
	if done == nil {
		done = make(chan struct{})
		r.closeDone = done
		trees := make([]*treeRuntime, 0, len(r.roots))
		for _, tree := range r.roots {
			trees = append(trees, tree)
		}
		pending := make([]*startup, 0, len(r.starting))
		for _, start := range r.starting {
			pending = append(pending, start)
			start.cancel()
		}
		go func() {
			for _, tree := range trees {
				tree.stop()
			}
			for _, tree := range trees {
				<-tree.done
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
	tree := r.localTree(root)
	if tree == nil {
		return ErrTreeNotFound
	}
	select {
	case <-tree.done:
	default:
		tree.mu.RLock()
		exited := tree.state.rootProcess.exited()
		tree.mu.RUnlock()
		if !exited {
			return ErrActiveProcesses
		}
	}
	select {
	case <-tree.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !r.unpublish(tree) {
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

func (r *Runtime) publish(tree *treeRuntime) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closeDone != nil {
		return ErrClosed
	}
	r.roots[tree.state.root] = tree
	return nil
}

// unpublish removes tree unless a recovering writer has replaced it.
func (r *Runtime) unpublish(tree *treeRuntime) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.roots[tree.state.root] != tree {
		return false
	}
	delete(r.roots, tree.state.root)
	return true
}

func (r *Runtime) validateProgram(program Program[Payload, Payload]) error {
	if !program.Valid() {
		return ErrInvalidProgram
	}
	if program.ProgramRef().Build() != r.compiler.build {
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

const remoteObservationPollInterval = 250 * time.Millisecond

// follow hands each reader a whole snapshot after the Store has released it.
// Capture the local wakeup before reading. A different writer can commit
// without waking this Runtime, even while the old writer is still attached.
func (r *Runtime) follow(ctx context.Context, root ProcessID, after, through LSN) iter.Seq2[[]Entry, error] {
	return func(yield func([]Entry, error) bool) {
		var poll *time.Timer
		for through == 0 || after < through {
			commit := r.localTree(root).nextCommit()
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
				poll = time.NewTimer(remoteObservationPollInterval)
				defer poll.Stop()
			} else {
				poll.Reset(remoteObservationPollInterval)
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

// receipts reads a process's admitted Signals from the recovery cut, or from
// history once reaping has removed the process from the cut, so an
// acknowledged delivery stays acknowledged for the life of the log.
func (r *Runtime) receipts(ctx context.Context, process ProcessID) (signalReceipts, bool, error) {
	state, err := r.committed(ctx, process.Root())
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
				if err := receipts.record(record.Signal); err != nil {
					return false, fmt.Errorf("%w: record %d: %w", ErrInvalidLog, entry.LSN, err)
				}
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

// committed folds the recovery cut, the newest state any writer acknowledged.
func (r *Runtime) committed(ctx context.Context, root ProcessID) (*treeState, error) {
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
	if err := state.advanceSnapshot(entries, visit); err != nil {
		return Log{}, treeState{}, err
	}
	return history, *state, nil
}

func (r *Runtime) resolve(parent Program[Payload, Payload], reference ProgramRef) (Program[Payload, Payload], error) {
	if reference == parent.ProgramRef() {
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
	if _, err := state.foldEntry(ctx, entry, replayHistory, state.spawn); err != nil {
		return err
	}
	started, ok := entry.Start()
	if !ok {
		return nil
	}
	process := state.lookup(started.Process)
	if err := r.bindRestoredProcess(state, process, program); err != nil {
		return err
	}
	execution, err := startExecution(process.program.definition, process.started.Input)
	if err != nil {
		return err
	}
	process.execution = execution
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
	} else if process.started.Program != root.ProgramRef() {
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
	original := process.inbox()
	inbox := original
	for index, message := range original.All {
		if signal, ok := message.(Signal); ok && !signal.Wait().Valid() {
			payload, err := bound.descriptor.AdmitSignal(signal.Payload())
			if err != nil {
				return err
			}
			inbox.retainCheck(original, index, signal, payload)
		}
	}
	process.messages = inbox.messages
	process.program = bound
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
			execution, err := startExecution(process.program.definition, process.started.Input)
			if err != nil {
				return err
			}
			process.execution = execution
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
