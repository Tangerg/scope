package run

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"math"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// Batch is the unit a Store appends atomically: Records placed after After by
// the writer holding Epoch. Entries derives each record's coordinates, so a
// Store never assigns positions itself.
type Batch struct {
	Root    ProcessID
	Epoch   Epoch
	After   LSN
	Records []Record
}

// A creation batch carries the limits that govern its own records.
func (b Batch) validateLimits(limits TreeLimits) error {
	return b.validate(&limits)
}

func (b Batch) Validate() error { return b.validate(nil) }

func (b Batch) validate(limits *TreeLimits) error {
	if !b.Root.Valid() || b.Root.Depth() != 0 || len(b.Records) == 0 || uint64(len(b.Records)) > math.MaxUint64-uint64(b.After) {
		return ErrInvalidLog
	}
	// Creation commits the root Start and its activation atomically.
	if b.After == 1 || b.After == 0 && len(b.Records) < 2 {
		return ErrInvalidLog
	}
	previous := Entry{LSN: b.After, Epoch: b.Epoch}
	for _, record := range b.Records {
		entry := previous.next(record)
		if err := entry.ValidateFor(b.Root); err != nil {
			return err
		}
		if !entry.followsEpoch(previous.Epoch) {
			return ErrEpochConflict
		}
		if _, activation := entry.Record.(Activated); activation && entry.LSN != 2 && len(b.Records) != 1 {
			return ErrInvalidLog
		}
		previous = entry
		kind, encoded, err := encodeAdmittedRecord(entry.Record)
		if err != nil {
			return err
		}
		if limits != nil {
			if entry.LSN == 1 {
				started := entry.Record.(Started)
				limits = &started.Limits
			}
			if err := limits.admitRecordBytes(kind, uint64(len(encoded))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b Batch) Entries() []Entry {
	entries := make([]Entry, len(b.Records))
	previous := Entry{LSN: b.After, Epoch: b.Epoch}
	for index, record := range b.Records {
		previous = previous.next(record)
		entries[index] = previous
	}
	return entries
}

// Admit is the one append decision every Store makes against its current
// Epoch and head, given the stored entries the batch would occupy. It returns
// the Epoch after the batch, or retry=true when an identical batch is already
// stored and the append must be acknowledged without writing.
func (b Batch) Admit(current Epoch, head LSN, existing []Entry) (next Epoch, retry bool, err error) {
	if err := b.Validate(); err != nil {
		return current, false, err
	}
	return b.admitEntries(b.Entries(), current, head, existing)
}

// admitEntries consumes the validated batch's projection. MemoryStore already
// owns it before taking the append lock.
func (b Batch) admitEntries(entries []Entry, current Epoch, head LSN, existing []Entry) (next Epoch, retry bool, err error) {
	next = entries[len(entries)-1].Epoch
	activationRetry := b.After < head && next == current && next == b.Epoch+1
	if b.Epoch != current && !activationRetry {
		return current, false, ErrEpochConflict
	}
	if b.After == head {
		return next, false, nil
	}
	if b.After > head || len(existing) != len(entries) {
		return current, false, ErrCommitConflict
	}
	for index, entry := range entries {
		left, encodeErr := jsonv2.Marshal(entry)
		if encodeErr != nil {
			return current, false, encodeErr
		}
		right, encodeErr := jsonv2.Marshal(existing[index])
		if encodeErr != nil || !bytes.Equal(left, right) {
			return current, false, ErrCommitConflict
		}
	}
	return current, true, nil
}

func (b Batch) MarshalJSON() ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return jsonv2.Marshal(batchWire{Root: b.Root, Epoch: b.Epoch, After: b.After, Entries: b.Entries()})
}

func (b *Batch) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[batchWire](data)
	if err != nil {
		return err
	}
	value := Batch{Root: wire.Root, Epoch: wire.Epoch, After: wire.After, Records: make([]Record, len(wire.Entries))}
	for index, entry := range wire.Entries {
		value.Records[index] = entry.Record
	}
	if err := value.Validate(); err != nil {
		return err
	}
	for index, entry := range value.Entries() {
		if entry.LSN != wire.Entries[index].LSN || entry.Epoch != wire.Entries[index].Epoch {
			return ErrInvalidLog
		}
	}
	*b = value
	return nil
}

type batchWire struct {
	Root    ProcessID `json:"root"`
	Epoch   Epoch     `json:"epoch"`
	After   LSN       `json:"after"`
	Entries []Entry   `json:"entries"`
}

func (b Batch) Clone() (Batch, error) {
	if err := b.Validate(); err != nil {
		return Batch{}, err
	}
	owned := b
	owned.Records = make([]Record, len(b.Records))
	var err error
	for index, record := range b.Records {
		owned.Records[index], err = cloneRecord(record)
		if err != nil {
			return Batch{}, err
		}
	}
	return owned, nil
}
