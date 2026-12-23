package workflow

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// BindingTopology is a function-free projection of one exact child binding.
// ID is present only for a Branch of a Switch, First or Fork.
type BindingTopology struct {
	ID           string            `json:"id,omitempty"`
	Program      run.ProgramRef    `json:"program"`
	InputSchema  jsonschema.Schema `json:"input_schema"`
	OutputSchema jsonschema.Schema `json:"output_schema"`
	// TimeoutNS is how long each child may run; it is absent when nothing bounds it.
	TimeoutNS int64 `json:"timeout_ns,omitzero"`
	// Budget is the non-renewable allocation for each child start.
	Budget       run.Budget        `json:"budget"`
	Capabilities run.CapabilitySet `json:"capabilities"`
}

// StageTopology is a function-free projection of one sealed Stage. Limits are
// present only for the Stage kinds that own them.
type StageTopology struct {
	ID           string            `json:"id"`
	Kind         StageKind         `json:"kind"`
	InputSchema  jsonschema.Schema `json:"input_schema"`
	OutputSchema jsonschema.Schema `json:"output_schema"`
	// Bindings are exact child bindings in stable declaration order.
	Bindings []BindingTopology `json:"bindings,omitempty"`
	// MaxConcurrency bounds the children a First, Fork or Map runs at once.
	MaxConcurrency uint32 `json:"max_concurrency,omitzero"`
	// MaxItems is the maximum accepted Map input length.
	MaxItems uint32 `json:"max_items,omitzero"`
	// MaxIterations is present only for a Loop, including an unlimited Loop.
	MaxIterations *run.Quota `json:"max_iterations,omitzero"`
}

// Topology is a detached definition-derived, function-free projection for
// diagnostics, documentation, UI rendering, and program audit. Mutating a
// projection never changes the definition or a later projection.
type Topology struct {
	Descriptor run.Descriptor `json:"descriptor"`
	// Stages are projected in execution order.
	Stages []StageTopology `json:"stages"`
}

// TopologyOf exposes the workflow structure without exposing its execution owner.
func TopologyOf[I, O any](program run.Program[I, O]) (Topology, error) {
	definition, ok := program.Definition().(*definition)
	if !program.Valid() || !ok {
		return Topology{}, run.ErrInvalidProgram
	}
	return definition.Topology(), nil
}
