package operation

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Request is one attempt at the call. EffectID stays the same when the Runtime
// repeats the attempt, so it is the key an [Idempotent] call hands to the
// external system.
type Request[I any] struct {
	EffectID run.EffectID
	Input    I
}

// Func performs the call. It must honor ctx, and concurrent processes call it
// concurrently.
//
// An invocation.Failure establishes a definite outcome: the call failed, or
// never ran. Any other error, including an output outside the output schema,
// leaves the outcome Unknown unless the call is [ReadOnly].
type Func[I, O any] func(ctx context.Context, request Request[I]) (O, error)

// Safety states what a call may leave behind outside the log. It decides both
// whether the Runtime may repeat the call and what an error proves.
type Safety uint8

const (
	// AtMostOnce calls never repeat unless a Host resolves their outcome.
	AtMostOnce Safety = iota
	// Idempotent calls leave one result however often one EffectID repeats.
	Idempotent
	// ReadOnly calls leave nothing behind. They may repeat, and every error is
	// a definite failure because there is no external outcome to establish.
	ReadOnly
)

func (s Safety) replay() run.ReplayPolicy {
	switch s {
	case AtMostOnce:
		return run.ReplayPolicyNever
	case Idempotent, ReadOnly:
		return run.ReplayPolicySameIdentity
	default:
		return run.ReplayPolicyInvalid
	}
}

// Budget is what one call consumes, however often its attempt repeats. A parent
// with a finite budget grants it to each operation it starts.
func Budget() run.Budget {
	return run.Budget{Steps: run.NewQuota(2), Effects: run.NewQuota(1), Messages: run.NewQuota(1)}
}

type Config[I, O any] struct {
	Name        string
	Description string
	Perform     Func[I, O]
	Safety      Safety
	// RequiredCapabilities must be granted to the process that makes the call.
	RequiredCapabilities run.CapabilitySet
}

func Compile[I, O any](compiler *run.Compiler, config Config[I, O]) (run.Program[I, O], error) {
	var zero run.Program[I, O]
	policy := run.EffectPolicy{Replay: config.Safety.replay(), RequiredCapabilities: config.RequiredCapabilities}
	if config.Perform == nil || !policy.Valid() {
		return zero, fmt.Errorf("%w: an operation requires Perform and a known Safety", run.ErrInvalidProgram)
	}
	input, err := jsonschema.For[I]()
	if err != nil {
		return zero, err
	}
	output, err := jsonschema.For[O]()
	if err != nil {
		return zero, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: config.Name, Description: config.Description, InputSchema: input, OutputSchema: output,
	})
	if err != nil {
		return zero, err
	}
	return run.Bind[I, O](compiler, run.BindingConfig{
		Definition:    &definition{descriptor: descriptor, policy: policy},
		Dispatcher:    &dispatcher[I, O]{descriptor: descriptor, perform: config.Perform, readOnly: config.Safety == ReadOnly},
		Configuration: policy,
	})
}
