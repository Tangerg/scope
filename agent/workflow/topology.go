package workflow

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// BindingTopology describes a child of a Stage. ID is set only for a Branch.
type BindingTopology struct {
	ID           string            `json:"id,omitempty"`
	Program      run.ProgramRef    `json:"program"`
	InputSchema  jsonschema.Schema `json:"input_schema"`
	OutputSchema jsonschema.Schema `json:"output_schema"`
	// TimeoutNS is absent if nothing bounds the child.
	TimeoutNS    int64             `json:"timeout_ns,omitzero"`
	Budget       run.Budget        `json:"budget"`
	Capabilities run.CapabilitySet `json:"capabilities"`
}

// StageTopology describes a Stage. Its limits are set only for the kinds of
// Stage that have them.
type StageTopology struct {
	ID             string            `json:"id"`
	Kind           StageKind         `json:"kind"`
	InputSchema    jsonschema.Schema `json:"input_schema"`
	OutputSchema   jsonschema.Schema `json:"output_schema"`
	Bindings       []BindingTopology `json:"bindings,omitempty"`
	MaxConcurrency uint32            `json:"max_concurrency,omitzero"`
	MaxItems       uint32            `json:"max_items,omitzero"`
	// MaxIterations is set for every Loop, even an unlimited one.
	MaxIterations *run.Quota `json:"max_iterations,omitzero"`
}

// Topology describes the structure of a Workflow, without its callbacks.
type Topology struct {
	Descriptor run.Descriptor  `json:"descriptor"`
	Stages     []StageTopology `json:"stages"`
}

// TopologyOf returns ErrInvalidProgram unless program came from [Compile].
func TopologyOf[I, O any](program run.Program[I, O]) (Topology, error) {
	definition, ok := program.Definition().(*definition)
	if !program.Valid() || !ok {
		return Topology{}, run.ErrInvalidProgram
	}
	return definition.Topology(), nil
}
