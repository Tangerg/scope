package redis

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/session"
)

const (
	messagesSuffix = ":messages"
	ledgerSuffix   = ":receipts"
)

type conversationKeyspace struct{ prefix string }

func (c conversationKeyspace) validate() error {
	if strings.ContainsAny(c.prefix, "{}") {
		return errors.New("redis: KeyPrefix must not contain conversation hash-tag delimiters")
	}
	return nil
}

func (c conversationKeyspace) tagged(id session.ConversationID) string {
	return c.prefix + "{" + base64.RawURLEncoding.EncodeToString([]byte(id)) + "}"
}

func (c conversationKeyspace) messages(id session.ConversationID) string {
	return c.tagged(id) + messagesSuffix
}

func (c conversationKeyspace) ledger(id session.ConversationID) string {
	return c.tagged(id) + ledgerSuffix
}

func (c conversationKeyspace) pattern() string {
	return scanPatternEscaper.Replace(c.prefix) + "{*}" + messagesSuffix
}

func (c conversationKeyspace) conversation(key string) (session.ConversationID, bool, error) {
	encoded, ok := strings.CutPrefix(key, c.prefix+"{")
	if !ok {
		return "", false, nil
	}
	encoded, ok = strings.CutSuffix(encoded, "}"+messagesSuffix)
	if !ok {
		return "", false, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", false, fmt.Errorf("redis: malformed history key: %w", err)
	}
	id := session.ConversationID(decoded)
	if err := id.Validate(); err != nil {
		return "", false, err
	}
	if c.messages(id) != key {
		return "", false, errors.New("redis: noncanonical history key")
	}
	return id, true, nil
}
