// Package trajectory evaluates an owned copy of a committed agent log.
//
// The append log is the only portable runtime evidence: calls, terminal output,
// usage, elapsed time, and behavior comparisons are derived projections of it.
// Token accounting is never inferred from a successful model response without
// explicit provider usage.
//
// Read a committed history snapshot with run.Runtime.History and pass it to
// [New]. An active tree can be exported repeatedly; await the root first when
// evaluation requires terminal evidence.
//
// Raw logs may contain prompts, answers, and tool data; protect exported
// evidence under the same policy as the persisted agent log.
package trajectory
