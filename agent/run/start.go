package run

import (
	"crypto/rand"
	"errors"
	"fmt"
	"time"
)

var ErrInvalidStartID = errors.New("run: invalid start identity")

type StartID struct {
	Scope string `json:"scope"`
	Key   string `json:"key"`
}

// Valid reports whether a Host may use s. Its Scope must not be "run", which
// belongs to Runtime.Run.
func (s StartID) Valid() bool { return s.wellFormed() && s.Scope != foregroundStartScope }

func (s StartID) wellFormed() bool { return validIdentity(s.Scope) && validIdentity(s.Key) }

func (s StartID) Root() ProcessID {
	if !s.wellFormed() {
		return ProcessID{}
	}
	payload, _ := EncodePayload(s)
	return ProcessID{path: payload.digest().hex()}
}

type StartRequest[I any] struct {
	ID    StartID
	Input I
	// Deadline ends the process as timed out, whichever Runtime writes the tree
	// by then. Zero sets none. A retry must repeat it.
	Deadline time.Time
	// RequireExisting returns the process an earlier request started, or
	// ErrTreeNotFound if there is none, and never starts one.
	RequireExisting bool
}

type StartConflictError struct {
	Root   ProcessID
	Intent Digest
}

func (s *StartConflictError) Error() string {
	return fmt.Sprintf("run: start for %s conflicts with committed intent %s", s.Root, s.Intent)
}

const foregroundStartScope = "run"

func foregroundStartID() StartID {
	return StartID{Scope: foregroundStartScope, Key: rand.Text()}
}
