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
)

const maxIdentityBytes = 256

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

func (i identity) AppendText(dst []byte) ([]byte, error) {
	if !i.Valid() {
		return dst, ErrInvalidIdentity
	}
	return append(dst, i.value...), nil
}

func (i identity) MarshalText() ([]byte, error) { return i.AppendText(nil) }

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

func (p ProcessID) compare(other ProcessID) int { return strings.Compare(p.path, other.path) }
func (p ProcessID) Valid() bool                 { return p.path != "" }

// IsRoot reports whether p is the root of a tree. The zero ProcessID is not.
func (p ProcessID) IsRoot() bool { return p.Valid() && p.Root() == p }

func (p ProcessID) Root() ProcessID {
	root, _, _ := strings.Cut(p.path, pathSeparator)
	return ProcessID{path: root}
}

func (p ProcessID) Parent() (ProcessID, bool) {
	parent, _, found := strings.CutLast(p.path, pathSeparator)
	if !found {
		return ProcessID{}, false
	}
	return ProcessID{path: parent}, true
}

func (p ProcessID) parentEffect(pos EffectPosition) EffectID {
	parent, _ := p.Parent()
	return pos.ID(parent)
}

// Key returns the key that the parent of p started it under. A root has none:
// its key is the zero ChildKey, which belongs to no child.
func (p ProcessID) Key() (ChildKey, bool) {
	_, key, found := strings.CutLast(p.path, pathSeparator)
	return ChildKey{identity{key}}, found
}

// Depth returns the number of ancestors of p.
func (p ProcessID) Depth() uint32 { return uint32(strings.Count(p.path, pathSeparator)) }

func (p ProcessID) Child(key ChildKey) (ProcessID, error) {
	if !p.Valid() || !key.Valid() {
		return ProcessID{}, ErrInvalidIdentity
	}
	return ProcessID{path: p.path + pathSeparator + key.String()}, nil
}

// Contains reports whether other is p or a descendant of p.
func (p ProcessID) Contains(other ProcessID) bool {
	suffix, matched := strings.CutPrefix(other.path, p.path)
	return p.Valid() && matched && (suffix == "" || strings.HasPrefix(suffix, pathSeparator))
}

func (p ProcessID) AppendText(dst []byte) ([]byte, error) {
	if !p.Valid() {
		return dst, ErrInvalidIdentity
	}
	return append(dst, p.path...), nil
}

func (p ProcessID) MarshalText() ([]byte, error) { return p.AppendText(nil) }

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

// WaitKey names one question of a process for the life of its log. A process
// that withdraws a Wait can offer it again, unchanged, under the same key. A
// key that was answered cannot be used again.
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

func (w WaitKey) ID(owner ProcessID) WaitID { return WaitID{Process: owner, Key: w} }

// WaitID is a WaitKey with the process that chose it. ParseWaitID accepts its
// text form.
type WaitID struct {
	Process ProcessID
	Key     WaitKey
}

func (w WaitID) Valid() bool { return w.Process.Valid() && w.Key.Valid() }

func (w WaitID) String() string {
	path, _ := w.AppendText(nil)
	return string(path)
}

func (w WaitID) AppendText(dst []byte) ([]byte, error) {
	if !w.Valid() {
		return dst, ErrInvalidIdentity
	}
	dst = append(dst, w.Process.path...)
	dst = append(dst, pathSeparator...)
	return append(dst, w.Key.value...), nil
}

func ParseWaitID(value string) (WaitID, error) {
	encodedProcess, encodedKey, found := strings.CutLast(value, pathSeparator)
	if !found {
		return WaitID{}, ErrInvalidIdentity
	}
	process, err := ParseProcessID(encodedProcess)
	if err != nil {
		return WaitID{}, err
	}
	key, err := ParseWaitKey(encodedKey)
	if err != nil {
		return WaitID{}, err
	}
	return key.ID(process), nil
}

func (w *WaitID) UnmarshalText(data []byte) error {
	value, err := ParseWaitID(string(data))
	if err == nil {
		*w = value
	}
	return err
}

func (WaitID) JSONSchemaModel() any { return "" }

// ChildKey names a child within its parent. A parent cannot use a key again,
// except one whose [StartRejection] it has received.
type ChildKey struct{ identity }

func ParseChildKey(value string) (ChildKey, error) {
	id, err := parseIdentity("child key", value)
	return ChildKey{id}, err
}

func (c ChildKey) compare(other ChildKey) int { return strings.Compare(c.value, other.value) }

// DeriveChildKey returns a key for parts within namespace. Different lists of
// parts have different keys, whatever bytes the parts contain.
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

// EffectPosition identifies an Effect within its process: the Step that
// declared it and its index there.
type EffectPosition struct {
	Step  uint64
	Index uint32
}

func (e EffectPosition) Valid() bool { return e.Step > 0 }

func (e EffectPosition) ID(owner ProcessID) EffectID {
	return EffectID{Process: owner, Step: e.Step, Index: e.Index}
}

// Compare orders positions by Step and then by index.
func (e EffectPosition) Compare(other EffectPosition) int {
	return cmp.Or(cmp.Compare(e.Step, other.Step), cmp.Compare(e.Index, other.Index))
}

func (e EffectPosition) AppendText(dst []byte) ([]byte, error) {
	if !e.Valid() {
		return dst, ErrInvalidIdentity
	}
	return e.appendTo(dst), nil
}

func (e EffectPosition) appendTo(dst []byte) []byte {
	dst = strconv.AppendUint(dst, e.Step, 10)
	dst = append(dst, pathSeparator...)
	return strconv.AppendUint(dst, uint64(e.Index), 10)
}

func parsePosition(encodedStep, encodedIndex string) (EffectPosition, error) {
	step, err := strconv.ParseUint(encodedStep, 10, 64)
	if err != nil || strings.HasPrefix(encodedStep, "0") {
		return EffectPosition{}, ErrInvalidIdentity
	}
	index, err := strconv.ParseUint(encodedIndex, 10, 32)
	if err != nil || len(encodedIndex) > 1 && encodedIndex[0] == '0' {
		return EffectPosition{}, ErrInvalidIdentity
	}
	return EffectPosition{Step: step, Index: uint32(index)}, nil
}

func readEffectToken(decoder *jsontext.Decoder) (jsontext.Token, error) {
	token, err := decoder.ReadToken()
	if err != nil {
		return jsontext.Token{}, err
	}
	if token.Kind() != jsontext.KindString {
		return jsontext.Token{}, ErrInvalidIdentity
	}
	return token, nil
}

func (e *EffectPosition) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	path, err := readEffectToken(decoder)
	if err != nil {
		return err
	}
	step, index, _ := strings.Cut(path.String(), pathSeparator)
	pos, err := parsePosition(step, index)
	if err == nil {
		*e = pos
	}
	return err
}

func (EffectPosition) JSONSchemaModel() any { return "" }

// EffectID is an EffectPosition with the process that declared the Effect.
// ParseEffectID accepts its text form.
type EffectID struct {
	Process ProcessID
	Step    uint64
	Index   uint32
}

func (e EffectID) Position() EffectPosition { return EffectPosition{Step: e.Step, Index: e.Index} }

func (e EffectID) Valid() bool { return e.Process.Valid() && e.Position().Valid() }

// Compare orders IDs by process and then by position.
func (e EffectID) Compare(other EffectID) int {
	return cmp.Or(e.Process.compare(other.Process), e.Position().Compare(other.Position()))
}

// Precedes reports whether the same process declared e before other.
func (e EffectID) Precedes(other EffectID) bool {
	return e.Process == other.Process && e.Position().Compare(other.Position()) < 0
}

func (e EffectID) String() string {
	path, _ := e.AppendText(nil)
	return string(path)
}

func (e EffectID) AppendText(dst []byte) ([]byte, error) {
	if !e.Valid() {
		return dst, ErrInvalidIdentity
	}
	dst = append(dst, e.Process.path...)
	dst = append(dst, pathSeparator...)
	return e.Position().appendTo(dst), nil
}

func ParseEffectID(value string) (EffectID, error) {
	rest, encodedIndex, found := strings.CutLast(value, pathSeparator)
	if !found {
		return EffectID{}, ErrInvalidIdentity
	}
	encodedProcess, encodedStep, found := strings.CutLast(rest, pathSeparator)
	if !found {
		return EffectID{}, ErrInvalidIdentity
	}
	process, err := ParseProcessID(encodedProcess)
	if err != nil {
		return EffectID{}, err
	}
	pos, err := parsePosition(encodedStep, encodedIndex)
	if err != nil {
		return EffectID{}, err
	}
	return pos.ID(process), nil
}

func (e *EffectID) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	path, err := readEffectToken(decoder)
	if err != nil {
		return err
	}
	id, err := ParseEffectID(path.String())
	if err == nil {
		*e = id
	}
	return err
}

func (EffectID) JSONSchemaModel() any { return "" }

// Epoch counts the writers of a tree. Each Activated starts a new one, and a
// Store rejects a batch of an older one.
type Epoch uint64

func (e Epoch) after(record Record) Epoch {
	if _, activated := record.(Activated); activated {
		return e + 1
	}
	return e
}

// LSN is the position of a record in the log of its tree, starting at one.
type LSN uint64

const (
	startLSN      LSN = 1
	activationLSN     = startLSN + 1
)

func (l LSN) maxActivations() Epoch { return Epoch(l - startLSN) }
