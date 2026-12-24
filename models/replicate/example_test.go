package replicate_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/models/replicate"
)

func ExampleImageInputSchema() {
	options := image.Options{Model: replicate.ModelFlux2Pro, OutputFormat: "image/jpeg", Seed: new(int64(7))}
	_, err := replicate.NewImageModel(context.Background(), replicate.ImageModelConfig{
		APIKey: "example-key", DefaultOptions: options,
		InputSchema: replicate.ImageInputSchema{
			PromptKey:       "prompt",
			SeedKey:         "seed",
			OutputFormatKey: "output_format",
			OutputFormats:   map[media.Type]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"},
			OutputKind:      replicate.FileOutputURI,
		},
	})
	fmt.Println(options.Model, err)
	// Output: black-forest-labs/flux-2-pro <nil>
}
