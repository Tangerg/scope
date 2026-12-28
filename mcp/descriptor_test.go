package mcp

import (
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/jsonschema"
)

func TestDescriptorRejectsMissingOrNonObjectSchema(t *testing.T) {
	for _, schema := range []any{nil, "", `{"type":"object"}`, []any{}, map[string]any{"type": "array"}} {
		if _, err := newDescriptorSnapshot(sdkmcp.Tool{Name: "remote", InputSchema: schema}, "public"); err == nil {
			t.Fatalf("input schema %#v was admitted", schema)
		}
	}
}

func TestDescriptorSnapshotOwnsOnlyProjectedSDKValues(t *testing.T) {
	destructive := false
	original := sdkmcp.Tool{
		Name: "remote", Description: "original",
		InputSchema:  map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string"}}},
		OutputSchema: map[string]any{"type": "integer"},
		Annotations:  &sdkmcp.ToolAnnotations{DestructiveHint: &destructive, OpenWorldHint: new(false)},
	}
	snapshot, err := newDescriptorSnapshot(original, "public")
	if err != nil {
		t.Fatal(err)
	}
	original.Name = "mutated"
	original.Description = "mutated"
	original.InputSchema.(map[string]any)["type"] = "array"
	original.OutputSchema.(map[string]any)["type"] = "string"
	*original.Annotations.DestructiveHint = true
	*original.Annotations.OpenWorldHint = true
	definition := snapshot.definition
	if snapshot.remoteName != "remote" || definition.Name != "public" || definition.Description != "original" {
		t.Errorf("snapshot of %q = %q, %q, want remote, public, original", snapshot.remoteName, definition.Name, definition.Description)
	}
	for _, test := range []struct {
		schema         jsonschema.Schema
		valid, invalid string
	}{
		{schema: definition.InputSchema, valid: `{"x":"text"}`, invalid: `{"x":1}`},
		{schema: definition.OutputSchema, valid: `3`, invalid: `"3"`},
	} {
		if err := test.schema.Validate([]byte(test.valid)); err != nil {
			t.Errorf("schema %s rejects %s: %v", test.schema.JSON(), test.valid, err)
		}
		if err := test.schema.Validate([]byte(test.invalid)); err == nil {
			t.Errorf("schema %s admits %s", test.schema.JSON(), test.invalid)
		}
	}
	if hints := snapshot.toolAnnotations; *hints.DestructiveHint || *hints.OpenWorldHint {
		t.Errorf("destructive and open-world hints = %t, %t, want false", *hints.DestructiveHint, *hints.OpenWorldHint)
	}
}
