# Scope design philosophy

This document explains why Scope is shaped the way it is. [`AGENTS.md`](AGENTS.md) holds the general engineering rules and [`PROJECT_RULES.md`](PROJECT_RULES.md) the binding repository rules; neither is restated here. Package contracts live in GoDoc and checked examples.

## The governing idea

Scope has one organizing idea: a thin, indivisible kernel; capabilities that reduce to that kernel; and no capability that rebuilds the kernel's infrastructure.

The kernel owns only contracts that every implementation must obey. Concrete provider behavior, optional capabilities, protocol integrations, and application policy stay above it, so the base abstraction composes without making every consumer carry concepts it does not use.

A repair is complete only when the cause no longer exists. A consumer-side condition, retry, coercion, or log entry that hides an upstream invalid state is a patch, not a fix. A framework publishes its model before its behavior, so an implementation that is hard to explain is a design warning rather than a reason to write a longer comment.

## Scope's framework boundary

Scope is reusable Go infrastructure for models, agents, retrieval-augmented generation (RAG), data processing, tools, evaluation, and protocol integration. It is not an application platform.

| Boundary | Responsibility |
|---|---|
| Repository root | A Go workspace and release coordination point; never a root Go module or public facade |
| `jsonschema`, `httpguard` | Foundations below Core with no AI vocabulary: JSON Schema derivation and validation, and the origin, egress, response-limit, and failure-evidence policy around a borrowed HTTP client |
| `core` | Provider-neutral protocols, minimal service provider interfaces, direct clients, shared values, and reference implementations |
| `agent`, `rag`, `etl`, `eval`, `tools`, `skills`, `safeguard` | Reusable capability modules built on lower contracts |
| `session` | Cross-turn conversation context and storage contracts |
| `models/catalog` | Reference model metadata and pricing over Core usage facts; no provider clients |
| `a2a`, `mcp`, `otel` | Protocol and observability integrations that adapt contracts from the outside |
| Provider modules | Leaf adapters with provider-specific dependencies |
| Flame | Product sessions, desktop workflows, deployment catalogs, dashboards, billing, marketplaces, and other application concerns |

A module expresses an independent dependency set: a consumer downloads and compiles only the modules it requires. A package expresses one responsibility inside that boundary. Releases are one train: `scripts/release.sh` tags every module with the same version, so a version names one workspace snapshot that passed the repository gates together. Splitting modules for symmetry creates overhead without isolation; merging unrelated provider dependencies forces every consumer to inherit them.

`models/<provider>`, `vectorstores/<provider>`, `sessionstores/<provider>`, and `tools/web/<provider>` are separate modules because their SDKs, HTTP stacks, and lifecycles differ. Adapters that address a REST API without a provider SDK construct their client and decode responses through `httpguard/restapi`, so origin binding, body limits, and strict JSON decoding have one implementation. The agent and RAG module layouts are documented in their own GoDoc.

External provider and protocol names appear only where integration facts require them; they do not become naming anchors for Scope concepts.

## Three shapes of variation

New behavior reuses the existing runtime before it proposes another one. Consider these shapes in order:

| Shape | What varies | Preferred form |
|---|---|---|
| Parameterize | One policy or decision | A value or narrow strategy passed to the owner |
| Compose | Existing primitives form a higher capability | A type that owns the composition and compiles back to the lower contracts |
| Decorate | An existing call gains cross-cutting behavior | Middleware or a decorator around the contract boundary |

If none fits, stop before adding a second runtime, scheduler, registry, or state carrier, and decide whether the missing concept belongs in the kernel, in a higher capability, or in Flame. Go methods and interfaces express the composition; Scope has no framework base class, dependency injection container, reflection registry, or privileged hook hierarchy.

Extension uses one homogeneous mechanism per abstraction level, such as one middleware shape or one structural interface, rather than a named hook per variation. Each extra mechanism adds an ordering model, error path, and documentation surface. A real extension arrives as a new implementation of an existing contract, never as another branch in a central dispatch loop.

## Put abstractions at the correct layer

A contract's layer is decided by how widely it applies. A rule every implementation must obey belongs at the lowest shared layer. An optional capability used by one consumer stays with that consumer, which defines the narrow interface it needs. Sinking consumer-specific behavior into Core makes every unrelated implementation carry a concept it cannot use.

Concreteness accumulates upward: Core stays provider-neutral, capability modules add reusable semantics, integrations add protocol boundaries, providers add SDK details, and the Host selects implementations and application policy. The composition root is the only place that knows both sides of several boundaries; it may accept a union of narrow interfaces while each collaborator depends on its own slice.

Substitutability is behavioral. An implementation honors every parameter, error, cancellation, streaming, and lifecycle promise of its interface; compile-time assertions prove method shape and conformance suites prove behavior. A large cohesive parser, engine, or protocol package is not a god package; split it only when each side gains a distinct responsibility and a real coupling is severed.

## Domain models and data

Entities and value objects own their invariants, validation, derived values, and pure state transitions. I/O marks the boundary: network calls, transactions, filesystem operations, and atomic database updates stay in adapters, because pulling an atomic write into a load-modify-store method on an entity loses correctness. A rich model needs no speculative repositories, application services, aggregates, or domain events.

Streaming and aggregate forms coexist only when one is the source of truth: the aggregate consumes the stream and has no parsing, cancellation, error, or lifecycle behavior of its own. A provider that cannot stream does not implement a fake streaming method. Protocols stay serializable and provider-neutral; business code does not depend on SDK request types or transport envelopes.

Anonymous dynamic data stops at an open boundary. JSON, YAML, metadata extensions, and third-party SDKs may require `map[string]any`; internal configuration, domain state, and cross-package arguments use typed values.

## Context parameters

A capability constructor takes a `context.Context` first, uniformly across a family, whether or not it uses one today. Some backends must be reached at construction — a vector store reads the metric its scores depend on, a Cosmos container its partition-key path, a Google or Bedrock client its credentials — and a constructor without a context cannot check the configuration it was handed. Splitting the signature by which provider happens to need it makes callers memorize the exceptions, so the parameter is required everywhere and named `_` where construction performs no I/O. Pure value parsers take none.

Beyond construction, a context marks work that may block on I/O, may search without a bound its input sets, or carries request-scoped values such as trace context to an outgoing boundary. An interface takes one when any member of its family may. A function whose cost its arguments bound — a predicate, reducer, validator, policy, or projection — takes none, as with `strings.Map` or `slices.SortFunc`. Replayed agent Steps hold to this strictly so cancellation timing, deadlines, and I/O stay out of logic that must reproduce its committed result.

## Errors

A boundary decides whether a condition is a Go error, a protocol result, or a typed domain outcome, and adapters preserve that decision; protocol failures, tool results, business outcomes, and transport failures are not interchangeable. Stable classifications are sentinels or typed errors owned by the domain. A boundary may deliberately classify cancellation, aggregate failures, or suppress a documented best-effort cleanup error; silence without such a contract is data loss.

## Observability stays outside the domain

Observability uses traces, metrics, and logs through the official OpenTelemetry API; Scope defines no tracer, meter, or logger abstraction of its own. Core and capability modules do not import OpenTelemetry. The `otel` module decorates Core contracts from the outside, and A2A and MCP may instrument only the protocol boundary they own.

The Host binds exporters, the `slog` bridge, and W3C propagation once at its composition root. Domain code does not log in place of an owned runtime signal. Telemetry records stable identities, counts, durations, outcomes, and low-cardinality classifications; prompts, documents, media, credentials, and raw provider messages never become attributes. Prefer semantic conventions; custom keys carry no Scope brand. A detached goroutine keeps trace values with `context.WithoutCancel`.

## Performance follows evidence

A library cannot see its caller's workload, so preserve a benchmark whenever regression risk matters: the next measurement will be taken by someone who did not make the original trade-off. Parallelism, caching, custom allocators, and lock-free structures need a measured bottleneck and must remain better after their memory, invalidation, synchronization, and failure modes are counted.

## When principles conflict

- DRY versus low coupling: keep repetition when extraction would couple code that evolves independently or introduce a forbidden dependency.
- Interface segregation versus simplicity: use a concrete type inside one cohesive implementation; split interfaces at real consumer or substitution boundaries.
- Open extension versus YAGNI: retain an extension point after the variation has occurred; do not add one for a hypothetical implementation.
- Discoverability versus one entry: improve names, package documentation, and examples instead of adding a facade or alias.
- Uniformity versus meaning: allow different shapes when they represent different identity, optionality, lifecycle, or ownership.

## Directions already rejected

These designs must not return without new evidence that changes their premise:

- A framework-wide retry layer or transient-error taxonomy; provider SDKs already own retry policy.
- A second structured-output conversion chain; the parser family is the single owner.
- A root facade that re-exports capabilities from their semantic packages.
- A fat interface, or a whole engine, client, or store passed across a boundary that uses a few methods.
- Duplicate public types or enums, compatibility aliases, speculative hooks or service provider interfaces, placeholder interfaces, or empty service layers.
- OAuth and token refresh inside a model provider; the Host supplies and replaces credentials.
- A second observability abstraction, or OpenTelemetry imports in Core and capability modules.
- An application module or Flame product concern inside Scope.
- A custom parser, codec, or infrastructure primitive retained beside a mature dependency that replaced it.
