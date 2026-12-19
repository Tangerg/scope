package run

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const maxIdentityBytes = 256

// pathSeparator joins a ProcessID's segments and appends an EffectID's step
// and index; validIdentity admits no segment that contains it.
const pathSeparator = "/"

var ErrInvalidIdentity = errors.New("run: invalid identity")

type identity struct{ value string }

func parseIdentity(kind, value string) (identity, error) {
	if !validIdentity(value) {
		return identity{}, fmt.Errorf("%w: %s must contain 1 to %d URI-safe characters", ErrInvalidIdentity, kind, maxIdentityBytes)
	}
	return identity{value: value}, nil
}

func validIdentity(value string) bool {
	if len(value) == 0 || len(value) > maxIdentityBytes || value == "." || value == ".." {
		return false
	}
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':' {
			continue
		}
		return false
	}
	return true
}

func (i identity) String() string { return i.value }
func (i identity) Valid() bool    { return i.value != "" }
func (i identity) IsZero() bool   { return !i.Valid() }

func (i identity) MarshalText() ([]byte, error) {
	if !i.Valid() {
		return nil, ErrInvalidIdentity
	}
	return []byte(i.value), nil
}

func (identity) JSONSchemaModel() any { return "" }

type ProcessID struct{ path string }

func ParseProcessID(value string) (ProcessID, error) {
	for part := range strings.SplitSeq(value, pathSeparator) {
		if !validIdentity(part) {
			return ProcessID{}, ErrInvalidIdentity
		}
	}
	return ProcessID{path: value}, nil
}

func (p ProcessID) String() string { return p.path }

// compare orders paths lexically, which places every parent before its children.
func (p ProcessID) compare(other ProcessID) int { return strings.Compare(p.path, other.path) }
func (p ProcessID) Valid() bool                 { return p.path != "" }
func (p ProcessID) IsZero() bool                { return !p.Valid() }

// IsRoot reports whether p names a tree's root process. A missing ID
// has no ancestors either, but cannot own a log.
func (p ProcessID) IsRoot() bool { return p.Valid() && p.Root() == p }

func (p ProcessID) Root() ProcessID {
	root, _, _ := strings.Cut(p.path, pathSeparator)
	return ProcessID{path: root}
}

func (p ProcessID) Parent() (ProcessID, bool) {
	index := strings.LastIndexByte(p.path, '/')
	if index < 0 {
		return ProcessID{}, false
	}
	return ProcessID{path: p.path[:index]}, true
}

func (p ProcessID) Key() (ChildKey, bool) {
	index := strings.LastIndexByte(p.path, '/')
	if index < 0 {
		return ChildKey{}, false
	}
	return ChildKey{identity{p.path[index+1:]}}, true
}

// Depth counts p's ancestors, so a root process has depth zero.
func (p ProcessID) Depth() uint32 { return uint32(strings.Count(p.path, pathSeparator)) }

func (p ProcessID) Child(key ChildKey) (ProcessID, error) {
	if !p.Valid() || !key.Valid() {
		return ProcessID{}, ErrInvalidIdentity
	}
	return ProcessID{path: p.path + pathSeparator + key.String()}, nil
}

// Contains reports whether other lies in the subtree rooted at p. The relation
// is reflexive: a process contains itself.
func (p ProcessID) Contains(other ProcessID) bool {
	for other.Valid() {
		if p == other {
			return true
		}
		parent, ok := other.Parent()
		if !ok {
			return false
		}
		other = parent
	}
	return false
}

func (p ProcessID) MarshalText() ([]byte, error) {
	if !p.Valid() {
		return nil, ErrInvalidIdentity
	}
	return []byte(p.path), nil
}

func (p *ProcessID) UnmarshalText(data []byte) error {
	value, err := ParseProcessID(string(data))
	if err == nil {
		*p = value
	}
	return err
}

func (ProcessID) JSONSchemaModel() any { return "" }

type SignalID struct{ identity }

func ParseSignalID(value string) (SignalID, error) {
	id, err := parseIdentity("signal ID", value)
	return SignalID{id}, err
}

func (s *SignalID) UnmarshalText(data []byte) error {
	value, err := ParseSignalID(string(data))
	if err == nil {
		*s = value
	}
	return err
}

type WaitKey struct{ identity }

func ParseWaitKey(value string) (WaitKey, error) {
	id, err := parseIdentity("wait key", value)
	return WaitKey{id}, err
}

func (w *WaitKey) UnmarshalText(data []byte) error {
	value, err := ParseWaitKey(string(data))
	if err == nil {
		*w = value
	}
	return err
}

type ChildKey struct{ identity }

func ParseChildKey(value string) (ChildKey, error) {
	id, err := parseIdentity("child key", value)
	return ChildKey{id}, err
}

// DeriveChildKey names the child a Strategy starts at one logical position of
// its own progress, so every replay of that Step addresses the same child.
// Each part is length-prefixed before hashing: distinct part lists can never
// derive one key, whatever bytes a part contains.
func DeriveChildKey(namespace string, parts ...string) (ChildKey, error) {
	hash := sha256.New()
	for _, part := range parts {
		hash.Write([]byte(strconv.Itoa(len(part))))
		hash.Write([]byte{childKeyPartSeparator})
		hash.Write([]byte(part))
	}
	return ParseChildKey(namespace + string(childKeyPartSeparator) + hex.EncodeToString(hash.Sum(nil)))
}

const childKeyPartSeparator = ':'

func (c *ChildKey) UnmarshalText(data []byte) error {
	value, err := ParseChildKey(string(data))
	if err == nil {
		*c = value
	}
	return err
}

type EffectID struct {
	Process ProcessID `json:"process"`
	Step    uint64    `json:"step"`
	Index   uint32    `json:"index" jsonwire:"required"`
}

func (e EffectID) Valid() bool  { return e.Process.Valid() && e.Step > 0 }
func (e EffectID) IsZero() bool { return e == EffectID{} }

// Compare is the canonical Effect order: by process path, then by declaration
// within the process. Checkpoints, inspection and recovery list Effects in it.
func (e EffectID) Compare(other EffectID) int {
	return cmp.Or(e.Process.compare(other.Process), cmp.Compare(e.Step, other.Step), cmp.Compare(e.Index, other.Index))
}

// Precedes reports whether e was declared before other by the same process.
// Effects of different processes have no declaration order.
func (e EffectID) Precedes(other EffectID) bool {
	if e.Process != other.Process {
		return false
	}
	return e.Step < other.Step || e.Step == other.Step && e.Index < other.Index
}

func (e EffectID) String() string {
	if !e.Valid() {
		return ""
	}
	return e.Process.String() + pathSeparator + strconv.FormatUint(e.Step, 10) + pathSeparator + strconv.FormatUint(uint64(e.Index), 10)
}

func cutLast(value, separator string) (before, after string, found bool) {
	index := strings.LastIndex(value, separator)
	if index < 0 {
		return value, "", false
	}
	return value[:index], value[index+len(separator):], true
}

func ParseEffectID(value string) (EffectID, error) {
	rest, encodedIndex, found := cutLast(value, pathSeparator)
	if !found {
		return EffectID{}, ErrInvalidIdentity
	}
	encodedProcess, encodedStep, found := cutLast(rest, pathSeparator)
	if !found {
		return EffectID{}, ErrInvalidIdentity
	}
	process, err := ParseProcessID(encodedProcess)
	if err != nil {
		return EffectID{}, err
	}
	step, err := strconv.ParseUint(encodedStep, 10, 64)
	if err != nil || step == 0 {
		return EffectID{}, ErrInvalidIdentity
	}
	index, err := strconv.ParseUint(encodedIndex, 10, 32)
	if err != nil {
		return EffectID{}, ErrInvalidIdentity
	}
	id := EffectID{Process: process, Step: step, Index: uint32(index)}
	if id.String() != value {
		return EffectID{}, ErrInvalidIdentity
	}
	return id, nil
}

func (e *EffectID) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !e.Valid() {
		return ErrInvalidIdentity
	}
	return jsoncodec.Encode(encoder, (*effectIDWire)(e))
}

func (e *EffectID) UnmarshalJSON(data []byte) error {
	value, err := jsonwire.Decode[effectIDWire](data)
	if err != nil {
		return err
	}
	candidate := EffectID(value)
	if !candidate.Valid() {
		return ErrInvalidIdentity
	}
	*e = candidate
	return nil
}

func (EffectID) JSONSchemaModel() any { return effectIDWire{} }

type effectIDWire EffectID

// Epoch fences writers: each Activated advances it, and a Store rejects any
// batch appended under an older one.
type Epoch uint64

func (e Epoch) after(record Record) Epoch {
	if _, activated := record.(Activated); activated {
		return e + 1
	}
	return e
}

// LSN is a record's 1-based position in its tree's log, and therefore also a
// resumable observation cursor.
type LSN uint64
