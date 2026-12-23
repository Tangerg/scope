package run

// committedProcess is what the log alone knows of one process. Only a process its
// tree still retains can admit anything more.
type committedProcess struct {
	retained *processState
	limits   TreeLimits
	receipts signalReceipts
	result   Result[Payload]
}

func (c committedProcess) decides(operation command) (bool, error) {
	if delivery, ok := operation.(signalCommand); ok {
		fresh, err := delivery(c.receipts)
		if err != nil || len(fresh) == 0 {
			return true, err
		}
		if c.retained != nil {
			err := c.retained.admitSignals(fresh, c.limits)
			return err != nil, err
		}
	}
	if c.result.Valid() {
		return true, ErrProcessFinished
	}
	return false, nil
}

type reapedProcess struct {
	id       ProcessID
	subtree  ProcessID
	spawnLSN LSN
	receipts signalReceipts
	result   Result[Payload]
}

func (r *reapedProcess) replay(entry Entry) (exited bool, err error) {
	if entry.LSN == r.spawnLSN {
		if spawned, ok := entry.Record.(Spawned); !ok || spawned.Process != r.subtree {
			return false, ErrInvalidLog
		}
	}
	if owner, charge := UsageFromRecord(entry.Record); owner == r.id {
		if r.result.usage, err = r.result.usage.add(charge); err != nil {
			return false, entry.rejected(err)
		}
	}
	spawned := r.result.process.Valid()
	switch record := entry.Record.(type) {
	case Spawned:
		if record.Process != r.id {
			return false, nil
		}
		if spawned {
			return false, ErrInvalidLog
		}
		r.result.process, r.result.startedAt = record.Process, record.At
	case SignalAdmitted:
		if record.Process != r.id {
			return false, nil
		}
		if err := r.receipts.admit(record.Signal.receipt); err != nil {
			return false, entry.rejected(err)
		}
		r.receipts.add(record.Signal.receipt, 1)
	case Exited:
		switch {
		case record.Process == r.id && spawned:
			r.result.finishedAt, r.result.termination = record.At, record.Termination
			return true, nil
		case record.Process == r.subtree && !spawned:
			return false, ErrProcessNotFound
		case record.Process == r.id || record.Process == r.subtree:
			return false, ErrInvalidLog
		}
	}
	return false, nil
}
