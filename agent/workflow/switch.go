package workflow

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// SwitchSelector returns the exact SwitchCase ID to invoke for the current
// value. Like TransformFunc it runs inside the replayed Step, so it must be
// bounded, deterministic and side-effect-free, and it takes no context.
type SwitchSelector[I any] func(input I) (caseID string, err error)

type SwitchCase struct {
	ID    string
	Child run.ChildBinding
}

type SwitchConfig[I any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	Select SwitchSelector[I]

	// Cases is a non-empty list in stable declaration order.
	Cases []SwitchCase
}

// Switch constructs one selected managed child-Process Stage. Every case must
// accept the same I schema and produce one exactly matching output schema.
func Switch[I any](config SwitchConfig[I]) (Stage, error) {
	if !run.QualifiedName(config.ID).Valid() || config.Select == nil || len(config.Cases) == 0 {
		return Stage{}, ErrInvalidStage
	}
	inputSchema, err := jsonschema.For[I]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: Switch %q input schema: %w", ErrInvalidStage, config.ID, err)
	}
	cases, err := namedChildren(config.ID, config.Cases, inputSchema, jsonschema.Schema{})
	if err != nil {
		return Stage{}, err
	}
	selector := config.Select
	selectCase := func(input run.Payload) (string, error) {
		decoded, err := input.Decode[I]()
		if err != nil {
			return "", err
		}
		selected, err := selector(decoded)
		if err != nil {
			return "", fmt.Errorf("Switch %q selector: %w", config.ID, err)
		}
		return selected, nil
	}
	return Stage{
		id: config.ID, kind: StageKindSwitch,
		inputSchema: inputSchema, outputSchema: cases[0].binding.Program.Descriptor().OutputSchema(),
		children: cases, selectCase: selectCase,
	}, nil
}
