package coordination

import (
	"context"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/jsonschema"
)

func TestConstructionRejectsInvalidDeclarations(t *testing.T) {
	build := conformancetest.Build
	until := func(started time.Time, _ string) time.Time { return started }
	echo := cleanupChild(build, "test.echo", func(_ context.Context, input string) (string, error) { return input, nil })
	cleaner := cleanupChild(build, "test.cleaner", func(context.Context, CleanupInput[string]) (string, error) { return "", nil })
	for name, compile := range map[string]func() error{
		"timer name": func() error {
			_, err := CompileTimer(build, TimerConfig[string]{Name: "invalid name", Description: "Wait.", Until: until, Revision: "now"})
			return err
		},
		"timer description": func() error {
			_, err := CompileTimer(build, TimerConfig[string]{Name: "test.timer", Until: until, Revision: "now"})
			return err
		},
		"timer instant": func() error {
			_, err := CompileTimer(build, TimerConfig[string]{Name: "test.timer", Description: "Wait.", Revision: "now"})
			return err
		},
		"timer revision": func() error {
			_, err := CompileTimer(build, TimerConfig[string]{Name: "test.timer", Description: "Wait.", Until: until})
			return err
		},
		"gate name": func() error {
			_, err := CompileInputGate[string, string](build, InputGateConfig{Description: "Ask."})
			return err
		},
		"gate answer bound": func() error {
			_, err := CompileInputGate[string, string](build, InputGateConfig{Name: "test.gate", Description: "Ask.", MaxAnswerBytes: -1})
			return err
		},
		"gate schema of its port": func() error {
			_, err := CompileInputGate[string, int](build, InputGateConfig{Name: "test.gate", Description: "Ask.", AnswerSchema: must(jsonschema.For[string]())})
			return err
		},
		"cleanup without a body": func() error {
			_, err := CompileCleanup[string, string](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Cleanup: cleaner, Grace: time.Second})
			return err
		},
		"cleanup without a grace": func() error {
			_, err := CompileCleanup[string, string](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Body: echo, Cleanup: cleaner})
			return err
		},
		"cleanup of another input": func() error {
			_, err := CompileCleanup[string, string](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Body: echo, Cleanup: echo, Grace: time.Second})
			return err
		},
		"cleanup of another port": func() error {
			_, err := CompileCleanup[string, int](build, CleanupConfig{Name: "test.cleanup", Description: "Clean up.", Body: echo, Cleanup: cleaner, Grace: time.Second})
			return err
		},
	} {
		if compile() == nil {
			t.Errorf("%s: an invalid declaration compiled", name)
		}
	}
}
