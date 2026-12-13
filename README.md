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
| Numeric vector coordinates | `vector.Coordinates`, `vector.Float32` from `core/vector` | [Coordinate invariants](core/vector/doc.go) |
| Embedded indexing and retrieval | `index.Writer.Write`, `vector.Encoder` from `rag/vector`; `vectorstore.Batch`, `vectorstore.Query` | [Native and hosted backends](vectorstores/README.md) |
| Revision-bound RAG citations | Named ETL input, shared query encoding and prompt-admitted evidence | [Offline citation example](examples/rag/citations/main.go) |
| External input and observation | `Handle.Inspect`, `Handle.Answer`, `Handle.Observe` | [Typed programs](agent/interaction/doc.go) |

Start with ordinary calls when you only need model I/O. The first consumer and
its tests use Core's chat API, which depends on the JSON Schema foundation.
Managed execution records progress in an
append-only log; `MemoryStore` retains facts only for that instance's lifetime.
Persistent storage and business transactions stay with the Host. A Process
publishes its terminal result only after its descendants exit and its in-flight
work drains. An uncertain external outcome stays Unknown in the log; once the
Process has exited, the Host reconciles it outside the run.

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
	return &chat.Response{Output: &chat.Output{
		Message: new(chat.NewAssistantMessage(chat.NewTextPart(`{"value":42}`))), FinishReason: chat.FinishReasonStop,
	}}, nil
}
```

## Run and verify the consumers

From the repository root, run the same examples against workspace sources:

```sh
go run ./examples/chat
go run ./examples/agent/direct_vs_managed
go run ./examples/agent/reconciliation
```

The dependency versions have one declaration in [examples/go.mod](examples/go.mod).
The [workspace](go.work) selects the toolchain. To inspect the published version
combination and run without workspace sources, change into `examples`:

```sh
GOWORK=off go list -m github.com/Tangerg/scope/core github.com/Tangerg/scope/agent
GOWORK=off go run ./chat
GOWORK=off go run ./agent/direct_vs_managed
GOWORK=off go run ./agent/reconciliation
```

The examples module has no local replacements. From the repository root,
`MODULE=examples scripts/check.sh isolate` checks module hygiene and every
consumer's behavior against those published dependencies. The full default
`scripts/check.sh` also checks workspace behavior, unpublished candidate consumers,
race detection, integration compilation, benchmarks, lint, statement-coverage budgets,
and reachable vulnerabilities.

The offline recovery example uses memory storage and a simulated remote ledger.
For real PostgreSQL transactions and independent-process failure, run
`scripts/check-postgres.sh` with Docker available. It provisions an isolated
container and verifies session admission, compaction, append-log conformance,
writer fencing, and crash recovery with workspace and candidate dependencies.

### Verify an unpublished change

To verify that ordinary consumers can resolve current sources before any tags
exist, run:

```sh
./scripts/check-candidate.sh examples mcp agent/run/postgres rag
```

The script snapshots current tracked files and non-ignored new files through a
temporary index, builds a temporary Go module proxy, substitutes one candidate
version in a disposable copy, and tests with `GOWORK=off`. Unstaged changes are
included; the checkout, real index, and published dependency declarations are
unchanged. The default `scripts/check.sh` runs this candidate check once for its
selected modules and retains `isolate` against their declared published versions.
Candidate success does not establish that published dependency pins contain the
change. Publishing the modules and advancing those pins remain a separate release
step.

### Release all modules

Run `scripts/release.sh vMAJOR.MINOR.PATCH` from a clean `main`. The release
uses a successful main push of the same commit in GitHub CI or a complete
`scripts/check.sh` run on that clean checkout. Scoped, filtered and fast
development checks cannot certify a release. Missing evidence or any change
beyond internal pins and their checksums triggers the full checks.

Each dependency layer finishes before the next one starts. Before the atomic
push, the fast path resolves imports and tests against the actual pins with
`GOWORK=off` and runs the examples. CI uses that path only for a tagged push
from a verified main commit. The GitHub release waits for every public
module archive and manifest to match its tag. Rerun the same command after
an interrupted publication to verify existing tags and finish the release.

## Evolution

Every release tags all modules with one shared semantic version, so a version names one workspace snapshot that passed the repository gates together. Before version 1, a minor release may replace a wrong public design without retaining aliases or compatibility shims. Consumers should pin the module versions they adopt and review minor upgrades.

When replacing a storage or execution contract, stop admission on the old Host
and drain active trees or retain their receipts for reconciliation. A tool may
have acted even when its result is unknown; never replay it on the new runtime
from chat history alone. Provision the current store schema separately and
restore only exact program bindings. Reuse vectors only when their space and
source revisions are established; otherwise rebuild from the authoritative
documents before switching the read binding. Keep old business receipts until
unknown external effects are settled. Rolling back a binary neither reverses
those effects nor makes an incompatible log readable.

## License

Scope is licensed under the [Apache License 2.0](LICENSE).
