package skills

import (
	"context"
	"errors"
)

// Source finds and loads skills. It must honor ctx, and [errors.Is] must find
// both the error and the cause of ctx in its error.
type Source interface {
	// List returns valid summaries in a stable order and may skip an invalid
	// skill. It must return an I/O or permission error rather than an empty
	// list.
	List(ctx context.Context) ([]Summary, error)
	// Lookup returns the summary of one skill without reading its instructions,
	// so Load may still fail for it. An absent skill is an [ErrSkillNotFound],
	// and invalid metadata an [ErrInvalidSkill].
	Lookup(ctx context.Context, name string) (Summary, error)
	// Load returns one skill, which the caller owns. Only an absent skill is an
	// [ErrSkillNotFound].
	Load(ctx context.Context, name string) (*Skill, error)
}

type ResourceSource interface {
	Source
	ResourceOpener
}

func contextError(ctx context.Context, operation string) error {
	return operationError(operation, contextCause(ctx))
}

// contextCause returns the error of ctx together with its cause. A helper
// returns it to a caller that names the operation.
func contextCause(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	cause := context.Cause(ctx)
	if errors.Is(cause, err) {
		return cause
	}
	return errors.Join(err, cause)
}
