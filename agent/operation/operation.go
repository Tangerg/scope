package operation

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Request is one attempt at the call. A repeated attempt has the same EffectID,
// which an [Idempotent] call passes to the external system as its key.
type Request[I any] struct {
	EffectID run.EffectID
	Input    I
}

// Func makes the call. Calls of different processes run concurrently.
//
// An error leaves the outcome Unknown, as does an output that the output schema
// rejects, unless the error is an invocation.Failure or the call is [ReadOnly].
type Func[I, O any] func(ctx context.Context, request Request[I]) (O, error)

// Safety states what a call may leave behind, which decides whether the Runtime
// may repeat it.
type Safety uint8

const (
	// AtMostOnce calls never repeat.
	AtMostOnce Safety = iota
	// Idempotent calls have one effect however often they repeat with one
	// EffectID.
	Idempotent
	// ReadOnly calls leave nothing behind. They may repeat, and any error is a
	// definite failure.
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

// Budget is what one call consumes, however often it repeats. A parent with a
// finite budget grants it to each operation it starts.
func Budget() run.Budget {
	return run.Budget{Steps: run.NewQuota(2), Effects: run.NewQuota(1), Messages: run.NewQuota(1)}
}

type Config[I, O any] struct {
	Name                 string
	Description          string
	Perform              Func[I, O]
	Safety               Safety
	RequiredCapabilities run.CapabilitySet
}

func Compile[I, O any](build run.Build, config Config[I, O]) (run.Program[I, O], error) {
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
	return build.Bind[I, O](run.BindingConfig{
		Definition:    &definition{descriptor: descriptor, policy: policy},
		Dispatcher:    &dispatcher[I, O]{descriptor: descriptor, perform: config.Perform, readOnly: config.Safety == ReadOnly},
		Configuration: policy,
	})
}
