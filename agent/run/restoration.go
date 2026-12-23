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
		if err := process.restore(ctx, captured.State); err != nil {
			return err
		}
	}
	return nil
}

func (r restoration) replay(ctx context.Context, entry Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.state.admit(entry); err != nil {
		return entry.rejected(err)
	}
	if step, ok := entry.Record.(Stepped); ok {
		p := r.state.lookup(step.Process)
		operands, err := p.verifyStep(ctx, step)
		if err != nil {
			return err
		}
		r.state.apply(entry)
		p.supply(operands)
		return nil
	}
	r.state.apply(entry)
	switch entry.Record.(type) {
	case Started, Spawned:
		p := r.state.lookup(entry.Record.process())
		if err := r.bind(p); err != nil {
			return err
		}
		return p.start()
	}
	return nil
}

func (r restoration) bind(process *processState) (err error) {
	process.program, err = r.programOf(process)
	return err
}

func (r restoration) programOf(process *processState) (Program[Payload, Payload], error) {
	if process.parent != nil {
		return process.parent.program.resolveChild(process.started.Program, r.resolver)
	}
	if process.started.Program != r.root.Ref() {
		return Program[Payload, Payload]{}, ErrInvalidProgram
	}
	return r.root, nil
}
