// Package swebench writes predictions for the official SWE-bench harness and
// reads its reports. It does not run candidates, parse test logs, or grade
// patches.
//
// [NewSelection] fixes the dataset and the tasks. [NewSubmission] adds the
// patches and an attempt ID and derives the RunID. Write the predictions with
// [Submission.WritePredictions], run the harness with [Submission.Arguments],
// and read the complete run with [Submission.Collect]. Grading the same patches
// again requires a new attempt ID.
//
// The digest of a task must cover everything that its grade depends on: the
// problem, the base commit, the test patch, the expected tests, the parser, the
// evaluation script, the digest and platform of the image, and the execution
// policy. The candidate must not see reference patches, hidden tests, or
// grading files. This package cannot check what the harness ran, so the caller
// must ensure that it uses the pinned images and dependencies.
package swebench

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// HarnessRevision is the commit of github.com/SWE-bench/SWE-bench whose formats
// this package reads and writes. They are defined in
// swebench/harness/{grading,reporting,run_evaluation}.py.
const HarnessRevision = "02e7a74ffd0b707aab73d203fe87bdc7c76afc8e"

var (
	ErrInvalidSelection  = errors.New("eval/swebench: invalid selection")
	ErrInvalidSubmission = errors.New("eval/swebench: invalid submission")
	ErrInvalidArtifacts  = errors.New("eval/swebench: invalid artifacts")
	ErrArtifactMismatch  = errors.New("eval/swebench: artifact identity mismatch")
	ErrNoGrade           = errors.New("eval/swebench: no official grade")
)

// Task is an official instance. Digest is the SHA-256 of its task and grading
// environment, written as sha256:<lowercase hex>.
type Task struct {
	InstanceID string `json:"instance_id"`
	Digest     string `json:"digest"`
}

// SelectionConfig configures a [Selection]. Revision is the commit or content
// hash of the dataset in 40 or 64 hexadecimal digits, never the name of a
// branch.
type SelectionConfig struct {
	Dataset  string
	Revision string
	Split    string
	Tasks    []Task
}

// Selection is an immutable set of tasks, ordered by instance ID.
type Selection struct {
	dataset  string
	revision string
	split    string
	tasks    []Task
	digest   string
}

func NewSelection(config SelectionConfig) (Selection, error) {
	if !nonempty(config.Dataset) || !nonempty(config.Split) {
		return Selection{}, fmt.Errorf("%w: dataset and split are required without surrounding whitespace", ErrInvalidSelection)
	}
	if !hexadecimal(config.Revision, hex.EncodedLen(sha1.Size)) && !hexadecimal(config.Revision, hex.EncodedLen(sha256.Size)) {
		return Selection{}, fmt.Errorf("%w: revision must be an immutable hexadecimal commit or content revision", ErrInvalidSelection)
	}
	if len(config.Tasks) == 0 {
		return Selection{}, fmt.Errorf("%w: at least one task is required", ErrInvalidSelection)
	}
	tasks := slices.Clone(config.Tasks)
	slices.SortFunc(tasks, func(left, right Task) int { return strings.Compare(left.InstanceID, right.InstanceID) })
	for index, task := range tasks {
		if !pathComponent(task.InstanceID) || !contentDigest(task.Digest) {
			return Selection{}, fmt.Errorf("%w: task %q requires a safe instance ID and SHA-256 digest", ErrInvalidSelection, task.InstanceID)
		}
		if index > 0 && tasks[index-1].InstanceID == task.InstanceID {
			return Selection{}, fmt.Errorf("%w: duplicate instance %q", ErrInvalidSelection, task.InstanceID)
		}
	}
	identity, err := jsonv2.Marshal(struct {
		Dataset  string `json:"dataset"`
		Revision string `json:"revision"`
		Split    string `json:"split"`
		Tasks    []Task `json:"tasks"`
	}{config.Dataset, config.Revision, config.Split, tasks})
	if err != nil {
		return Selection{}, fmt.Errorf("%w: encode identity: %w", ErrInvalidSelection, err)
	}
	return Selection{dataset: config.Dataset, revision: config.Revision, split: config.Split, tasks: tasks, digest: digest(identity)}, nil
}

func (s Selection) Dataset() string  { return s.dataset }
func (s Selection) Revision() string { return s.revision }
func (s Selection) Split() string    { return s.split }
func (s Selection) Tasks() []Task    { return slices.Clone(s.tasks) }
func (s Selection) Digest() string   { return s.digest }
func (s Selection) Len() int         { return len(s.tasks) }

func (s Selection) task(instanceID string) (Task, bool) {
	index, found := slices.BinarySearchFunc(s.tasks, instanceID, func(task Task, id string) int {
		return strings.Compare(task.InstanceID, id)
	})
	if !found {
		return Task{}, false
	}
	return s.tasks[index], true
}

func nonempty(value string) bool { return value != "" && value == strings.TrimSpace(value) }

func pathComponent(value string) bool {
	return value != "" && value != "." && value != ".." &&
		!strings.ContainsFunc(value, func(character rune) bool { return !portablePathRune(character) })
}

func portablePathRune(character rune) bool {
	return 'a' <= character && character <= 'z' || 'A' <= character && character <= 'Z' ||
		'0' <= character && character <= '9' || character == '_' || character == '-' || character == '.'
}

func hexadecimal(value string, size int) bool {
	if len(value) != size || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

const digestPrefix = "sha256:"

func contentDigest(value string) bool {
	encoded, prefixed := strings.CutPrefix(value, digestPrefix)
	return prefixed && hexadecimal(encoded, hex.EncodedLen(sha256.Size))
}

func digest(value []byte) string {
	sum := sha256.Sum256(value)
	return digestPrefix + hex.EncodeToString(sum[:])
}
