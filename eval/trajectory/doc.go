// Package trajectory evaluates an owned copy of a committed agent log.
//
// The append log is the only portable runtime evidence. Calls, terminal output,
// usage, elapsed time, and behavior comparisons are derived projections. A host
// declares with Coverage which Programs speak the interaction protocol before
// their payloads are interpreted; the Effects of every other Program remain
// opaque. Token accounting is never inferred from a successful model response
// without explicit provider usage.
// New requires history from the tree's Start: recovery checkpoints omit earlier
// calls and reaped children, so they cannot support trajectory evaluation.
//
// Read a committed history snapshot with run.Runtime.History and pass it to
// New. An active tree can be exported repeatedly. Await the root first when
// evaluation requires terminal evidence.
//
// ModelCalls, ToolCalls, UsageReport and ToolSequence use structural process
// order, then effect coordinates within each process. A delegate's position
// follows its model decision, independent of provider-assigned identifiers.
// The owned log retains its original commit order.
//
// BehaviorDigest requires a host output projection. It excludes timestamps,
// provider identifiers, writer epochs, sibling publication order, and token use.
// Raw logs may contain prompts, answers, and tool data; protect exported evidence
// under the same policy as the persisted agent log.
package trajectory
