// Command workflow_patterns shows prompt chaining, routing, sectioning, and
// voting in one workflow.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
)

const (
	patternChildBudgetSteps    = 16
	patternChildBudgetEffects  = 8
	patternChildBudgetMessages = 16
	sectionMaxConcurrency      = 2
	voteMaxConcurrency         = 2
	urgentRouteID              = "urgent"
	standardRouteID            = "standard"
	factsSectionID             = "facts"
	risksSectionID             = "risks"
	approveFirstBallotID       = "approve_first"
	rejectFirstBallotID        = "reject_first"
	rejectSecondBallotID       = "reject_second"
	approveSecondBallotID      = "approve_second"
)

func main() {
	if err := runExample(context.Background(), os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runExample(ctx context.Context, output io.Writer) error {
	report, evidence, err := execute(ctx, patternRequest{Text: "  release agent  ", Urgent: true})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(
		output,
		"chain: %s -> %s\nroute: %s\nsections: %s, %s\nvote: %s %d/%d\nprocesses: %d\n",
		report.Normalized,
		report.Summary,
		report.Route,
		report.Sections[0],
		report.Sections[1],
		report.Decision,
		report.DecisionVotes,
		report.TotalVotes,
		evidence.ProcessCount(),
	)
	return err
}

type patternRequest struct {
	Text   string `json:"text"`
	Urgent bool   `json:"urgent"`
}

type chainState struct {
	Normalized string `json:"normalized"`
	Summary    string `json:"summary"`
	Urgent     bool   `json:"urgent"`
}

type routedState struct {
	Normalized string `json:"normalized"`
	Summary    string `json:"summary"`
	Route      string `json:"route"`
}

type sectionContent struct {
	Content string `json:"content"`
}

type finding struct {
	Section string `json:"section"`
	Content string `json:"content"`
}

type findingBundle struct {
	Normalized string    `json:"normalized"`
	Summary    string    `json:"summary"`
	Route      string    `json:"route"`
	Findings   []finding `json:"findings"`
}

type ballotChoice string

const (
	ballotApprove ballotChoice = "approve"
	ballotReject  ballotChoice = "reject"
)

func (b ballotChoice) valid() bool { return b == ballotApprove || b == ballotReject }

type ballot struct {
	Choice ballotChoice `json:"choice"`
}

type patternReport struct {
	Normalized    string       `json:"normalized"`
	Summary       string       `json:"summary"`
	Route         string       `json:"route"`
	Sections      []string     `json:"sections"`
	Decision      ballotChoice `json:"decision"`
	DecisionVotes int          `json:"decision_votes"`
	TotalVotes    int          `json:"total_votes"`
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
	request patternRequest,
) (_ patternReport, _ executionEvidence, err error) {
	runtime, err := run.New(ctx, run.Config{Build: "example-workflow-patterns", Store: run.NewMemoryStore()})
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	defer func() {
		err = errors.Join(err, runtime.Close(context.WithoutCancel(ctx)))
	}()
	root, err := newWorkflowPatterns(runtime.Build())
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	input, err := run.EncodePayload(request)
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	handle, err := runtime.Start(ctx, root, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "example", Key: "run"}, Input: input})
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	result, err := handle.Await(ctx)
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	output, err := result.Output()
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	report, err := output.Decode[patternReport]()
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	log, err := runtime.History(ctx, result.ProcessID())
	if err != nil {
		return patternReport{}, executionEvidence{}, err
	}
	evidence := executionEvidence{Programs: make(map[string]int)}
	for _, entry := range log.Entries {
		if started, ok := entry.Start(); ok {
			evidence.Programs[started.Program.Name()]++
		}
	}
	return report, evidence, nil
}

func newWorkflowPatterns(build run.Build) (run.Program[run.Payload, run.Payload], error) {
	children, err := newPatternChildren(build)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	budget := run.Budget{
		Steps: run.NewQuota(patternChildBudgetSteps), Effects: run.NewQuota(patternChildBudgetEffects),
		Messages: run.NewQuota(patternChildBudgetMessages),
	}
	stages, err := newPatternStages(children, budget)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	root, err := newPatternRoot(build, stages)
	if err != nil {
		return run.Program[run.Payload, run.Payload]{}, err
	}
	return root, nil
}

type patternChildren struct {
	normalizer    run.Program[run.Payload, run.Payload]
	summarizer    run.Program[run.Payload, run.Payload]
	urgent        run.Program[run.Payload, run.Payload]
	standard      run.Program[run.Payload, run.Payload]
	facts         run.Program[run.Payload, run.Payload]
	risks         run.Program[run.Payload, run.Payload]
	approveFirst  run.Program[run.Payload, run.Payload]
	rejectFirst   run.Program[run.Payload, run.Payload]
	rejectSecond  run.Program[run.Payload, run.Payload]
	approveSecond run.Program[run.Payload, run.Payload]
}

func newPatternChildren(build run.Build) (patternChildren, error) {
	var children patternChildren
	var err error
	children.normalizer, err = transformProgram(build,
		"example.workflow_patterns.normalize",
		"Normalize one request for the following prompt-chain stage.",
		struct{}{},
		patternRequest.normalized,
	)
	if err != nil {
		return patternChildren{}, err
	}
	children.summarizer, err = transformProgram(build,
		"example.workflow_patterns.summarize",
		"Summarize the normalized result from the previous prompt-chain stage.",
		struct{}{},
		chainState.summarized,
	)
	if err != nil {
		return patternChildren{}, err
	}
	children.urgent, err = routeProgram(build, urgentRouteID)
	if err != nil {
		return patternChildren{}, err
	}
	children.standard, err = routeProgram(build, standardRouteID)
	if err != nil {
		return patternChildren{}, err
	}
	children.facts, err = findingProgram(build, factsSectionID)
	if err != nil {
		return patternChildren{}, err
	}
	children.risks, err = findingProgram(build, risksSectionID)
	if err != nil {
		return patternChildren{}, err
	}
	children.approveFirst, err = ballotProgram(build, approveFirstBallotID, ballotApprove)
	if err != nil {
		return patternChildren{}, err
	}
	children.rejectFirst, err = ballotProgram(build, rejectFirstBallotID, ballotReject)
	if err != nil {
		return patternChildren{}, err
	}
	children.rejectSecond, err = ballotProgram(build, rejectSecondBallotID, ballotReject)
	if err != nil {
		return patternChildren{}, err
	}
	children.approveSecond, err = ballotProgram(build, approveSecondBallotID, ballotApprove)
	if err != nil {
		return patternChildren{}, err
	}
	return children, nil
}

func newPatternStages(children patternChildren, budget run.Budget) ([]workflow.Stage, error) {
	normalize, err := workflow.Call("normalize", run.ChildBinding{Program: children.normalizer, Budget: budget})
	if err != nil {
		return nil, err
	}
	summarize, err := workflow.Call("summarize", run.ChildBinding{Program: children.summarizer, Budget: budget})
	if err != nil {
		return nil, err
	}
	route, err := workflow.Switch(workflow.SwitchConfig[chainState]{
		ID:     "route",
		Select: chainState.route,
		Branches: []workflow.Branch{
			{ID: urgentRouteID, Child: run.ChildBinding{Program: children.urgent, Budget: budget}},
			{ID: standardRouteID, Child: run.ChildBinding{Program: children.standard, Budget: budget}},
		},
	})
	if err != nil {
		return nil, err
	}
	sections := []workflow.Branch{
		{ID: factsSectionID, Child: run.ChildBinding{Program: children.facts, Budget: budget}},
		{ID: risksSectionID, Child: run.ChildBinding{Program: children.risks, Budget: budget}},
	}
	section, err := workflow.Fork(workflow.ForkConfig[routedState, sectionContent, findingBundle]{
		ID: "section", Branches: sections, MaxConcurrency: sectionMaxConcurrency,
		Reduce: func(state routedState, contents []sectionContent) (findingBundle, error) {
			bundle := findingBundle{Normalized: state.Normalized, Summary: state.Summary, Route: state.Route}
			for index, content := range contents {
				bundle.Findings = append(bundle.Findings, finding{Section: sections[index].ID, Content: content.Content})
			}
			return bundle, nil
		},
	})
	if err != nil {
		return nil, err
	}
	vote, err := workflow.Fork(workflow.ForkConfig[findingBundle, ballot, patternReport]{
		ID: "vote",
		Branches: []workflow.Branch{
			{ID: approveFirstBallotID, Child: run.ChildBinding{Program: children.approveFirst, Budget: budget}},
			{ID: rejectFirstBallotID, Child: run.ChildBinding{Program: children.rejectFirst, Budget: budget}},
			{ID: rejectSecondBallotID, Child: run.ChildBinding{Program: children.rejectSecond, Budget: budget}},
			{ID: approveSecondBallotID, Child: run.ChildBinding{Program: children.approveSecond, Budget: budget}},
		},
		MaxConcurrency: voteMaxConcurrency,
		Reduce:         findingBundle.tally,
	})
	if err != nil {
		return nil, err
	}
	return []workflow.Stage{normalize, summarize, route, section, vote}, nil
}

func (p patternRequest) normalized() (chainState, error) {
	text := strings.ToUpper(strings.TrimSpace(p.Text))
	if text == "" {
		return chainState{}, errors.New("request text must not be empty")
	}
	return chainState{Normalized: text, Urgent: p.Urgent}, nil
}

func (c chainState) summarized() (chainState, error) {
	if c.Normalized == "" || c.Summary != "" {
		return chainState{}, errors.New("summarizer received an invalid chain state")
	}
	c.Summary = "summary: " + c.Normalized
	return c, nil
}

func (c chainState) route() (string, error) {
	if c.Normalized == "" || c.Summary == "" {
		return "", errors.New("router received an incomplete chain state")
	}
	if c.Urgent {
		return urgentRouteID, nil
	}
	return standardRouteID, nil
}

func newPatternRoot(build run.Build, stages []workflow.Stage) (run.Program[run.Payload, run.Payload], error) {
	return workflow.Compile[run.Payload, run.Payload](build, workflow.Config{
		Name: "example.workflow_patterns", Description: "Chain, route, section, and vote through exact managed child Processes.", Revision: "patterns-v1", Stages: stages,
	})
}

func routeProgram(build run.Build, route string) (run.Program[run.Payload, run.Payload], error) {
	if route != urgentRouteID && route != standardRouteID {
		return run.Program[run.Payload, run.Payload]{}, errors.New("route must be urgent or standard")
	}
	return transformProgram(build,
		"example.workflow_patterns.route_"+route,
		"Apply the selected "+route+" route.",
		struct {
			Route string `json:"route"`
		}{Route: route},
		func(state chainState) (routedState, error) {
			if state.Normalized == "" || state.Summary == "" {
				return routedState{}, errors.New("route worker received an incomplete chain state")
			}
			return routedState{Normalized: state.Normalized, Summary: state.Summary, Route: route}, nil
		},
	)
}

func findingProgram(build run.Build, section string) (run.Program[run.Payload, run.Payload], error) {
	if section != factsSectionID && section != risksSectionID {
		return run.Program[run.Payload, run.Payload]{}, errors.New("section must be facts or risks")
	}
	return transformProgram(build,
		"example.workflow_patterns.section_"+section,
		"Produce the "+section+" parallel section.",
		struct {
			Section string `json:"section"`
		}{Section: section},
		func(state routedState) (sectionContent, error) {
			if state.Route == "" || state.Summary == "" {
				return sectionContent{}, errors.New("section worker received incomplete routed state")
			}
			return sectionContent{Content: section + " for " + state.Summary}, nil
		},
	)
}

func ballotProgram(build run.Build, name string, choice ballotChoice) (run.Program[run.Payload, run.Payload], error) {
	if !choice.valid() {
		return run.Program[run.Payload, run.Payload]{}, errors.New("ballot choice must be approve or reject")
	}
	return transformProgram(build,
		"example.workflow_patterns.vote_"+name,
		"Return one deterministic "+string(choice)+" ballot.",
		ballot{Choice: choice},
		func(bundle findingBundle) (ballot, error) {
			for _, finding := range bundle.Findings {
				if finding.Content == "" {
					return ballot{}, errors.New("voter requires every parallel section")
				}
			}
			return ballot{Choice: choice}, nil
		},
	)
}

func (f findingBundle) tally(ballots []ballot) (patternReport, error) {
	if len(ballots) == 0 {
		return patternReport{}, errors.New("parallel vote returned no ballots")
	}
	counts := make(map[ballotChoice]int)
	for index, ballot := range ballots {
		if !ballot.Choice.valid() {
			return patternReport{}, fmt.Errorf("ballot %d has invalid choice", index)
		}
		counts[ballot.Choice]++
	}
	var winner ballotChoice
	winnerVotes := 0
	for _, ballot := range ballots {
		if counts[ballot.Choice] > winnerVotes {
			winner = ballot.Choice
			winnerVotes = counts[ballot.Choice]
		}
	}
	sections := make([]string, len(f.Findings))
	for index, finding := range f.Findings {
		sections[index] = finding.Section
	}
	return patternReport{
		Normalized: f.Normalized, Summary: f.Summary, Route: f.Route,
		Sections: sections, Decision: winner,
		DecisionVotes: winnerVotes, TotalVotes: len(ballots),
	}, nil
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
