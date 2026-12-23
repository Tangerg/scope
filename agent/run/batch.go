package run

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"math"
	"slices"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Batch is the immutable append proposed by one writer. Its entries and
// their exact storage bytes are fixed together before any Store sees them.
type Batch struct {
	root    ProcessID
	epoch   Epoch
	after   LSN
	entries []batchEntry
}

type batchEntry struct {
	Entry
	body json.RawMessage
}

// NewBatch snapshots records after the given log position under the writer's
// current epoch. A tree starts at position and epoch zero, with the root
// Started followed by its first Activated. The root declaration bounds its
// own creation batch. For later appends the Runtime owns the tree limits.
func NewBatch(root ProcessID, epoch Epoch, after LSN, records ...Record) (Batch, error) {
	var limits TreeLimits
	if len(records) != 0 {
		if started, ok := records[0].(Started); ok {
			limits = started.Limits
		}
	}
	frozen, err := limits.freezeAll(records)
	if err != nil {
		return Batch{}, err
	}
	return newBatch(root, epoch, after, frozen)
}

func newBatch(root ProcessID, epoch Epoch, after LSN, records []frozenRecord) (Batch, error) {
	if !root.IsRoot() || len(records) == 0 || uint64(len(records)) > math.MaxUint64-uint64(after) {
		return Batch{}, ErrInvalidLog
	}
	if after == 1 || after == 0 && len(records) < 2 {
		return Batch{}, ErrInvalidLog
	}
	batch := Batch{root: root, epoch: epoch, after: after, entries: make([]batchEntry, len(records))}
	previous := Entry{LSN: after, Epoch: epoch}
	for i, frozen := range records {
		entry := previous.next(frozen.record)
		if !entry.belongsTo(root) {
			return Batch{}, ErrInvalidLog
		}
		if _, activation := entry.Record.(Activated); activation && entry.LSN != 2 && len(records) != 1 {
			return Batch{}, ErrInvalidLog
		}
		batch.entries[i] = batchEntry{Entry: entry, body: frozen.body}
		previous = entry
	}
	return batch, nil
}

func (b Batch) Valid() bool     { return len(b.entries) != 0 }
func (b Batch) Root() ProcessID { return b.root }
func (b Batch) Epoch() Epoch    { return b.epoch }
func (b Batch) After() LSN      { return b.after }
func (b Batch) Head() LSN       { return b.after + LSN(len(b.entries)) }

// HasRecord tests for a log fact without copying or encoding the batch.
func (b Batch) HasRecord(kind RecordKind) bool {
	for _, entry := range b.entries {
		if entry.Record.recordKind() == kind {
			return true
		}
	}
	return false
}

// RecordBytes reports the total encoded record body size used for byte
// admission, excluding store-specific framing.
func (b Batch) RecordBytes() int {
	var size int
	for _, entry := range b.entries {
		size += len(entry.body)
	}
	return size
}

// Entries returns independently owned entries for readers of domain facts.
func (b Batch) Entries() []Entry {
	entries := make([]Entry, len(b.entries))
	for i, entry := range b.entries {
		entries[i] = entry.detached()
	}
	return entries
}

// EncodedEntries returns independently owned bytes for a durable Store.
// An append writes these bytes without re-encoding the records.
func (b Batch) EncodedEntries() []EncodedEntry {
	entries := make([]EncodedEntry, len(b.entries))
	for i, entry := range b.entries {
		entries[i] = EncodedEntry{LSN: entry.LSN, Epoch: entry.Epoch, Kind: entry.Record.recordKind(), Body: bytes.Clone(entry.body)}
	}
	return entries
}

// Admit compares the current writer and log head under the Store's append
// lock. For an occupied range, existing must carry the exact persisted
// entries in order. An identical retry by the current writer succeeds without
// writing again. Any other batch of a fenced writer is an [ErrEpochConflict],
// and one that does not extend the head is an [ErrPositionConflict].
func (b Batch) Admit(current Epoch, head LSN, existing []EncodedEntry) (retry bool, err error) {
	switch {
	case !b.Valid():
		return false, ErrInvalidLog
	case b.entries[len(b.entries)-1].Epoch == current && b.storedAs(existing):
		return true, nil
	case b.epoch != current:
		return false, ErrEpochConflict
	case b.after != head:
		return false, ErrPositionConflict
	default:
		return false, nil
	}
}

func (b Batch) storedAs(existing []EncodedEntry) bool {
	return slices.EqualFunc(b.entries, existing, func(entry batchEntry, stored EncodedEntry) bool {
		return entry.LSN == stored.LSN && entry.Epoch == stored.Epoch && entry.Record.recordKind() == stored.Kind && bytes.Equal(entry.body, stored.Body)
	})
}

type batchWire struct {
	Root    ProcessID    `json:"root"`
	Epoch   *Epoch       `json:"epoch"`
	After   *LSN         `json:"after"`
	Records []recordWire `json:"records"`
}

type recordWire struct {
	Kind RecordKind      `json:"kind"`
	Body json.RawMessage `json:"body"`
}

func (b *Batch) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !b.Valid() {
		return ErrInvalidLog
	}
	wire := batchWire{Root: b.root, Epoch: &b.epoch, After: &b.after, Records: make([]recordWire, len(b.entries))}
	for i, entry := range b.entries {
		wire.Records[i] = recordWire{Kind: entry.Record.recordKind(), Body: entry.body}
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (b *Batch) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[batchWire](decoder)
	if err != nil {
		return err
	}
	if wire.Epoch == nil || wire.After == nil {
		return ErrInvalidLog
	}
	records := make([]Record, len(wire.Records))
	for i, record := range wire.Records {
		records[i], err = decodeRecord(record.Kind, record.Body)
		if err != nil {
			return err
		}
	}
	value, err := NewBatch(wire.Root, *wire.Epoch, *wire.After, records...)
	if err != nil {
		return err
	}
	*b = value
	return nil
}
