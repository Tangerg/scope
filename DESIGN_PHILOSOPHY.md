# Scope design philosophy

This document explains why Scope is shaped the way it is. [`PROJECT_RULES.md`](PROJECT_RULES.md) holds the binding rules, and GoDoc holds the package contracts.

## The governing idea

Scope has one organizing idea: a thin, indivisible kernel; capabilities that reduce to that kernel; and no capability that rebuilds the kernel's infrastructure.

The kernel owns only contracts that every implementation must obey. Concrete provider behavior, optional capabilities, protocol integrations, and application policy stay above it, so the base abstraction composes without making every consumer carry concepts it does not use.

## Modules and packages

A module expresses an independent dependency set: a consumer downloads and compiles only the modules it requires. A package expresses one responsibility inside that boundary. Splitting modules for symmetry creates overhead without isolation; merging unrelated provider dependencies forces every consumer to inherit them. Each provider is its own module because its SDK, HTTP stack, and lifecycle differ from its siblings'.

Releases are one train, so a version names one workspace snapshot that passed the repository gates together.

External provider and protocol names appear only where integration facts require them; they do not become naming anchors for Scope concepts.

## Three shapes of variation

New behavior reuses the existing runtime before it proposes another one. Consider these shapes in order:

| Shape | What varies | Preferred form |
|---|---|---|
| Parameterize | One policy or decision | A value or narrow strategy passed to the owner |
| Compose | Existing primitives form a higher capability | A type that owns the composition and compiles back to the lower contracts |
| Decorate | An existing call gains cross-cutting behavior | Middleware or a decorator around the contract boundary |

If none fits, stop before adding a second runtime, scheduler, registry, or state carrier, and decide whether the missing concept belongs in the kernel, in a higher capability, or in Flame.

Extension uses one homogeneous mechanism per abstraction level, such as one middleware shape or one structural interface, rather than a named hook per variation. Each extra mechanism adds an ordering model, error path, and documentation surface. A real extension arrives as a new implementation of an existing contract, never as another branch in a central dispatch loop.

## Put abstractions at the correct layer

A contract's layer is decided by how widely it applies. A rule every implementation must obey belongs at the lowest shared layer. An optional capability used by one consumer stays with that consumer, because sinking it into Core makes every unrelated implementation carry a concept it cannot use.

Concreteness accumulates upward: Core stays provider-neutral, capability modules add reusable semantics, integrations add protocol boundaries, providers add SDK details, and the Host selects implementations and application policy. The composition root is the only place that knows both sides of several boundaries.

A provider owns its models and the values that they accept, and it changes both without a release of Scope. An adapter therefore refuses only an option for which its wire format has no field, or which the provider documents as ignored by every model. A local copy of a model list, a vocabulary, a range, or a count goes stale, and then it refuses what the provider accepts.

Substitutability is behavioral: compile-time assertions prove method shape, and conformance suites prove behavior. A large cohesive parser, engine, or protocol package is not a god package; split it only when each side gains a distinct responsibility and a real coupling is severed.

Domain values own their pure state transitions, and I/O stays in adapters. Pulling an atomic write into a load-modify-store method on an entity loses correctness.

## Context parameters

A capability constructor takes a `context.Context` first, uniformly across a family, whether or not it uses one today. Some backends must be reached at construction: a vector store reads the metric its scores depend on, and a Google or Bedrock client its credentials. Splitting the signature by which provider happens to need it makes callers memorize the exceptions, so the parameter is required everywhere and named `_` where construction performs no I/O. Pure value parsers take none.

Beyond construction, a context marks work that may block on I/O, may search without a bound its input sets, or carries request-scoped values such as trace context to an outgoing boundary. An interface takes one when any member of its family may. A function whose cost its arguments bound, such as a predicate, reducer, validator, policy, or projection, takes none, as with `strings.Map` or `slices.SortFunc`.

## Errors

A boundary decides whether a condition is a Go error, a protocol result, or a typed domain outcome, and adapters preserve that decision; protocol failures, tool results, business outcomes, and transport failures are not interchangeable. Stable classifications are sentinels or typed errors owned by the domain, never message text. Silence without a documented contract is data loss.

## Observability stays outside the domain

Observability uses the official OpenTelemetry API from the outside: the `otel` module decorates contracts, protocol integrations may instrument only the boundary they own, and the Host binds exporters once at its composition root. Scope therefore defines no tracer, meter, or logger abstraction, and domain code does not log in place of a runtime signal its owner should expose. Telemetry records stable identities, counts, durations, and low-cardinality classifications, never content or credentials.

## Directions already rejected

These designs must not return without new evidence that changes their premise:

- A framework-wide retry layer or transient-error taxonomy; provider SDKs already own retry policy.
- A second structured-output conversion chain; the parser family is the single owner.
- A root facade that re-exports capabilities from their semantic packages.
- A framework base class, dependency injection container, reflection registry, or privileged hook hierarchy; Go interfaces express the composition.
- Speculative hooks or service provider interfaces, placeholder interfaces, or empty service layers.
- OAuth and token refresh inside a model provider; the Host supplies and replaces credentials.
- A second observability abstraction, or OpenTelemetry imports in Core and capability modules.
- A custom parser, codec, or infrastructure primitive retained beside a mature dependency that replaced it.
