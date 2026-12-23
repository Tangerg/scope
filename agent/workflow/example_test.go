package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func download(build run.Build, name string, fetch func(page string) (string, error)) run.ChildBinding {
	program := must(operation.Compile(build, operation.Config[string, string]{
		Name: name, Description: "Download one page.", Safety: operation.ReadOnly,
		Perform: func(_ context.Context, request operation.Request[string]) (string, error) {
			return fetch(request.Input)
		},
	}))
	return run.ChildBinding{Program: program.Erase(), Timeout: 5 * time.Second}
}

func ExampleFirst() {
	runtime := must(run.New(context.Background(), run.Config{Build: "example", Store: run.NewMemoryStore()}))
	mirrored := must(workflow.First(workflow.FirstConfig{
		ID: "download", MaxConcurrency: 1,
		Branches: []workflow.Branch{
			{ID: "origin", Child: download(runtime.Build(), "example.origin", func(string) (string, error) { return "", errors.New("connection reset") })},
			{ID: "mirror", Child: download(runtime.Build(), "example.mirror", func(page string) (string, error) { return page + " from the mirror", nil })},
		},
	}))
	program := must(workflow.Compile[string, string](runtime.Build(), workflow.Config{
		Name: "example.fallback", Description: "Download a page from the first server that has it.", Stages: []workflow.Stage{mirrored},
	}))
	fmt.Println(must(runtime.Run(context.Background(), program, "index.html")))
	// Output: index.html from the mirror
}

func ExampleAttempt() {
	type attempt = workflow.AttemptResult[string]
	runtime := must(run.New(context.Background(), run.Config{Build: "example", Store: run.NewMemoryStore()}))
	calls := 0
	flaky := download(runtime.Build(), "example.flaky", func(page string) (string, error) {
		if calls++; calls < 3 {
			return "", errors.New("connection reset")
		}
		return fmt.Sprintf("%s after %d calls", page, calls), nil
	})
	backoff := must(coordination.CompileTimer(runtime.Build(), coordination.TimerConfig[attempt]{
		Name: "example.backoff", Description: "Wait after a failed attempt.", Revision: "10ms",
		Until: func(started time.Time, last attempt) time.Time {
			if !last.Termination.Valid() {
				return started
			}
			return started.Add(10 * time.Millisecond)
		},
	}))
	again := must(workflow.Compile[attempt, attempt](runtime.Build(), workflow.Config{
		Name: "example.again", Description: "Attempt the download the last attempt was given.", Revision: "input",
		Stages: []workflow.Stage{
			must(workflow.Call("backoff", run.ChildBinding{Program: backoff.Erase()})),
			must(workflow.Transform("page", func(last attempt) (string, error) { return last.Input, nil })),
			must(workflow.Attempt[string]("download", flaky)),
		},
	}))
	retry := must(workflow.Compile[string, string](runtime.Build(), workflow.Config{
		Name: "example.retry", Description: "Download a page in at most five attempts.", Revision: "completed",
		Stages: []workflow.Stage{
			must(workflow.Transform("begin", func(page string) (attempt, error) { return attempt{Input: page}, nil })),
			must(workflow.Loop(workflow.LoopConfig[attempt]{
				ID: "attempts", Body: run.ChildBinding{Program: again.Erase()}, MaxIterations: run.NewQuota(5),
				Until: func(last attempt) (bool, error) { return last.Termination.Status() == run.StatusCompleted, nil },
			})),
			must(workflow.Transform("result", func(last workflow.LoopResult[attempt]) (string, error) { return last.Value.Output[string]() })),
		},
	}))
	fmt.Println(must(runtime.Run(context.Background(), retry, "index.html")))
	// Output: index.html after 3 calls
}

func ExampleMap() {
	type attempt = workflow.AttemptResult[string]
	runtime := must(run.New(context.Background(), run.Config{Build: "example", Store: run.NewMemoryStore()}))
	sparse := download(runtime.Build(), "example.sparse", func(page string) (string, error) {
		if page == "missing.html" {
			return "", errors.New("not found")
		}
		return "contents of " + page, nil
	})
	item := must(workflow.Compile[string, attempt](runtime.Build(), workflow.Config{
		Name: "example.item", Description: "Attempt one download.", Stages: []workflow.Stage{must(workflow.Attempt[string]("download", sparse))},
	}))
	program := must(workflow.Compile[[]string, []attempt](runtime.Build(), workflow.Config{
		Name: "example.site", Description: "Download every page there is.",
		Stages: []workflow.Stage{must(workflow.Map(workflow.MapConfig[string, attempt]{
			ID: "pages", Child: run.ChildBinding{Program: item.Erase()}, MaxConcurrency: 2, MaxItems: 100,
		}))},
	}))
	for _, page := range must(runtime.Run(context.Background(), program, []string{"index.html", "missing.html", "about.html"})) {
		contents, err := page.Output[string]()
		fmt.Printf("%s: %q, %v\n", page.Input, contents, err)
	}
	// Output:
	// index.html: "contents of index.html", <nil>
	// missing.html: "", not found
	// about.html: "contents of about.html", <nil>
}
