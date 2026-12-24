package ollama

import (
	"errors"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

func TestThinkTakesALevelFromCoreOrANativeValue(t *testing.T) {
	for _, test := range []struct {
		name   string
		effort corechat.ReasoningEffort
		native any
		want   string
		err    error
	}{
		{name: "neither"},
		{name: "level", effort: "max", want: `"max"`},
		{name: "native off", native: false, want: `false`},
		{name: "native on", native: true, want: `true`},
		{name: "native level", native: "low", want: `"low"`},
		{name: "both", effort: "high", native: false, err: metadata.ErrCoreOwnedField},
	} {
		for _, inDefaults := range []bool{false, true} {
			defaults := corechat.Options{Model: "qwen3"}
			request := &corechat.Request{Messages: []corechat.Message{corechat.NewUserMessage(corechat.NewTextPart("hi"))}}
			options := &request.Options
			if inDefaults {
				options = &defaults
			}
			options.ReasoningEffort = test.effort
			if test.native != nil {
				if err := request.Options.Extensions.Set(RequestExtensionKey, map[string]any{"think": test.native}); err != nil {
					t.Fatal(err)
				}
			}
			mapped, err := mapProtocolRequest(defaults, request)
			if !errors.Is(err, test.err) {
				t.Fatalf("%s: error = %v, want %v", test.name, err, test.err)
			}
			if err == nil && string(mapped.Think) != test.want {
				t.Fatalf("%s: think = %s, want %s", test.name, mapped.Think, test.want)
			}
		}
	}
}
