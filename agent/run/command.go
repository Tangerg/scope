package run

import "context"

type command interface{ command() }

type recordingCommand interface {
	command
	records(t *treeWriter, p *processState) ([]Record, error)
}

type signalCommand func(signalReceipts) ([]Signal, error)

func (signalCommand) command() {}

func (s signalCommand) records(t *treeWriter, p *processState) ([]Record, error) {
	fresh, err := s(p.receipts)
	if err != nil || len(fresh) == 0 {
		return nil, err
	}
	for index, signal := range fresh {
		if fresh[index], err = p.conformSignal(signal); err != nil {
			return nil, err
		}
	}
	if err := p.admitSignals(fresh, t.state.limits); err != nil {
		return nil, err
	}
	records := make([]Record, len(fresh))
	for index, signal := range fresh {
		records[index] = SignalAdmitted{Process: p.started.Process, Signal: signal, At: recordedNow()}
	}
	return records, nil
}

type controlCommand struct {
	kind          ControlKind
	reason        string
	correlationID string
}

func (controlCommand) command() {}

func (c controlCommand) records(_ *treeWriter, p *processState) ([]Record, error) {
	if err := p.admitControl(c.kind); err != nil {
		return nil, err
	}
	return []Record{ControlRequested{Process: p.started.Process, Kind: c.kind, Reason: c.reason, CorrelationID: c.correlationID, At: recordedNow()}}, nil
}

type quiesceCommand struct {
	head   LSN
	reason string
}

func (quiesceCommand) command() {}

type resolveCommand struct {
	position EffectPosition
	outcome  Settlement
}

func (resolveCommand) command() {}

func (r resolveCommand) records(t *treeWriter, p *processState) ([]Record, error) {
	id := r.position.ID(p.started.Process)
	pending, err := t.unknownEffect(p, id)
	if err != nil {
		return nil, err
	}
	if err := p.validateResolution(pending, r.outcome); err != nil {
		return nil, err
	}
	return []Record{EffectSettled{ID: id, Outcome: r.outcome, At: recordedNow()}}, nil
}

type replayCommand struct{ position EffectPosition }

func (replayCommand) command() {}

type commandRequest struct {
	process ProcessID
	command command
	reply   chan commandResponse
	ctx     context.Context
}

// commandResponse is undecided when the writer stopped, could not append or held
// no such process, which leaves the verdict to the log.
type commandResponse struct {
	head      LSN
	accepted  bool
	undecided bool
	err       error
}

func undecided(err error) commandResponse { return commandResponse{undecided: true, err: err} }
