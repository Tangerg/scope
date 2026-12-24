package elevenlabs_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/models/elevenlabs"
)

func ExampleTranscriptionModelConfig() {
	options := transcription.Options{Model: elevenlabs.ModelScribeV3, Language: "eng"}
	_, err := elevenlabs.NewTranscriptionModel(context.Background(), elevenlabs.TranscriptionModelConfig{
		APIKey: "example-key", DefaultOptions: options,
	})
	fmt.Println(options.Model, options.Language, err)
	// Output: scribe_v3 eng <nil>
}
