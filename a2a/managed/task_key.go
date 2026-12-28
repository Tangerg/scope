package managed

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"strings"
	"unicode/utf8"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/agent/run"
)

const (
	maxMessageIDBytes      = 1024
	maxContextIDBytes      = 1024
	maxTaskIDBytes         = 1500
	authorityScopePrefix   = "a2a:"
	generatedContextPrefix = "ctx:"
	taskIDSeparator        = "."
)

type taskKey struct {
	id      sdka2a.TaskID
	context string
	start   run.StartID
}

func taskKeyFromMessage(scope string, message *sdka2a.Message) (taskKey, error) {
	if message == nil || strings.TrimSpace(message.ID) == "" || len(message.ID) > maxMessageIDBytes || len(message.ContextID) > maxContextIDBytes || !utf8.ValidString(message.ID) || !utf8.ValidString(message.ContextID) {
		return taskKey{}, sdka2a.ErrInvalidParams
	}
	if message.TaskID != "" {
		key, err := parseTaskKey(scope, message.TaskID)
		if err != nil {
			return taskKey{}, err
		}
		if message.ContextID != "" && message.ContextID != key.context {
			return taskKey{}, sdka2a.ErrInvalidParams
		}
		return key, nil
	}
	contextID := message.ContextID
	if contextID == "" {
		id, err := identityDigest(scope, message.ID)
		if err != nil {
			return taskKey{}, sdka2a.ErrInvalidParams
		}
		contextID = generatedContextPrefix + id
	}
	key, err := identityDigest(contextID, message.ID)
	if err != nil {
		return taskKey{}, sdka2a.ErrInvalidParams
	}
	token := base64.RawURLEncoding.EncodeToString([]byte(contextID)) + taskIDSeparator + key
	return parseTaskKey(scope, sdka2a.TaskID(token))
}

func parseTaskKey(scope string, id sdka2a.TaskID) (taskKey, error) {
	if len(id) > maxTaskIDBytes {
		return taskKey{}, sdka2a.ErrTaskNotFound
	}
	contextToken, messageDigest, ok := strings.Cut(string(id), taskIDSeparator)
	if !ok || len(messageDigest) != hex.EncodedLen(sha256.Size) {
		return taskKey{}, sdka2a.ErrTaskNotFound
	}
	if _, err := hex.DecodeString(messageDigest); err != nil {
		return taskKey{}, sdka2a.ErrTaskNotFound
	}
	text, err := base64.RawURLEncoding.DecodeString(contextToken)
	if err != nil || len(text) == 0 || len(text) > maxContextIDBytes || !utf8.Valid(text) || base64.RawURLEncoding.EncodeToString(text) != contextToken {
		return taskKey{}, sdka2a.ErrTaskNotFound
	}
	key, err := identityDigest(string(id))
	if err != nil {
		return taskKey{}, sdka2a.ErrTaskNotFound
	}
	return taskKey{id: id, context: string(text), start: run.StartID{Scope: scope, Key: key}}, nil
}

func identityDigest(parts ...string) (string, error) {
	encoded, err := jsonv2.Marshal(parts)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
