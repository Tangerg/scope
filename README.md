# Scope

Scope is a modular Go foundation for building AI systems: portable contracts and composable infrastructure for models, agents, data pipelines, retrieval, evaluation, tools, interoperability, and observability.

It is a framework and library, not an application platform. Applications select the modules they need and compose them through explicit Go contracts; every provider and storage integration is an optional leaf module. Product sessions, user identity, billing, dashboards, and application persistence belong to the host application.

## Start here

The code is the reference: package documentation states each contract, and the examples linked here run offline.

| Need | Start with |
| --- | --- |
| Ordinary structured model calls | [examples/chat](examples/chat/main.go), using only Core and a deterministic model |
| Managed execution | [examples/agent/direct_vs_managed](examples/agent/direct_vs_managed/main.go), then the [interaction](agent/interaction/doc.go) package |
| Recovery and remote reconciliation | [examples/agent/reconciliation](examples/agent/reconciliation/doc.go), then the [run](agent/run/doc.go) kernel and its [PostgreSQL store](agent/run/postgres/doc.go) |
| Extending an agent | the [agent](agent/doc.go) module overview |
| Tools | the [tool](core/tool/doc.go) contract and the ready-made [tools](tools/doc.go) |
| Indexing, retrieval, and citations | [examples/rag/citations](examples/rag/citations/main.go), then [rag](rag/doc.go) and the [vector-store](core/vectorstore/doc.go) contract |
| A real model | a provider module, such as [OpenAI](models/openai/doc.go) |

Start with ordinary calls when you only need model I/O.

From the repository root:

```sh
go run ./examples/chat
go list -f '{{.ImportPath}}: {{.Doc}}' ./agent/... # what each package of a module is for
```

[scripts](scripts) owns the repository's checks and releases; each script's header states what it does and how to run it.

## Upgrading

Every release tags all modules with one shared semantic version. Before version 1, a minor release may replace a wrong public design without aliases or shims, so pin the versions you adopt and review minor upgrades.

When replacing a storage or execution contract, drain active trees or keep their receipts for reconciliation first. A tool may have acted even when its result is Unknown; never replay it on the new runtime from chat history alone, and keep old business receipts until those effects are settled.

## License

Scope is licensed under the [Apache License 2.0](LICENSE).
