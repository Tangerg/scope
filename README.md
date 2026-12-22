# Scope

Scope is a modular Go foundation for building AI systems. It provides portable contracts and composable infrastructure for models, agents, data pipelines, retrieval, evaluation, tools, interoperability, and observability.

## Position

Scope is a framework and library. Applications select the modules they need and compose them through explicit Go contracts. Provider and storage integrations remain optional leaf modules.

## Boundaries

Scope owns reusable AI infrastructure semantics. It does not own product sessions, dashboards, user identity, billing, marketplaces, deployment catalogs, application persistence, or desktop workflows. Those belong to the host application, such as Flame.

Each capability has one owning package and one public representation. Scope avoids root façades, hidden registration, ambient authority, and provider details in shared contracts.

## Choose an entry

| Need | Canonical APIs | Checked source |
| --- | --- | --- |
| Ordinary structured model calls | `chatclient.New`, `Client.Output`; streaming uses `NewStreamClient` | [Core-only consumer](examples/chat/main.go) |
| Managed execution | `interaction.Compile`, `run.Runtime.Run`, `run.Runtime.Start`, `run.Handle.Await` | [Direct versus managed](examples/agent/direct_vs_managed/main.go) |
| Recovery and remote reconciliation | `run.Store`, `run.Runtime.Recover`, `interaction.SettleToolResult`, `run.Handle.ResolveUnknownEffect` | [Unknown outcomes](examples/agent/reconciliation/doc.go), [PostgreSQL and process crashes](agent/run/postgres/doc.go) |
| Direct tool execution | `tool.Bind`, `Contract.Prepare(tool.Request, tool.Admission{})`, `Binding.Call` | [Tool contracts](core/tool/doc.go) |
| Numeric vector coordinates | `vector.Coordinates` from `core/vector`; `vectorstore.Narrow` for a store's native 32-bit coordinates | [Coordinate invariants](core/vector/doc.go) |
| Embedded indexing and retrieval | `index.Writer.Write`, `vector.Encoder` from `rag/vector`; `vectorstore.Batch`, `vectorstore.Query` | [Native and hosted backends](vectorstores/README.md) |
| Revision-bound RAG citations | Named ETL input, shared query encoding and prompt-admitted evidence | [Offline citation example](examples/rag/citations/main.go) |
| External input and observation | `Handle.Answer`, `Runtime.Inspect`, `Runtime.Observe` | [Typed programs](agent/interaction/doc.go) |

Start with ordinary calls when you only need model I/O. Managed execution records progress in an append-only log; `MemoryStore` keeps it only for the instance's lifetime, and durable storage and business transactions stay with the Host.

## Ordinary structured call

This offline example prints `42` using a deterministic model. It demonstrates the
calling contract, not live-model quality. The code below is checked against
[its runnable source](examples/chat/main.go). To use a real model, supply a
provider's `chat.Model`, such as [OpenAI](models/openai/doc.go).

```go
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

func main() {
	if err := run(context.Background(), os.Stdout, arithmeticModel{}); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type answer struct {
	Value int `json:"value"`
}

func run(ctx context.Context, output io.Writer, model chat.Model) error {
	client, err := chatclient.New(model)
	if err != nil {
		return err
	}
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("What is six times seven?")))
	if err != nil {
		return err
	}
	result, err := client.Output(ctx, request, chatclient.JSON[answer]())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, result.Value)
	return err
}

type arithmeticModel struct{}

func (arithmeticModel) Call(ctx context.Context, request *chat.Request) (*chat.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	message := chat.NewAssistantMessage(chat.NewTextPart(`{"value":42}`))
	return chat.NewResponse(&message, chat.FinishReasonStop, nil)
}
```

## Run and verify the consumers

From the repository root, run the examples against workspace sources:

```sh
go run ./examples/chat
go run ./examples/agent/direct_vs_managed
go run ./examples/agent/reconciliation
```

[examples/go.mod](examples/go.mod) declares the published dependency versions and the [workspace](go.work) selects the toolchain. Inside `examples`, `GOWORK=off go run ./chat` runs against those published versions instead.

| Command | Proves |
| --- | --- |
| `scripts/check.sh` | The full gate: build, vet (including integration tests), workspace and race tests, tidy manifests, isolated module tests, lint, and reachable vulnerabilities. `MODULE=core` or a check list narrows it. |
| `scripts/check-candidate.sh examples rag` | The isolation check alone: modules resolve the current, unpublished sources of their peers through a temporary module proxy, without `go.work`; the checkout is not modified. |
| `scripts/check-postgres.sh` | With Docker, session admission and compaction, append-log conformance, writer fencing, and crash recovery against real PostgreSQL ([run store](agent/run/postgres/doc.go)). |
| `scripts/release.sh vX.Y.Z` | From a clean `main` whose CI passed, pins and tags every module with one version, layer by layer, and pushes the branch and all tags atomically. Rerunning a pushed version republishes its GitHub release. |

## Evolution

Every release tags all modules with one shared semantic version. Before version 1, a minor release may replace a wrong public design without aliases or shims, so pin the versions you adopt and review minor upgrades.

When replacing a storage or execution contract, drain active trees or keep their receipts for reconciliation first. A tool may have acted even when its result is Unknown; never replay it on the new runtime from chat history alone, and keep old business receipts until those effects are settled.

## License

Scope is licensed under the [Apache License 2.0](LICENSE).
