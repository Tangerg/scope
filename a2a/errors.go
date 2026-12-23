package a2a

import (
	"errors"
	"fmt"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
)

var (
	ErrUnsupportedContent = errors.New("a2a: content cannot be represented as plain text")
	ErrNilCard            = errors.New("a2a: agent card must not be nil")
	ErrInvalidCard        = errors.New("a2a: invalid agent card")

	ErrNilTaskStore           = errors.New("a2a: task store must not be nil")
	ErrNilProtocolHandler     = errors.New("a2a: protocol handler must not be nil")
	ErrInvalidMaxRequestBytes = errors.New("a2a: maximum request bytes must not be negative")

	ErrNilAgent = errors.New("a2a: agent must not be nil")

	ErrEmptyCardURL        = errors.New("a2a: card URL must not be empty")
	ErrInvalidCardURL      = errors.New("a2a: invalid card URL")
	ErrInvalidCardTimeout  = errors.New("a2a: card timeout must not be negative")
	ErrInvalidCardMaxBytes = errors.New("a2a: card maximum bytes must not be negative")
	ErrInvalidRPCOrigin    = errors.New("a2a: invalid allowed RPC origin")

	ErrInvalidRPCInterface = errors.New("a2a: invalid RPC interface")

	ErrInvalidResult = errors.New("a2a: invalid send-message result")
)

var errNilAgentSequence = errors.New("a2a: agent returned a nil output sequence")

// RemoteAgentError reports that a remote task did not complete. It is the cause
// of a [github.com/Tangerg/scope/core/tool.Failure] if the task failed, was
// canceled, or was rejected. Otherwise the task may still continue.
type RemoteAgentError struct {
	State sdka2a.TaskState

	Detail string
}

func (r *RemoteAgentError) Error() string {
	if r == nil {
		return "a2a: remote agent task did not complete successfully"
	}
	if r.Detail != "" {
		return fmt.Sprintf("a2a: remote agent task did not complete successfully (state %s): %s", r.State, r.Detail)
	}
	return fmt.Sprintf("a2a: remote agent task did not complete successfully (state %s)", r.State)
}
