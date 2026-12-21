package run

import (
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"time"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

type Entry struct {
	LSN    LSN
	Epoch  Epoch
	Record Record
}

// ProcessStart identifies a process to readers that need no input or grant.
type ProcessStart struct {
	Process ProcessID
	Program ProgramRef
	At      time.Time
}

// Start reports the process started by this entry, root or child.
func (e Entry) Start() (ProcessStart, bool) {
	switch record := e.Record.(type) {
	case Started:
		return ProcessStart{Process: record.Process, Program: record.Program, At: record.At}, true
	case Spawned:
		return ProcessStart{Process: record.Process, Program: record.Program, At: record.At}, true
	default:
		return ProcessStart{}, false
	}
}

// ValidateFor checks the record, its tree and the coordinates an entry of
// this kind can occupy. Continuity and replay still require the owning Log.
func (e Entry) ValidateFor(root ProcessID) error {
	if !root.IsRoot() {
		return ErrInvalidLog
	}
	return e.admitMember(root)
}

func (e Entry) rejected(err error) error {
	return fmt.Errorf("%w: record %d: %w", ErrInvalidLog, e.LSN, err)
}

func (e *Entry) admitAt(root ProcessID, next LSN) error {
	if e.LSN != next {
		return ErrInvalidLog
	}
	return e.admitMember(root)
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
	if _, ok := e.Record.(Started); ok {
		return false
	}
	// The first two entries are the root Start and its activation. Each later
	// epoch needs a distinct activation after them. A non-activation needs
	// one additional position of its own, even when its prefix is unavailable.
	if _, ok := e.Record.(Activated); ok {
		if e.Epoch == 1 {
			return e.LSN == 2
		}
		return uint64(e.Epoch) < uint64(e.LSN)
	}
	return uint64(e.Epoch) < uint64(e.LSN)-1
}

// next assigns coordinates when a writer appends record after e.
func (e Entry) next(record Record) Entry {
	return Entry{LSN: e.LSN + 1, Epoch: e.Epoch.after(record), Record: record}
}

// admitAfter checks the writer and byte budgets of an already validated entry.
func (e Entry) admitAfter(previous Epoch, limits TreeLimits) error {
	if e.Epoch != previous.after(e.Record) {
		return ErrInvalidLog
	}
	return limits.admitRecord(e.Record)
}

// Each batch or log segment admits its root once, then checks membership
// and the allowed position of each record against that root.
func (e *Entry) admitMember(root ProcessID) error {
	if !e.validPosition(root) {
		return ErrInvalidLog
	}
	record, err := admitRecord(e.Record)
	if err != nil {
		return err
	}
	e.Record = record
	process := recordProcess(record)
	if process.Valid() && process.Root() != root {
		return ErrInvalidLog
	}
	return nil
}

// Clone detaches the entry from every value its record shares with the caller.
func (e Entry) Clone() (Entry, error) {
	if !knownRecord(e.Record) {
		return Entry{}, ErrInvalidLog
	}
	return e.detached(), nil
}

// A checkpoint is the only admitted record with mutable containers.
func (e Entry) detached() Entry {
	if checkpoint, ok := e.Record.(Checkpoint); ok {
		e.Record = checkpoint.clone()
	}
	return e
}

func cloneEntries(entries []Entry) []Entry {
	cloned := make([]Entry, len(entries))
	for i, entry := range entries {
		cloned[i] = entry.detached()
	}
	return cloned
}

func (e *Entry) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if e.LSN == 0 {
		return ErrInvalidLog
	}
	if err := validateRecord(e.Record); err != nil {
		return err
	}
	wire := entryWire[Epoch, Record]{LSN: e.LSN, Epoch: e.Epoch, Kind: e.Record.recordKind(), Body: e.Record}
	return jsoncodec.Encode(encoder, &wire)
}

func (e *Entry) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var wire EncodedEntry
	if err := wire.UnmarshalJSONFrom(decoder); err != nil {
		return err
	}
	entry, err := wire.Decode()
	if err != nil {
		return err
	}
	*e = entry
	return nil
}

// EncodedEntry holds the LSN, Epoch, Kind and exact Body read or written by
// a Store. The body is the complete record JSON, independent of the envelope.
type EncodedEntry entryWire[Epoch, json.RawMessage]

func (e *EncodedEntry) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, (*entryWire[Epoch, json.RawMessage])(e))
}

func (e *EncodedEntry) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[entryWire[*Epoch, json.RawMessage]](decoder)
	if err != nil {
		return err
	}
	if wire.Epoch == nil {
		return ErrInvalidLog
	}
	*e = EncodedEntry{LSN: wire.LSN, Epoch: *wire.Epoch, Kind: wire.Kind, Body: wire.Body}
	return nil
}

func (EncodedEntry) JSONSchemaModel() any { return entryWire[Epoch, json.RawMessage]{} }

// The first entry has epoch zero. Only the decoding shape needs a pointer
// to distinguish this explicit coordinate from a missing or null member.
type entryWire[E Epoch | *Epoch, T any] struct {
	LSN   LSN        `json:"lsn"`
	Epoch E          `json:"epoch"`
	Kind  RecordKind `json:"kind"`
	Body  T          `json:"body"`
}

func (e Entry) encoded() (EncodedEntry, error) {
	kind, body, err := encodeAdmittedRecord(e.Record)
	if err != nil {
		return EncodedEntry{}, err
	}
	return EncodedEntry{LSN: e.LSN, Epoch: e.Epoch, Kind: kind, Body: body}, nil
}

// Decode admits a standalone record. Its log owns continuity and tree membership.
func (e EncodedEntry) Decode() (Entry, error) {
	if e.LSN == 0 {
		return Entry{}, ErrInvalidLog
	}
	record, err := DecodeRecord(e.Kind, e.Body)
	if err != nil {
		return Entry{}, err
	}
	return Entry{LSN: e.LSN, Epoch: e.Epoch, Record: record}, nil
}
