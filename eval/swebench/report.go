package swebench

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/eval"
)

const (
	metricNamespace          = "swebench"
	resolvedName             = "resolved"
	harnessRevisionParameter = "harness_revision"
	gradeEvidenceKey         = "grade"
)

// Status is the outcome of a case. Only [StatusResolved] and [StatusUnresolved]
// come from an official report.
type Status string

const (
	StatusMissingPrediction Status = "missing_prediction"
	StatusEmptyPatch        Status = "empty_patch"
	StatusError             Status = "error"
	StatusResolved          Status = "resolved"
	StatusUnresolved        Status = "unresolved"
)

func (s Status) classifiable() bool {
	return s == StatusError || s == StatusUnresolved
}

type FailureKind string

const (
	FailureUnspecified    FailureKind = ""
	FailureInfrastructure FailureKind = "infrastructure"
	FailureAmbiguous      FailureKind = "ambiguous"
)

// Failure is how the official run summary classifies an unsuccessful case. The
// harness can derive it from the logs of a case that has no report.
type Failure struct {
	Kind   FailureKind
	Reason string
}

// TestResults holds the names of tests as the official grader reports them.
type TestResults struct {
	Success []string `json:"success"`
	Failure []string `json:"failure"`
}

func (t TestResults) clone() TestResults {
	return TestResults{Success: slices.Clone(t.Success), Failure: slices.Clone(t.Failure)}
}

// TestsStatus holds the four official groups of tests, named by their result
// before and after the reference patch.
type TestsStatus struct {
	FailToPass TestResults `json:"FAIL_TO_PASS"`
	PassToPass TestResults `json:"PASS_TO_PASS"`
	FailToFail TestResults `json:"FAIL_TO_FAIL"`
	PassToFail TestResults `json:"PASS_TO_FAIL"`
}

func (t TestsStatus) clone() TestsStatus {
	return TestsStatus{
		FailToPass: t.FailToPass.clone(), PassToPass: t.PassToPass.clone(),
		FailToFail: t.FailToFail.clone(), PassToFail: t.PassToFail.clone(),
	}
}

func (t TestsStatus) complete() bool {
	for _, tests := range [...]TestResults{t.FailToPass, t.PassToPass, t.FailToFail, t.PassToFail} {
		if tests.Success == nil || tests.Failure == nil {
			return false
		}
	}
	return true
}

// OfficialReport is what the harness reports about one case.
// PatchSuccessfullyApplied is set once the harness accepts the test log, and is
// not the exit status of the patch command. InfraFailure belongs to this
// report, while [CaseResult.Failure] comes from the run summary, which can also
// inspect logs.
type OfficialReport struct {
	PatchIsNone              bool
	PatchExists              bool
	PatchSuccessfullyApplied bool
	Resolved                 bool
	InfraFailure             bool
	InfraFailureReason       string
	TestsStatus              *TestsStatus
}

// consistent rejects field combinations the pinned harness never writes.
func (o OfficialReport) consistent() bool {
	if o.Resolved && (!o.PatchSuccessfullyApplied || o.InfraFailure) {
		return false
	}
	if o.InfraFailure && o.InfraFailureReason == "" {
		return false
	}
	return o.PatchSuccessfullyApplied == (o.TestsStatus != nil)
}

func (o OfficialReport) clone() OfficialReport {
	if o.TestsStatus != nil {
		status := o.TestsStatus.clone()
		o.TestsStatus = &status
	}
	return o
}

// CaseResult is the result of one task. Completed reports whether there is a
// report file, which can still be malformed. The digests cover the exact bytes
// of the patch and of the report.
type CaseResult struct {
	task            Task
	selectionDigest string
	runID           string
	candidateDigest string
	reportDigest    string
	emptyPatch      bool
	completed       bool
	official        *OfficialReport
	failure         Failure
	err             error
}

func (c CaseResult) Task() Task { return c.task }

func (c CaseResult) Status() Status {
	switch {
	case c.official != nil && c.official.Resolved:
		return StatusResolved
	case c.official != nil:
		return StatusUnresolved
	case c.candidateDigest == "":
		return StatusMissingPrediction
	case c.emptyPatch:
		return StatusEmptyPatch
	default:
		return StatusError
	}
}

func (c CaseResult) Completed() bool         { return c.completed }
func (c CaseResult) CandidateDigest() string { return c.candidateDigest }
func (c CaseResult) ReportDigest() string    { return c.reportDigest }
func (c CaseResult) Failure() Failure        { return c.failure }
func (c CaseResult) Err() error              { return c.err }

func (c CaseResult) Official() (OfficialReport, bool) {
	if c.official == nil {
		return OfficialReport{}, false
	}
	return c.official.clone(), true
}

// GradeID identifies the official report together with its candidate, task,
// selection, harness, and attempt. It is empty without a valid report.
func (c CaseResult) GradeID() string {
	if c.official == nil {
		return ""
	}
	return digest([]byte(c.runID + c.selectionDigest + c.task.Digest + HarnessRevision + c.candidateDigest + c.reportDigest))
}

// Report converts the official report. Without one it returns [ErrNoGrade]
// rather than a score of zero, so a mean of these scores covers only graded
// cases. The official resolution rate is Resolved divided by Total in the
// [Summary].
func (c CaseResult) Report() (eval.Report, error) {
	if c.official == nil {
		if c.err != nil {
			return eval.Report{}, fmt.Errorf("%w: %q: %w", ErrNoGrade, c.task.InstanceID, c.err)
		}
		return eval.Report{}, fmt.Errorf("%w: %q has status %q", ErrNoGrade, c.task.InstanceID, c.Status())
	}
	var parameters metadata.Map
	if err := parameters.Set(harnessRevisionParameter, HarnessRevision); err != nil {
		return eval.Report{}, err
	}
	metric, err := eval.NewMetric(eval.MetricConfig{Namespace: metricNamespace, Name: resolvedName, Parameters: parameters})
	if err != nil {
		return eval.Report{}, err
	}
	verdict := eval.VerdictFail
	score := eval.Score(0)
	if c.official.Resolved {
		verdict = eval.VerdictPass
		score = eval.Score(1)
	}
	var evidence metadata.Map
	if err := evidence.Set(gradeEvidenceKey, struct {
		ID              string  `json:"id"`
		RunID           string  `json:"run_id"`
		SelectionDigest string  `json:"selection_digest"`
		Task            Task    `json:"task"`
		CandidateDigest string  `json:"candidate_digest"`
		ReportDigest    string  `json:"report_digest"`
		Failure         Failure `json:"failure"`
	}{c.GradeID(), c.runID, c.selectionDigest, c.task, c.candidateDigest, c.reportDigest, c.failure}); err != nil {
		return eval.Report{}, err
	}
	report := eval.Report{
		Metric: metric, Score: &score, Metadata: evidence,
		Decision: &eval.Decision{Policy: eval.Policy{Namespace: metricNamespace, Name: resolvedName}, Verdict: verdict},
	}
	if err := report.Validate(); err != nil {
		return eval.Report{}, err
	}
	return report, nil
}

type officialReportWire struct {
	PatchIsNone              *bool        `json:"patch_is_None"`
	PatchExists              *bool        `json:"patch_exists"`
	PatchSuccessfullyApplied *bool        `json:"patch_successfully_applied"`
	Resolved                 *bool        `json:"resolved"`
	InfraFailure             *bool        `json:"infra_failure"`
	InfraFailureReason       string       `json:"infra_failure_reason,omitzero"`
	TestsStatus              *TestsStatus `json:"tests_status,omitzero"`
}

func importReport(data []byte, instanceID string) (OfficialReport, error) {
	var wire map[string]officialReportWire
	if err := jsonv2.Unmarshal(data, &wire, jsonv2.RejectUnknownMembers(true)); err != nil {
		return OfficialReport{}, fmt.Errorf("%w: decode report %q: %w", ErrInvalidArtifacts, instanceID, err)
	}
	report, found := wire[instanceID]
	if !found || len(wire) != 1 {
		return OfficialReport{}, fmt.Errorf("%w: report must contain only instance %q", ErrArtifactMismatch, instanceID)
	}
	return report.official(instanceID)
}

func (o officialReportWire) official(instanceID string) (OfficialReport, error) {
	if o.PatchIsNone == nil || o.PatchExists == nil || o.PatchSuccessfullyApplied == nil || o.Resolved == nil || o.InfraFailure == nil {
		return OfficialReport{}, fmt.Errorf("%w: report %q omits a required boolean", ErrInvalidArtifacts, instanceID)
	}
	report := OfficialReport{
		PatchIsNone: *o.PatchIsNone, PatchExists: *o.PatchExists,
		PatchSuccessfullyApplied: *o.PatchSuccessfullyApplied, Resolved: *o.Resolved,
		InfraFailure: *o.InfraFailure, InfraFailureReason: o.InfraFailureReason,
		TestsStatus: o.TestsStatus,
	}
	if report.PatchIsNone || !report.PatchExists {
		return OfficialReport{}, fmt.Errorf("%w: report %q does not describe its non-empty prediction", ErrArtifactMismatch, instanceID)
	}
	if !report.consistent() {
		return OfficialReport{}, fmt.Errorf("%w: contradictory report fields for %q", ErrInvalidArtifacts, instanceID)
	}
	if report.TestsStatus != nil && !report.TestsStatus.complete() {
		return OfficialReport{}, fmt.Errorf("%w: report %q omits required test status arrays", ErrInvalidArtifacts, instanceID)
	}
	return report, nil
}
