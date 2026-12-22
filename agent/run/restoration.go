package run

import "context"

type restoration struct {
	resolver ProgramResolver
	root     Program[Payload, Payload]
	state    *treeState
}

func restoreTree(ctx context.Context, resolver ProgramResolver, root Program[Payload, Payload], log Log) (*treeState, error) {
	state, rest, err := log.base()
	if err != nil {
		return nil, err
	}
	r := restoration{resolver: resolver, root: root, state: state}
	if checkpoint, ok := log.Entries[0].Record.(Checkpoint); ok {
		if err := r.resume(ctx, checkpoint); err != nil {
			return nil, err
		}
	}
	for _, entry := range rest {
		if err := r.replay(ctx, entry); err != nil {
			return nil, err
		}
	}
	return state, nil
}

func (r restoration) resume(ctx context.Context, checkpoint Checkpoint) error {
	for _, captured := range checkpoint.Processes {
		if err := ctx.Err(); err != nil {
			return err
		}
		process := r.state.lookup(captured.Started.Process)
		if err := r.bind(process); err != nil {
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

func (r restoration) replay(ctx context.Context, entry Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entry, err := r.state.conform(entry)
	if err == nil {
		err = r.state.admit(entry)
	}
	if err != nil {
		return entry.rejected(err)
	}
	operands, err := r.state.verify(ctx, entry)
	if err != nil {
		return err
	}
	r.state.apply(entry)
	switch record := entry.Record.(type) {
	case Stepped:
		r.state.lookup(record.Process).supply(operands)
	case Started, Spawned:
		p := r.state.lookup(record.process())
		if err := r.bind(p); err != nil {
			return err
		}
		return p.start()
	}
	return nil
}

func (r restoration) bind(process *processState) error {
	program, err := r.programOf(process)
	if err != nil {
		return err
	}
	process.program = program
	return process.conform()
}

func (r restoration) programOf(process *processState) (Program[Payload, Payload], error) {
	parent, child := process.started.Process.Parent()
	if !child {
		if process.started.Program != r.root.Ref() {
			return Program[Payload, Payload]{}, ErrInvalidProgram
		}
		return r.root, nil
	}
	owner := r.state.lookup(parent)
	if owner == nil {
		return Program[Payload, Payload]{}, ErrInvalidLog
	}
	return owner.program.resolveChild(process.started.Program, r.resolver)
}
