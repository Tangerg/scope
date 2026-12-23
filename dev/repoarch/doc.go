// Package repoarch owns repository-wide module, package-layer, and provider
// boundary invariants. It is development tooling; product modules never depend
// on it. A gate derives its inventory from the repository, so a new package
// cannot silently escape it.
package repoarch
