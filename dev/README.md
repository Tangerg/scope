# Development tooling

Each directory below is an independently versioned module that checks the repository itself; no product module depends on them and nothing here ships.

- `repoarch` owns repository-wide module, package-layer, naming, and provider-boundary rules as executable tests.
- `providerconformance` owns the cross-provider consistency that no single provider module can check for itself.

A gate states an exact expectation and derives its inventory from the repository, so a new package cannot silently escape it.
