package run

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

type Entry struct {
	LSN    LSN
	Epoch  Epoch
	Record Record
}

// ValidateFor checks the record, its tree and the coordinates an entry of
// this kind can occupy. Continuity and replay still require the owning Log.
func (e Entry) ValidateFor(root ProcessID) error {
	if !root.Valid() || root.Depth() != 0 || !e.validPosition(root) {
		return ErrInvalidLog
	}
	return validateRecordForRoot(e.Record, root)
}

func (e Entry) validateAt(root ProcessID, next LSN) error {
	if e.LSN != next {
		return ErrInvalidLog
	}
	return e.ValidateFor(root)
}

func (e Entry) startsTree(root ProcessID) bool {
	started, ok := e.Record.(Started)
	return ok && started.Process == root && e.LSN == 1 && e.Epoch == 0
}

func (e Entry) validPosition(root ProcessID) bool {
	if e.LSN == 1 {
		return e.startsTree(root)
	}
	if e.LSN < 2 || e.Epoch == 0 {
		return false
	}
	if started, ok := e.Record.(Started); ok && started.Process == root {
		return false
	}
	// The first two entries are the root Start and its activation. Each later
	// epoch needs a distinct activation after them. A non-activation needs
	// one additional position of its own, even when its prefix is unavailable.
	if activation, ok := e.Record.(Activated); ok {
		if activation.Epoch != e.Epoch {
			return false
		}
		if e.Epoch == 1 {
			return e.LSN == 2
		}
		return uint64(e.Epoch) < uint64(e.LSN)
	}
	return uint64(e.Epoch) < uint64(e.LSN)-1
}

// next assigns coordinates when a writer appends record after e.
func (e Entry) next(record Record) Entry {
	epoch := e.Epoch
	if activation, ok := record.(Activated); ok {
		epoch = activation.Epoch
	}
	return Entry{LSN: e.LSN + 1, Epoch: epoch, Record: record}
}

func (e Entry) followsEpoch(previous Epoch) bool {
	if _, ok := e.Record.(Activated); ok {
		return e.Epoch > previous && e.Epoch-1 == previous
	}
	return e.Epoch == previous
}

// admitAfter checks the writer and byte budgets of an already validated entry.
func (e Entry) admitAfter(previous Epoch, limits TreeLimits) error {
	if !e.followsEpoch(previous) {
		return ErrInvalidLog
	}
	return limits.admitRecord(e.Record)
}

func validateRecordForRoot(record Record, root ProcessID) error {
	if err := validateRecord(record); err != nil {
		return err
	}
	process := recordProcess(record)
	if process.Valid() && process.Root() != root {
		return ErrInvalidLog
	}
	return nil
}

// Clone detaches the entry from every value its record shares with the caller.
func (e Entry) Clone() (Entry, error) {
	record, err := cloneRecord(e.Record)
	if err != nil {
		return Entry{}, err
	}
	e.Record = record
	return e, nil
}

func cloneEntries(entries []Entry) ([]Entry, error) {
	cloned := make([]Entry, len(entries))
	for index, entry := range entries {
		var err error
		if cloned[index], err = entry.Clone(); err != nil {
			return nil, err
		}
	}
	return cloned, nil
}

func (e Entry) MarshalJSON() ([]byte, error) {
	kind, body, err := EncodeRecord(e.Record)
	if err != nil {
		return nil, err
	}
	return jsonv2.Marshal(entryWire{LSN: e.LSN, Epoch: e.Epoch, Kind: kind, Body: body})
}

func (e *Entry) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[entryWire](data)
	if err != nil {
		return err
	}
	record, err := DecodeRecord(wire.Kind, wire.Body)
	if err != nil {
		return err
	}
	if wire.LSN == 0 {
		return ErrInvalidLog
	}
	*e = Entry{LSN: wire.LSN, Epoch: wire.Epoch, Record: record}
	return nil
}

type entryWire struct {
	LSN   LSN             `json:"lsn"`
	Epoch Epoch           `json:"epoch"`
	Kind  RecordKind      `json:"kind"`
	Body  json.RawMessage `json:"body"`
}
