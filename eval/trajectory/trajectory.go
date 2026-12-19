package trajectory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"maps"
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
	owned := run.Log{Root: config.Log.Root, Entries: make([]run.Entry, 0, len(config.Log.Entries))}
	var usage run.Usage
	root, err := config.Log.Walk(func(entry run.Entry, _ run.Inbox) error {
		cloned, err := entry.Clone()
		if err != nil {
			return err
		}
		owned.Entries = append(owned.Entries, cloned)
		usage, err = usage.AddRecord(entry.Record)
		return err
	})
	if err != nil {
		return Trajectory{}, fmt.Errorf("%w: log: %w", ErrInvalidTrajectory, err)
	}
	if !owned.Complete() {
		return Trajectory{}, fmt.Errorf("%w: %w: log does not begin at the tree start", ErrInvalidTrajectory, ErrIncompleteRecording)
	}
	coverage := config.Coverage.clone()
	calls, err := projectCalls(owned, coverage)
	if err != nil {
		return Trajectory{}, err
	}
	return Trajectory{log: owned, coverage: coverage, root: root, calls: calls, treeUsage: usage}, nil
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

func (t *Trajectory) UnmarshalJSON(data []byte) error {
	var config Config
	if err := jsonv2.Unmarshal(data, &config, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidTrajectory, err)
	}
	value, err := New(config)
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
	return t.log.Clone()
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

func (t Trajectory) ModelCalls() []ModelCall {
	calls := make([]ModelCall, 0, len(t.calls.models))
	for _, call := range t.calls.models {
		calls = append(calls, call.Clone())
	}
	slices.SortFunc(calls, func(left, right ModelCall) int { return left.EffectID.Compare(right.EffectID) })
	return calls
}

func (t Trajectory) ToolCalls() []ToolCall {
	calls := make([]ToolCall, 0, len(t.calls.tools))
	for _, call := range t.calls.tools {
		calls = append(calls, call.Clone())
	}
	slices.SortFunc(calls, func(left, right ToolCall) int { return left.EffectID.Compare(right.EffectID) })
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
	encoded, err := jsonv2.Marshal(projection, jsonv2.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("%w: encode behavior: %w", ErrInvalidTrajectory, err)
	}
	canonical := jsontext.Value(encoded)
	if err := canonical.Format(jsontext.ReorderRawObjects(true)); err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func (t Trajectory) semanticToolCalls(paths map[run.ProcessID]string) []ToolCall {
	return slices.SortedFunc(maps.Values(t.calls.tools), func(left, right ToolCall) int {
		return compareSemanticEffects(left.EffectID, right.EffectID, paths)
	})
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
