// Package trajectory evaluates the log of an agent run.
//
// Pass the log from [run.Runtime.History] to [New]. The tree may still run, but
// most results need a root that has ended.
//
// A log can contain prompts, answers, and the data of tools, so an exported one
// needs the same protection as the store of the runs.
package trajectory
