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

type ProcessStart struct {
	Process ProcessID
	Program ProgramRef
	At      time.Time
}

// Start returns the process that starts with this entry, if one does.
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

// ValidateFor checks an entry of the log of root by itself. A [Log] checks that
// its entries follow from one another.
func (e Entry) ValidateFor(root ProcessID) error {
	if !root.IsRoot() {
		return ErrInvalidLog
	}
	return e.admitMember(root)
}

func (e Entry) rejected(err error) error {
	return fmt.Errorf("%w: record %d: %w", ErrInvalidLog, e.LSN, err)
}

func (e Entry) admitAt(root ProcessID, next LSN) error {
	if e.LSN != next {
		return ErrInvalidLog
	}
	return e.admitMember(root)
}

func (e Entry) startsTree(root ProcessID) bool {
	started, ok := e.Record.(Started)
	return ok && started.Process == root && e.LSN == startLSN && e.Epoch == 0
}

func (e Entry) belongsTo(root ProcessID) bool {
	if process := e.Record.process(); process.Valid() && process.Root() != root {
		return false
	}
	if e.LSN == startLSN {
		return e.startsTree(root)
	}
	if e.LSN < activationLSN || e.Epoch == 0 {
		return false
	}
	if _, ok := e.Record.(Started); ok {
		return false
	}
	if _, ok := e.Record.(Activated); ok {
		if e.Epoch == 1 {
			return e.LSN == activationLSN
		}
		return e.Epoch <= e.LSN.maxActivations()
	}
	return e.Epoch <= (e.LSN - 1).maxActivations()
}

func (e Entry) next(record Record) Entry {
	return Entry{LSN: e.LSN + 1, Epoch: e.Epoch.after(record), Record: record}
}

func (e Entry) admitAfter(previous Epoch) error {
	if e.Epoch != previous.after(e.Record) {
		return ErrInvalidLog
	}
	return nil
}

func (e Entry) admitMember(root ProcessID) error {
	if err := validateRecord(e.Record); err != nil {
		return err
	}
	if !e.belongsTo(root) {
		return ErrInvalidLog
	}
	return nil
}

// Clone returns a copy that shares no value with e.
func (e Entry) Clone() (Entry, error) {
	if !knownRecord(e.Record) {
		return Entry{}, ErrInvalidLog
	}
	return e.detached(), nil
}

func (e Entry) detached() Entry {
	e.Record = detachRecord(e.Record)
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

// EncodedEntry is an Entry as a Store keeps it. Body is the JSON encoding of
// the record.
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

// Decode checks the record but not its place in a log; see [Entry.ValidateFor].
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
