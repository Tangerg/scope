package trajectory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"time"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/eval"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Config is the log of a tree with the meaning of its effects. Without a
// Coverage, everything that depends on calls fails with
// [ErrIncompleteRecording].
type Config struct {
	Log      run.Log   `json:"log"`
	Coverage *Coverage `json:"coverage,omitzero"`
}

// Trajectory is the immutable record of one tree of processes.
type Trajectory struct {
	log       run.Log
	coverage  *Coverage
	root      run.ProcessInspection
	calls     callProjection
	treeUsage run.Usage
}

// New copies the log, which must hold the tree from its start.
func New(config Config) (Trajectory, error) {
	log, err := detachLog(config.Log)
	if err != nil {
		return Trajectory{}, err
	}
	return Config{Log: log, Coverage: config.Coverage.clone()}.admit()
}

func detachLog(log run.Log) (run.Log, error) {
	entries := make([]run.Entry, len(log.Entries))
	for i, entry := range log.Entries {
		cloned, err := entry.Clone()
		if err != nil {
			return run.Log{}, fmt.Errorf("%w: log: %w", ErrInvalidTrajectory, err)
		}
		entries[i] = cloned
	}
	return run.Log{Root: log.Root, Entries: entries}, nil
}

func (c Config) admit() (Trajectory, error) {
	var usage run.Usage
	root, err := c.Log.Walk(func(entry run.Entry, _ run.Inbox) error {
		var err error
		usage, err = usage.AddRecord(entry.Record)
		return err
	})
	if err != nil {
		return Trajectory{}, fmt.Errorf("%w: log: %w", ErrInvalidTrajectory, err)
	}
	if !c.Log.Complete() {
		return Trajectory{}, fmt.Errorf("%w: %w: log does not begin at the tree start", ErrInvalidTrajectory, ErrIncompleteRecording)
	}
	calls, err := projectCalls(c.Log, c.Coverage)
	if err != nil {
		return Trajectory{}, err
	}
	return Trajectory{log: c.Log, coverage: c.Coverage, root: root, calls: calls, treeUsage: usage}, nil
}

func (t Trajectory) Validate() error {
	if !t.log.Root.Valid() {
		return ErrInvalidTrajectory
	}
	return nil
}

func (t *Trajectory) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := t.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, &Config{Log: t.log, Coverage: t.coverage})
}

func (t *Trajectory) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	config, err := jsoncodec.Decode[Config](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidTrajectory, err)
	}
	value, err := config.admit()
	if err != nil {
		return err
	}
	*t = value
	return nil
}

func (t Trajectory) Log() (run.Log, error) {
	if err := t.Validate(); err != nil {
		return run.Log{}, err
	}
	return detachLog(t.log)
}

func (t Trajectory) RootProcessID() run.ProcessID { return t.log.Root }
func (t Trajectory) Coverage() *Coverage          { return t.coverage.clone() }

func (t Trajectory) Termination() run.Termination { return t.root.Termination }

func (t Trajectory) Elapsed() (time.Duration, bool) {
	if t.root.StartedAt.IsZero() || t.root.FinishedAt.IsZero() || t.root.FinishedAt.Before(t.root.StartedAt) {
		return 0, false
	}
	return t.root.FinishedAt.Sub(t.root.StartedAt), true
}

func (t Trajectory) RootUsage() run.Usage { return t.root.Usage }

// ModelCalls returns copies of the model calls in the order of
// [Trajectory.ToolCalls].
func (t Trajectory) ModelCalls() []interaction.ModelCall {
	calls := make([]interaction.ModelCall, len(t.calls.models))
	for index, call := range t.calls.models {
		calls[index] = call.Clone()
	}
	return calls
}

// ToolCalls returns copies of the tool calls, sorted by the path of their
// process in the tree and in the order of the log within a process.
func (t Trajectory) ToolCalls() []interaction.ToolCall {
	calls := make([]interaction.ToolCall, len(t.calls.tools))
	for index, call := range t.calls.tools {
		calls[index] = call.Clone()
	}
	return calls
}

// HistoryComplete reports whether the root has ended. The log then holds every
// step of the tree.
func (t Trajectory) HistoryComplete() bool {
	return t.Termination().Valid()
}

func (t Trajectory) TreeUsage() (run.Usage, error) {
	if err := t.Validate(); err != nil {
		return run.Usage{}, err
	}
	if !t.HistoryComplete() {
		return run.Usage{}, fmt.Errorf("%w: root is not terminal", ErrIncompleteRecording)
	}
	return t.treeUsage, nil
}

func (t Trajectory) CheckCoverage() error {
	if err := t.Validate(); err != nil {
		return err
	}
	if !t.HistoryComplete() {
		return fmt.Errorf("%w: root is not terminal", ErrIncompleteRecording)
	}
	if t.coverage == nil {
		return fmt.Errorf("%w: semantic coverage is undeclared", ErrIncompleteRecording)
	}
	if t.calls.undeclared.Valid() {
		return fmt.Errorf("%w: dispatcher effect %s runs an undeclared Program", ErrIncompleteRecording, t.calls.undeclared)
	}
	return nil
}

// UsageReport returns the recorded usage of all models in the tree. Missing
// counts the entries without complete token counts, which providers may omit.
func (t Trajectory) UsageReport() (UsageReport, error) {
	if err := t.CheckCoverage(); err != nil {
		return UsageReport{}, err
	}
	return newUsageReport(slices.Clone(t.calls.usage))
}

func (t Trajectory) TotalTokens() (int64, error) {
	usage, err := t.UsageReport()
	if err != nil {
		return 0, err
	}
	if usage.Missing != 0 {
		return 0, fmt.Errorf("%w: model token accounting is absent", ErrIncompleteRecording)
	}
	return usage.KnownTokens, nil
}

// BehaviorDigest returns a digest of what the run did. It leaves out provider
// IDs, times, epochs, token counts, and the order between siblings. project
// selects what matters in the output of the root.
//
// Only digests from the same version of this package are comparable, so store a
// trajectory, not its digest, as a baseline.
func (t Trajectory) BehaviorDigest(project eval.Projection[run.Payload, json.RawMessage]) (string, error) {
	if err := t.CheckCoverage(); err != nil {
		return "", err
	}
	if project == nil {
		return "", fmt.Errorf("%w: output projection is required", ErrInvalidSample)
	}
	projection, err := projectBehavior(t, project)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	if err := jsonv2.MarshalWrite(digest, projection, jsonv2.Deterministic(true), jsontext.ReorderRawObjects(true)); err != nil {
		return "", fmt.Errorf("%w: encode behavior: %w", ErrInvalidTrajectory, err)
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

const baselineDigestParameter = "baseline_digest"

func (t Trajectory) consistencyReport(baseline Trajectory, project eval.Projection[run.Payload, json.RawMessage]) (eval.Report, error) {
	actualDigest, err := t.BehaviorDigest(project)
	if err != nil {
		return eval.Report{}, err
	}
	baselineDigest, err := baseline.BehaviorDigest(project)
	if err != nil {
		return eval.Report{}, err
	}
	passed := actualDigest == baselineDigest
	feedback := "semantic trajectory matched the replay baseline"
	if !passed {
		feedback = "semantic trajectory differed from the replay baseline"
	}
	var parameters metadata.Map
	if err := parameters.Set(baselineDigestParameter, baselineDigest); err != nil {
		return eval.Report{}, err
	}
	return binaryReport(MetricConsistency, passed, feedback, parameters)
}
