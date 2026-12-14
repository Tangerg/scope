# Refactoring Scope

[`AGENTS.md`](AGENTS.md) and [`PROJECT_RULES.md`](PROJECT_RULES.md) state the rules, [`DESIGN_PHILOSOPHY.md`](DESIGN_PHILOSOPHY.md) explains the architecture they protect, and [`TESTING.md`](TESTING.md) says how to prove a change. This guide adds the audit loop and the editing decisions those documents leave open.

## Audit loop

1. **Trace the real path.** Follow the public contract through construction, composition, the domain decision, the adapter or external effect, durable publication, and the result the caller sees. Search callers, dynamic registration, serialized names, generated files, tests, and documentation in the blast radius.
2. **Weigh each candidate.** Name the demonstrated failure or maintenance cost, the owner that may change the fact, the contract that still requires the current complexity, and what disappears after the change. File size, duplication counts, and missing local callers are signals to investigate, not acceptance criteria. An unproven candidate gets more evidence, not an abstraction or a deletion that makes the hypothesis true.
3. **Repair the source first.** Migrate every workspace consumer and delete the superseded API, state, helper, schema, test, and documentation in the same batch. A change that leaves the old shape reachable has not been applied.
4. **Check and ship.** Run the affected checks below, review the full diff, commit one independently revertible purpose, and push.
5. **Stop when the evidence is exhausted.** Another batch needs a demonstrated defect and a bounded completion condition. Do not manufacture corner cases to sustain an iteration count.

Small passes follow a few feature rounds and inspect recently changed files. Large passes follow ten to twenty rounds or a clear architectural signal and inspect module boundaries. The ownership boundary sets the batch size: do not expand a small pass into a rewrite or reduce a boundary correction to scattered patches.

Commits, tests, and current documentation are the progress record. Do not keep refinement ledgers, completed plans, audit inventories, or review diaries in the repository; turn a finding into code, a gate, or a current ruling.

## Complexity to keep

Do not simplify away:

- Pure Agent transitions and the separation between planned Effects, dispatch, settlement, and recovery of uncertain external outcomes.
- Atomic write sets, compare-and-swap, reservations, and admission rules where several facts change together.
- Speculative state that becomes authoritative only after durable acknowledgment.
- Stable identities, signal deduplication, child ownership, and the distinct lifetimes of execution, caller waits, and retained results.
- Streaming cancellation, partial results, backpressure, and the single owner of iterator or worker completion.
- Complete request and output budgets, including formatting added to the final value.
- Strict protocol and persistence validation, credential isolation, and confined filesystem access.
- Independent module builds, public extension contracts, and one-way dependencies.

A single implementation still justifies a boundary when it owns one of these guarantees.

## Names

- A plain verb names an operation; a past participle such as `Merged` names persisted state or a returned fact.
- A field name matches its serialization tag. When they disagree, rename the field rather than keep two vocabularies.
- No package stutter (`session.Store`, not `session.SessionStore`) and no suffix that distinguishes no concept.
- Name a file for its contents, never `impl.go`, `util.go`, or `helper.go`; avoid empty roles such as `Impl`, `Service`, or `Manager` when a domain name exists.
- An importable single-capability package is singular or uncountable (`tool`, `history`); a plural names a namespace of sibling implementations.

## Method or free function

Make an unexported function a method when its behavior or policy belongs to one type, even if it reads no fields. Keep a free function when no honest receiver exists: a constructor or parser creates the value, pure assembly spans several types, the operation belongs to a slice, sealed interface, or foreign type, or a symmetric codec pair reads better together. Never attach behavior to whichever type happens to call it.

## Extract, inline, or delete

| Signal | Action |
|---|---|
| No callers | Delete the function and its tests |
| One caller, trivial body, and a parameter that is always the same constant | Inline it and remove the parameter |
| A generic helper whose type parameter is exactly its receiver's type parameter | Make it a method on that generic type |
| An implementation detail serving one type at package scope | Move it to that owner |
| The same truth appears three or more times and must evolve together | Extract one named owner |

| Leave alone | Why |
|---|---|
| A cohesive helper with two or more callers | Inlining recreates duplication |
| A generic helper instantiated with unrelated types | No receiver owns all uses |
| A constructor, parser, or decoder | It has no honest receiver |
| A named predicate, codec pair, or algorithm | The name is part of readability |
| Similar code that changes for different reasons | Extraction creates false DRY |

A version, timeout, default, or protocol token needs a named owner even when it appears once.

## Values, nil, and errors

- Use a value for a small, required, read-only object and a pointer for identity, mutation, size, or meaningful optionality. Do not change a value return to a pointer for uniformity, and do not store a derived value without a measured need and an invalidation model.
- A nil receiver is valid only when nil has a documented meaning. Mutators and internal helpers expose a construction bug rather than silently no-op.
- A constructor returns nil with its error, never a half-built value.
- Error text is lowercase without a trailing period, names the operation and identity, and wraps its cause with `%w`. Classify with sentinels or typed errors; never match message text or hand-write `"... is nil"`.

## Control flow and layout

- Reject invalid and terminal cases early. Nesting that an iterator or recursive grammar requires is not complexity to flatten.
- A table replaces a conditional only when the cases are data sharing one behavior; use polymorphism when each case owns behavior and a switch for a readable closed vocabulary.
- Nested generics, reflection in domain code, `any` beyond an open boundary, and long type switches must each remove more complexity than they add.
- Split a file when it mixes responsibilities or lifecycles, not at a line count. Prefer responsibility-named files before another package, and another package before another module.

## Modern Go and dependencies

Keep every `go.mod` directive at the `go.work` version. Prefer current forms when they remove manual loops, hidden ownership, races, or edge cases: `min` and `max`, `slices`, `maps`, `iter.Seq2`, range over integers, `omitzero`, typed atomics, `sync.WaitGroup.Go`, `errors.AsType`, and `testing/synctest`. Use an iterator rather than a channel when the caller owns pull-based consumption. Do not change working syntax for its own sake.

When a dependency replaces hand-written infrastructure, delete the local parser, codec, wrapper, and their tests in the same batch. A third-party type crosses Scope's API only when it is the de facto type of the external protocol.

## Concurrency

Every goroutine has one owner, a visible stop condition, and one joiner; every channel has one closer; every transaction has one commit-or-rollback owner. Never replace a caller context with `context.Background()`; a detached operation uses `context.WithoutCancel` and documents who ends it. Prefer a type or state machine that makes a wrong order unrepresentable over a comment asking callers to remember it. Run race tests after changing shared state, cancellation, streams, callbacks, caches, or goroutine lifetime.

## Checks

Run each affected module's checks before committing, and the architecture gate when module structure or repository rules change:

```sh
MODULE=agent scripts/check.sh build vet test race tidy isolate lint
MODULE=dev/repoarch scripts/check.sh build vet test race tidy isolate lint
```

Run `scripts/check.sh` with no arguments for every check on every module. Workspace tests exercise local sources; `isolate` tests each module without `go.work`, resolving its peers as ordinary downloads of the current, unpublished sources, which is the graph a release publishes.
