package interaction_test

import (
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
)

func TestToolDirectoryOwnsAUniqueOrderedSearchScope(t *testing.T) {
	source := []interaction.ToolCandidate{{Name: "weather", Description: "forecast"}, {Name: "archive"}}
	directory, err := interaction.NewToolDirectory(source)
	if err != nil {
		t.Fatal(err)
	}
	if source[0].Name != "weather" || directory.Len() != 2 || directory.At(0).Name != "archive" {
		t.Fatal("sorting changed the caller's slice or failed to order the directory")
	}
	slices.Reverse(source)
	other, err := interaction.NewToolDirectory(source)
	if err != nil || !directory.Equal(other) || !directory.Equal(directory) {
		t.Fatalf("equal scopes diverged: %v", err)
	}
	source[1].Description = "stale"
	changed, err := interaction.NewToolDirectory(source)
	if err != nil || directory.Equal(changed) {
		t.Fatalf("changed description shared a projection: %v", err)
	}
	projected := directory.At(1)
	projected.Name = "other"
	if got, ok := directory.Lookup("weather"); !ok || got.Name == projected.Name || got.Description != "forecast" {
		t.Fatalf("scope escaped through a projection: %+v", got)
	}
	if _, ok := directory.Lookup("Weather"); ok {
		t.Fatal("lookup changed the exact name")
	}
	var empty interaction.ToolDirectory
	snapshot, err := interaction.NewToolDirectory(nil)
	if err != nil || empty.Len() != 0 || !empty.Equal(snapshot) || empty.Equal(directory) {
		t.Fatalf("empty scope: %v", err)
	}
}

func TestToolDirectoryRejectsAmbiguousOrUnrepresentableCandidates(t *testing.T) {
	for _, candidates := range [][]interaction.ToolCandidate{
		{{Name: "weather"}, {Name: "weather", Description: "second"}},
		{{Name: "weather.lookup"}}, {{Name: ""}}, {{Name: "name", Description: "\xff"}},
	} {
		if directory, err := interaction.NewToolDirectory(candidates); err == nil || directory.Len() != 0 {
			t.Fatalf("admitted invalid directory: %#v", candidates)
		}
	}
}
