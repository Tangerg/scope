package moderation_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/moderation"
)

func flaggedOutputs(t *testing.T, count int) []*moderation.Output {
	t.Helper()
	built := make([]*moderation.Output, 0, count)
	for range count {
		output, err := moderation.NewOutput(
			moderation.Categories{"hate": {Flagged: false, Score: 0.1}},
			metadata.Map{},
		)
		if err != nil {
			t.Fatal(err)
		}
		built = append(built, output)
	}
	return built
}

func TestValidateForRequiresOneVerdictPerInput(t *testing.T) {
	t.Parallel()

	request, err := moderation.NewRequest([]string{"first", "second", "third"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		name  string
		count int
		want  error
	}{
		{name: "one per input", count: 3},
		{name: "one input unjudged", count: 2, want: moderation.ErrInvalidResponse},
		{name: "a verdict for no input", count: 4, want: moderation.ErrInvalidResponse},
	} {
		t.Run(sample.name, func(t *testing.T) {
			response := &moderation.Response{
				Outputs:  flaggedOutputs(t, sample.count),
				Metadata: &moderation.ResponseMetadata{Model: "model"},
			}
			if err := response.ValidateFor(request); !errors.Is(err, sample.want) {
				t.Fatalf("ValidateFor() = %v, want %v", err, sample.want)
			}
		})
	}
}
