package swebench

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
)

// Prediction is a candidate patch, kept byte for byte. An empty Patch is still
// a submission; a task without a Prediction has none.
type Prediction struct {
	InstanceID string
	Patch      string
}

func (p Prediction) Digest() string { return digest([]byte(p.Patch)) }

// SubmissionConfig configures a [Submission]. Predictions may leave out tasks
// of the selection.
type SubmissionConfig struct {
	Selection   Selection
	Model       string
	AttemptID   string
	Predictions []Prediction
}

// Submission is one attempt at a [Selection]. The RunID depends on the
// selection, the harness, the model, the attempt ID, and every patch. The
// harness replaces each slash in the model name with __, and the result must be
// a safe directory name.
type Submission struct {
	selection   Selection
	model       string
	attemptID   string
	predictions []Prediction
	runID       string
}

func NewSubmission(config SubmissionConfig) (Submission, error) {
	if config.Selection.digest == "" {
		return Submission{}, fmt.Errorf("%w: initialized selection is required", ErrInvalidSubmission)
	}
	if !nonempty(config.Model) || !pathComponent(strings.ReplaceAll(config.Model, "/", "__")) || !nonempty(config.AttemptID) {
		return Submission{}, fmt.Errorf("%w: safe model and non-empty attempt ID are required", ErrInvalidSubmission)
	}
	predictions := slices.Clone(config.Predictions)
	slices.SortFunc(predictions, func(left, right Prediction) int { return strings.Compare(left.InstanceID, right.InstanceID) })
	for index, prediction := range predictions {
		if _, found := config.Selection.task(prediction.InstanceID); !found {
			return Submission{}, fmt.Errorf("%w: instance %q is outside selection", ErrInvalidSubmission, prediction.InstanceID)
		}
		if index > 0 && predictions[index-1].InstanceID == prediction.InstanceID {
			return Submission{}, fmt.Errorf("%w: duplicate prediction %q", ErrInvalidSubmission, prediction.InstanceID)
		}
	}
	type identityPrediction struct {
		InstanceID string `json:"instance_id"`
		Patch      string `json:"model_patch"`
	}
	identityPredictions := make([]identityPrediction, len(predictions))
	for index, prediction := range predictions {
		identityPredictions[index] = identityPrediction(prediction)
	}
	identity, err := jsonv2.Marshal(struct {
		Selection       string               `json:"selection"`
		HarnessRevision string               `json:"harness_revision"`
		Model           string               `json:"model"`
		AttemptID       string               `json:"attempt_id"`
		Predictions     []identityPrediction `json:"predictions"`
	}{config.Selection.digest, HarnessRevision, config.Model, config.AttemptID, identityPredictions})
	if err != nil {
		return Submission{}, fmt.Errorf("%w: encode identity: %w", ErrInvalidSubmission, err)
	}
	return Submission{
		selection: config.Selection, model: config.Model, attemptID: config.AttemptID,
		predictions: predictions, runID: strings.TrimPrefix(digest(identity), digestPrefix),
	}, nil
}

func (s Submission) Selection() Selection      { return s.selection }
func (s Submission) Model() string             { return s.model }
func (s Submission) AttemptID() string         { return s.attemptID }
func (s Submission) RunID() string             { return s.runID }
func (s Submission) Predictions() []Prediction { return slices.Clone(s.predictions) }

// WritePredictions writes the JSON Lines that the harness reads. A failed write
// can leave a part of them behind.
func (s Submission) WritePredictions(writer io.Writer) error {
	if s.runID == "" || lo.IsNil(writer) {
		return fmt.Errorf("%w: initialized submission and writer are required", ErrInvalidSubmission)
	}
	var buffer bytes.Buffer
	for _, prediction := range s.predictions {
		line, err := jsonv2.Marshal(struct {
			InstanceID string `json:"instance_id"`
			Model      string `json:"model_name_or_path"`
			Patch      string `json:"model_patch"`
		}{prediction.InstanceID, s.model, prediction.Patch})
		if err != nil {
			return fmt.Errorf("%w: encode %q: %w", ErrInvalidSubmission, prediction.InstanceID, err)
		}
		buffer.Write(line)
		buffer.WriteByte('\n')
	}
	if _, err := buffer.WriteTo(writer); err != nil {
		return fmt.Errorf("eval/swebench: write predictions: %w", err)
	}
	return nil
}

// Arguments returns the arguments with which Python runs the harness on this
// submission. datasetPath names a copy of the selected dataset, and
// predictionsPath the output of [Submission.WritePredictions].
func (s Submission) Arguments(datasetPath, predictionsPath string) ([]string, error) {
	if s.runID == "" || !nonempty(datasetPath) || !nonempty(predictionsPath) {
		return nil, fmt.Errorf("%w: initialized submission and dataset/prediction paths are required", ErrInvalidSubmission)
	}
	arguments := []string{
		"-m", "swebench.harness.run_evaluation", "--dataset_name", datasetPath,
		"--split", s.selection.split, "--predictions_path", predictionsPath,
		"--run_id", s.runID, "--instance_ids",
	}
	for _, task := range s.selection.tasks {
		arguments = append(arguments, task.InstanceID)
	}
	return arguments, nil
}

// Collect reads a complete run from the working directory of the harness, which
// must not change meanwhile. Open it with [os.OpenRoot] and use [os.Root.FS],
// because [os.DirFS] follows symbolic links out of the directory.
//
// There must be one results.json for the whole selection. If the cases ran
// separately, call make_run_report of the harness once for all of them. A
// missing or malformed report of a case becomes [StatusError]. An artifact of
// another submission, or a results.json that contradicts the cases, is an
// error.
func (s Submission) Collect(artifacts fs.FS) (Collection, error) {
	if s.runID == "" || lo.IsNil(artifacts) {
		return Collection{}, fmt.Errorf("%w: initialized submission and artifact filesystem are required", ErrInvalidArtifacts)
	}
	results := make([]CaseResult, 0, s.selection.Len())
	for _, task := range s.selection.tasks {
		result, err := s.collectCase(artifacts, task)
		if err != nil {
			return Collection{}, err
		}
		results = append(results, result)
	}
	summaryData, err := fs.ReadFile(artifacts, path.Join("logs", "evaluation", s.runID, "results.json"))
	if err != nil {
		return Collection{}, fmt.Errorf("%w: read official run summary: %w", ErrInvalidArtifacts, err)
	}
	summary, err := importSummary(summaryData, results)
	if err != nil {
		return Collection{}, err
	}
	return Collection{results: results, summary: summary}, nil
}

func (s Submission) collectCase(artifacts fs.FS, task Task) (CaseResult, error) {
	result := CaseResult{task: task, selectionDigest: s.selection.digest, runID: s.runID}
	index, found := slices.BinarySearchFunc(s.predictions, task.InstanceID, func(prediction Prediction, id string) int {
		return strings.Compare(prediction.InstanceID, id)
	})
	if !found {
		return result, nil
	}
	prediction := s.predictions[index]
	result.candidateDigest = prediction.Digest()
	if prediction.Patch == "" {
		result.emptyPatch = true
		return result, nil
	}
	directory := path.Join("logs", "evaluation", s.runID, strings.ReplaceAll(s.model, "/", "__"), task.InstanceID)
	reportData, reportErr := fs.ReadFile(artifacts, path.Join(directory, "report.json"))
	result.completed = reportErr == nil
	patch, patchErr := fs.ReadFile(artifacts, path.Join(directory, "patch.diff"))
	if patchErr != nil && !errors.Is(patchErr, fs.ErrNotExist) {
		return CaseResult{}, fmt.Errorf("%w: read candidate %q: %w", ErrInvalidArtifacts, task.InstanceID, patchErr)
	}
	if patchErr == nil && digest(patch) != result.candidateDigest {
		return CaseResult{}, fmt.Errorf("%w: candidate digest mismatch for %q", ErrArtifactMismatch, task.InstanceID)
	}
	if reportErr != nil {
		if !errors.Is(reportErr, fs.ErrNotExist) {
			return CaseResult{}, fmt.Errorf("%w: read report %q: %w", ErrInvalidArtifacts, task.InstanceID, reportErr)
		}
		result.err = fmt.Errorf("%w: %q report unavailable: %w", ErrNoGrade, task.InstanceID, reportErr)
		return result, nil
	}
	if patchErr != nil {
		return CaseResult{}, fmt.Errorf("%w: report for %q has no candidate artifact: %w", ErrArtifactMismatch, task.InstanceID, patchErr)
	}
	result.reportDigest = digest(reportData)
	report, err := importReport(reportData, task.InstanceID)
	if err != nil {
		if errors.Is(err, ErrArtifactMismatch) {
			return CaseResult{}, err
		}
		result.err = err
		return result, nil
	}
	result.official = &report
	return result, nil
}
