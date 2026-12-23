package managed

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	jsonv2 "encoding/json/v2"
	"time"

	"github.com/Tangerg/scope/agent/run"
)

const (
	resumeKeyBytes      = 32
	maximumTokenBytes   = 8 << 10
	authorizationDomain = "scope.mcp.managed"
)

type callAuthority struct {
	Domain, Program, Name, Native, Session string
	Start                                  run.StartID
	Arguments                              [sha256.Size]byte
}

type issuer struct {
	cipher   cipher.AEAD
	lifetime time.Duration
}

type continuation struct {
	OwnerHash [sha256.Size]byte
	Wait      run.WaitKey
	Expires   time.Time
}

func (c continuation) resolve(ctx context.Context, runtime *run.Runtime, head run.TreeInspection) (run.WaitID, error) {
	for _, process := range head.Processes {
		if c.ownedBy(process.ID) {
			return c.Wait.ID(process.ID), nil
		}
	}
	return c.resolveReaped(ctx, runtime, head.Root)
}

func (c continuation) resolveReaped(ctx context.Context, runtime *run.Runtime, root run.ProcessID) (run.WaitID, error) {
	history, err := runtime.History(ctx, root)
	if err != nil {
		return run.WaitID{}, unavailable(err)
	}
	for _, entry := range history.Entries {
		if started, ok := entry.Start(); ok && c.ownedBy(started.Process) {
			return c.Wait.ID(started.Process), nil
		}
	}
	return run.WaitID{}, errContinuation
}

func (c continuation) ownedBy(process run.ProcessID) bool {
	return hashOwner(process) == c.OwnerHash
}

func hashOwner(process run.ProcessID) [sha256.Size]byte {
	return sha256.Sum256([]byte(process.String()))
}

func newIssuer(key [resumeKeyBytes]byte, lifetime time.Duration) (issuer, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return issuer{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return issuer{}, err
	}
	return issuer{cipher: aead, lifetime: lifetime}, nil
}

func (i issuer) seal(wait run.WaitID, auth []byte) (string, error) {
	raw, err := jsonv2.Marshal(continuation{
		OwnerHash: hashOwner(wait.Process),
		Wait:      wait.Key,
		Expires:   time.Now().Add(i.lifetime).UTC(),
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(i.cipher.Seal(nil, nil, raw, auth)), nil
}

func (i issuer) open(token string, auth []byte) (continuation, error) {
	var c continuation
	if len(token) == 0 || len(token) > maximumTokenBytes {
		return c, errContinuation
	}
	buf, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return c, errContinuation
	}
	raw, err := i.cipher.Open(nil, nil, buf, auth)
	if err != nil {
		return c, errContinuation
	}
	if err = jsonv2.Unmarshal(raw, &c, jsonv2.RejectUnknownMembers(true)); err != nil || !c.Wait.Valid() || !time.Now().Before(c.Expires) {
		return continuation{}, errContinuation
	}
	return c, nil
}
