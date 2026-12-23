// Package fs provides tools that read, write, edit, patch, and search text
// files. Each tool has a backend interface of its own, and [LocalExecutor]
// implements all of them on a local directory. The tools refuse to read or
// change a binary file and to write a NUL byte.
//
// Every backend method must be safe for concurrent use. One that changes files
// returns an [ErrMutationRejected] only if it changed nothing. Unless it is a
// [github.com/Tangerg/scope/core/tool.Failure], any other error leaves the
// outcome unknown, and the response returned with it still reports the changes
// that did happen.
package fs
