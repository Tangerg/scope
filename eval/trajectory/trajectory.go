package trajectory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/eval"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Log owns every runtime fact. Coverage is an independent host declaration of
// opaque dispatcher protocols; no outcome, usage, or call can be supplied beside
// the log and disagree with it.
type Config struct {
	Log      run.Log   `json:"log"`
	Coverage *Coverage `json:"coverage,omitzero"`
}

// Admission validates the owned log once. Detached accessors cannot invalidate
// it, so evaluation never replays the same history merely to check a value.
type Trajectory struct {
	log       run.Log
	coverage  *Coverage
	root      run.ProcessInspection
	calls     callProjection
	treeUsage run.Usage
}

func New(config Config) (Trajectory, error) {
	log, err := detachLog(config.Log)
	if err != nil {
		return Trajectory{}, err
	}
	return Config{Log: log, Coverage: config.Coverage.clone()}.admit()
}

// Only the public constructor and accessor cross a mutable ownership
// boundary. Decoding already owns its entries, and reading them needs no fold.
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

// ModelCalls returns independent snapshots in structural process and Effect order.
func (t Trajectory) ModelCalls() []ModelCall {
	calls := make([]ModelCall, 0, len(t.calls.models))
	for _, call := range t.calls.models {
		calls = append(calls, call.Clone())
	}
	return calls
}

// ToolCalls returns independent snapshots in structural process and Effect order.
func (t Trajectory) ToolCalls() []ToolCall {
	calls := make([]ToolCall, 0, len(t.calls.tools))
	for _, call := range t.calls.tools {
		calls = append(calls, call.Clone())
	}
	return calls
}

// HistoryComplete reports whether the root has exited. New admits only a log
// that begins at the tree start, and a root exits only after its descendants
// exit, so the retained history then holds every Step of the tree. An Effect
// that settled Unknown stays Unknown in it. Recovery changes Epoch, never the
// completeness of retained log history.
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
	// run admits an Exit only after every declared effect has settled.
	return nil
}

func (t Trajectory) usageSummary() (UsageReport, error) {
	if err := t.CheckCoverage(); err != nil {
		return UsageReport{}, err
	}
	var report UsageReport
	for _, entry := range t.calls.usage {
		tokens, complete := entry.Receipt.Counts.Total()
		if !complete {
			report.Missing++
		}
		if tokens > math.MaxInt64-report.KnownTokens {
			return UsageReport{}, fmt.Errorf("%w: total model tokens overflow int64", ErrInvalidTrajectory)
		}
		report.KnownTokens += tokens
	}
	return report, nil
}

// UsageReport retains known costs even when some calls lack counts. It
// includes auxiliary receipts observed before reconciliation.
func (t Trajectory) UsageReport() (UsageReport, error) {
	report, err := t.usageSummary()
	if err != nil {
		return UsageReport{}, err
	}
	report.Entries = slices.Grow(report.Entries, len(t.calls.usage))
	for _, entry := range t.calls.usage {
		report.Entries = append(report.Entries, *entry)
	}
	return report, nil
}

func (t Trajectory) TotalTokens() (int64, error) {
	usage, err := t.usageSummary()
	if err != nil {
		return 0, err
	}
	if usage.Missing != 0 {
		return 0, fmt.Errorf("%w: model token accounting is absent", ErrIncompleteRecording)
	}
	return usage.KnownTokens, nil
}

// BehaviorDigest excludes provider identifiers, timestamps, writer epochs,
// sibling publication order, and token accounting. The output projection must
// select application meaning from the otherwise opaque root output.
// Compare digests produced by the same version. Store the trajectory as the
// baseline so both projections can be computed together after an upgrade.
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
	// The projection fixes field order. Only raw values supplied by the
	// host, models and tools have arbitrary object order. Preserve exact
	// number spellings while writing those objects through the same encoder.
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
