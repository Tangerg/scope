// Command evaluator_optimizer improves a draft in a loop of two child
// processes, one that writes and one that scores, until the score is high
// enough or the iterations run out.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
)

const (
	acceptanceThreshold     = 0.9
	workerBudgetSteps       = 8
	workerBudgetEffects     = 4
	workerBudgetMessages    = 8
	iterationBudgetSteps    = 64
	iterationBudgetEffects  = 32
	iterationBudgetMessages = 64
)

func main() {
	if err := runExample(context.Background(), os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runExample(ctx context.Context, output io.Writer) error {
	report, evidence, err := execute(
		ctx,
		optimizationRequest{Objective: "improve the release draft"},
		[]float64{0.4, 0.7, 0.95},
		acceptanceThreshold,
	)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(
		output,
		"objective: %s\nbest: %s\nscore: %.2f\nattempts: %d\naccepted: %t\nprocesses: %d\n",
		report.Objective,
		report.best().Candidate.Content,
		report.best().Assessment.Score,
		len(report.History),
		report.Accepted,
		evidence.ProcessCount(),
	)
	return err
}

type optimizationRequest struct {
	Objective string `json:"objective"`
}

type candidate struct {
	Content string `json:"content"`
}

type assessment struct {
	Score    float64 `json:"score"`
	Feedback string  `json:"feedback"`
}

type attempt struct {
	Candidate  candidate  `json:"candidate"`
	Assessment assessment `json:"assessment"`
}

func (a attempt) valid() bool {
	return strings.TrimSpace(a.Candidate.Content) != "" &&
		validScore(a.Assessment.Score) && strings.TrimSpace(a.Assessment.Feedback) != ""
}

type optimizationState struct {
	Objective string     `json:"objective"`
	History   []attempt  `json:"history"`
	Current   *candidate `json:"current,omitzero"`
}

func (o optimizationState) validatePending() error {
	if err := o.validateHistory(); err != nil {
		return err
	}
	if o.Current == nil || strings.TrimSpace(o.Current.Content) == "" {
		return errors.New("optimizer did not produce the next complete revision")
	}
	return nil
}

func (o optimizationState) validateSettled() error {
	if err := o.validateHistory(); err != nil {
		return err
	}
	if o.Current != nil {
		return errors.New("evaluated candidate must belong only to history")
	}
	return nil
}

func (o optimizationState) validateHistory() error {
	if strings.TrimSpace(o.Objective) == "" || o.Objective != strings.TrimSpace(o.Objective) {
		return errors.New("optimization objective must be non-empty and trimmed")
	}
	if o.History == nil {
		return errors.New("optimization history must be initialized")
	}
	for index, recorded := range o.History {
		if !recorded.valid() {
			return fmt.Errorf("attempt %d is invalid", index)
		}
	}
	return nil
}

func (o optimizationState) earliestBest() (attempt, bool) {
	if len(o.History) == 0 {
		return attempt{}, false
	}
	best := o.History[0]
	for _, recorded := range o.History[1:] {
		if recorded.Assessment.Score > best.Assessment.Score {
			best = recorded
		}
	}
	return best, true
}

func (o optimizationState) accepted(threshold float64) bool {
	best, present := o.earliestBest()
	return present && best.Assessment.Score >= threshold
}

type optimizationReport struct {
	Objective string    `json:"objective"`
	History   []attempt `json:"history"`
	Accepted  bool      `json:"accepted"`
}

func (o optimizationReport) best() attempt {
	best, _ := optimizationState{History: o.History}.earliestBest()
	return best
}

type executionEvidence struct {
	Programs map[string]int
}

func (e executionEvidence) ProcessCount() int {
	count := 0
	for _, processes := range e.Programs {
		count += processes
	}
	return count
}

func execute(
	ctx context.Context,
	request optimizationRequest,
	scores []float64,
	threshold float64,
) (_ optimizationReport, _ executionEvidence, err error) {
	runtime, err := run.New(ctx, run.Config{Build: "example-evaluator-optimizer", Store: run.NewMemoryStore()})
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	defer func() {
		err = errors.Join(err, runtime.Close(context.WithoutCancel(ctx)))
	}()
	root, err := newEvaluatorOptimizer(runtime.Build(), scores, threshold)
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}

	input, err := run.EncodePayload(request)
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	handle, err := runtime.Start(ctx, root, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "example", Key: "run"}, Input: input})
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	result, err := handle.Await(ctx)
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	output, err := result.Output()
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	report, err := output.Decode[optimizationReport]()
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	log, err := runtime.History(ctx, result.ProcessID())
	if err != nil {
		return optimizationReport{}, executionEvidence{}, err
	}
	evidence := executionEvidence{
		Programs: make(map[string]int),
	}
	for _, entry := range log.Entries {
		if started, ok := entry.Start(); ok {
			evidence.Programs[started.Program.Name()]++
		}
	}
	return report, evidence, nil
}

func newEvaluatorOptimizer(build run.Build, scores []float64, threshold float64) (run.Program[run.Payload, run.Payload], error) {
	frozenScores, err := validateScoreSchedule(scores, threshold)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	optimizer, err := newOptimizerProgram(build)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	evaluator, err := newEvaluatorProgram(build, frozenScores)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	iteration, err := newIterationProgram(build, optimizer, evaluator)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	root, err := newOptimizationRoot(build, iteration, threshold, uint64(len(frozenScores)))
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	return root, nil
}

func validateScoreSchedule(scores []float64, threshold float64) ([]float64, error) {
	if len(scores) == 0 {
		return nil, errors.New("score schedule must contain at least one iteration")
	}
	if !validScore(threshold) || threshold == 0 {
		return nil, errors.New("acceptance threshold must be within (0, 1]")
	}
	frozenScores := slices.Clone(scores)
	for index, score := range frozenScores {
		if !validScore(score) {
			return nil, fmt.Errorf("score schedule entry %d must be within [0, 1]", index)
		}
	}
	return frozenScores, nil
}

func newOptimizerProgram(build run.Build) (run.Program[run.Payload, run.Payload], error) {
	return transformProgram(build,
		"example.evaluator_optimizer.optimizer",
		"Produce one revised candidate from the objective and latest evaluator feedback.",
		struct{}{},
		func(state optimizationState) (optimizationState, error) {
			if err := state.validateSettled(); err != nil {
				return optimizationState{}, err
			}
			revision := uint32(len(state.History) + 1)
			content := fmt.Sprintf("draft %d", revision)
			if len(state.History) > 0 {
				content += "; addressed: " + state.History[len(state.History)-1].Assessment.Feedback
			}
			state.Current = &candidate{Content: content}
			return state, nil
		},
	)
}

func newEvaluatorProgram(build run.Build, scores []float64) (run.Program[run.Payload, run.Payload], error) {
	return transformProgram(build,
		"example.evaluator_optimizer.evaluator",
		"Score one candidate, provide revision feedback, and retain the stable best attempt.",
		struct {
			Scores []float64 `json:"scores"`
		}{Scores: scores},
		func(state optimizationState) (optimizationState, error) {
			if validatePendingStateErr := state.validatePending(); validatePendingStateErr != nil {
				return optimizationState{}, validatePendingStateErr
			}
			index := len(state.History)
			if index >= len(scores) {
				return optimizationState{}, fmt.Errorf("no assessment scheduled for revision %d", index+1)
			}
			score := scores[index]
			feedback := fmt.Sprintf("raise quality after revision %d", index+1)
			latest := attempt{
				Candidate:  *state.Current,
				Assessment: assessment{Score: score, Feedback: feedback},
			}
			state.History = append(slices.Clone(state.History), latest)
			state.Current = nil
			if validateSettledStateErr := state.validateSettled(); validateSettledStateErr != nil {
				return optimizationState{}, validateSettledStateErr
			}
			return state, nil
		},
	)
}

func newIterationProgram(
	build run.Build,
	optimizer run.Program[run.Payload, run.Payload],
	evaluator run.Program[run.Payload, run.Payload],
) (run.Program[run.Payload, run.Payload], error) {
	workerBudget := run.Budget{
		Steps: run.NewQuota(workerBudgetSteps), Effects: run.NewQuota(workerBudgetEffects), Messages: run.NewQuota(workerBudgetMessages),
	}
	optimize, err := workflow.Call("optimize", run.ChildBinding{Program: optimizer, Budget: workerBudget})
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	evaluate, err := workflow.Call("evaluate", run.ChildBinding{Program: evaluator, Budget: workerBudget})
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	return workflow.Compile[run.Payload, run.Payload](build, workflow.Config{
		Name: "example.evaluator_optimizer.iteration", Description: "Run one optimizer child followed by one evaluator child.", Stages: []workflow.Stage{optimize, evaluate},
	})
}

func (o optimizationRequest) initialState() (optimizationState, error) {
	objective := strings.TrimSpace(o.Objective)
	if objective == "" || objective != o.Objective {
		return optimizationState{}, errors.New("objective must be non-empty and trimmed")
	}
	return optimizationState{Objective: objective, History: []attempt{}}, nil
}

func finalizeOptimization(result workflow.LoopResult[optimizationState]) (optimizationReport, error) {
	state := result.Value
	if err := state.validateSettled(); err != nil {
		return optimizationReport{}, err
	}
	if _, present := state.earliestBest(); !present {
		return optimizationReport{}, errors.New("loop result has no attempt")
	}
	return optimizationReport{
		Objective: state.Objective, History: slices.Clone(state.History), Accepted: result.Satisfied,
	}, nil
}

func newOptimizationRoot(
	build run.Build,
	iteration run.Program[run.Payload, run.Payload],
	threshold float64,
	maxIterations uint64,
) (run.Program[run.Payload, run.Payload], error) {
	initialize, err := workflow.Transform("initialize", optimizationRequest.initialState)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	iterationBudget := run.Budget{
		Steps: run.NewQuota(iterationBudgetSteps), Effects: run.NewQuota(iterationBudgetEffects), Messages: run.NewQuota(iterationBudgetMessages),
	}
	refine, err := workflow.Loop(workflow.LoopConfig[optimizationState]{
		ID: "refine", Body: run.ChildBinding{Program: iteration, Budget: iterationBudget},
		MaxIterations: run.NewQuota(maxIterations),
		Until: func(state optimizationState) (bool, error) {
			if validateSettledStateErr := state.validateSettled(); validateSettledStateErr != nil {
				return false, validateSettledStateErr
			}
			return state.accepted(threshold), nil
		},
	})
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	finalize, err := workflow.Transform("finalize", finalizeOptimization)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	return workflow.Compile[run.Payload, run.Payload](build, workflow.Config{
		Name: "example.evaluator_optimizer", Description: "Refine candidates through bounded optimizer and evaluator child Processes.",
		Revision: "optimization-v1", Stages: []workflow.Stage{initialize, refine, finalize},
		Configuration: struct {
			Threshold float64 `json:"threshold"`
		}{Threshold: threshold},
	})
}

func validScore(score float64) bool {
	return !math.IsNaN(score) && !math.IsInf(score, 0) && score >= 0 && score <= 1
}

func transformProgram[I, O any](
	build run.Build,
	name, description string,
	configuration any,
	transform workflow.TransformFunc[I, O],
) (run.Program[run.Payload, run.Payload], error) {
	stage, err := workflow.Transform("transform", transform)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	return workflow.Compile[run.Payload, run.Payload](build, workflow.Config{
		Name: name, Description: description, Revision: name, Stages: []workflow.Stage{stage}, Configuration: configuration,
	})
}
