# Testing Scope

Scope ships Go libraries, provider adapters, and independently consumable modules. Start with the failure a caller or downstream build would see. A test earns its place by distinguishing a working implementation from one that breaks a documented contract, a reported failure, a protocol requirement, or the release process.

## Choose the proof

- Exercise the owner through the interface its consumers use. For a library, call the exported Go API. For an adapter, run the real adapter and SDK against a controlled provider response. For a generator, supply source files and inspect the published files. For persistence or packaging, exercise the filesystem, backend, or module download that owns the guarantee.
- Control external inputs, time, and failure points. Keep the component responsible for the outcome real. Assert the resulting value, wire field, error identity, committed state, or observed side effect. Derive expected values from the contract or the incident independently of the implementation.
- Keep the clearest proof of each guarantee. A second test is justified when it catches a different failure, such as an incorrect wire value despite a correct in-memory result. Shared conformance suites exercise the same public contract across implementations.
- Synchronize on an observable event or state. Use channels, controlled clocks, or `testing/synctest` for concurrency. Give real readiness checks a deadline and report what the owner last observed. Default behavioral tests run locally without provider credentials.
- Keep executable gates for failures that affect consumers, including forbidden module dependencies, leaked internal types, and modules that fail to build or run independently. Use the existing compiler, formatter, lint, and release checks for the guarantees they already own.

## Review an existing test

Name a concrete defect that would make the test fail. Identify the public path and the assertion that detects it. Remove checks whose only failure is a renamed local, a moved method, a particular sequence of private helpers, a list of retired names, or an assignment the compiler already checks at real call sites. When another test covers the same defect, keep the one closest to the observable consequence. A test comment states the guarantee, not the history of the bug that motivated it.

For example, a provider that sends an invalid request can incur a charge. Exercise its public call, count transport attempts, and check the failure classification. A generator that changes an existing catalog after rejecting its input can publish bad data. Run generation against a directory containing a known catalog and compare the file contents after the error. These checks survive changes to control flow and helper names.

When replacing a regression guard, temporarily break the protected behavior and verify that the retained test fails for the expected reason. Restore the implementation and run the affected checks. The workspace check runner owns the module and release gates. [Check runner](scripts/check.sh)
