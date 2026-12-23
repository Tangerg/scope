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

// Valid reports whether a Host may submit the identity. The foreground scope
// belongs to Runtime.Run, whose random keys must not collide with Host keys.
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
	// Deadline ends the process as timed out once it is reached, whichever writer
	// then holds the tree. It is part of the intent, so a retry repeats it. Zero
	// sets none. A parent gives its child the Timeout of a [ChildBinding] instead.
	Deadline time.Time
	// RequireExisting reconnects to a prior acceptance with the same intent.
	// If the log is absent, Start returns ErrTreeNotFound without admitting work.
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
