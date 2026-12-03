package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/Tangerg/scope/models/catalog/internal/generator"
)

const failureExitCode = 1

func main() {
	source := flag.String("source", generator.DefaultSource, "models.dev base URL or local static build directory")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := generator.Generate(ctx, generator.Config{Source: *source, Directory: "."}); err != nil {
		fmt.Fprintln(os.Stderr, "catalog generator:", err)
		os.Exit(failureExitCode)
	}
}
