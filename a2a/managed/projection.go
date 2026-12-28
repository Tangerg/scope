package managed

import (
	"encoding/json"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/a2a"
	"github.com/Tangerg/scope/agent/run"
)

// Keys in the metadata of a task.
const (
	// PendingKey holds the open questions of the run, each with its wait, the
	// JSON Schema of the answer, and the maximum size of the answer.
	PendingKey    = "scope.pending"
	ProgramKey    = "scope.program"
	RootKey       = "scope.root_id"
	RootStatusKey = "scope.root_status"
	// TerminationKey holds the cause of the termination and is absent until
	// then.
	TerminationKey = "scope.termination"
)

const (
	resultArtifactID              = "result"
	questionMessageIdentityDomain = "a2a.wait.question"
	absentQuestionJSON            = "null"
	unrestrictedAnswerSchemaJSON  = "true"
)

type pendingQuestion struct {
	Wait           string          `json:"wait"`
	Question       json.RawMessage `json:"question"`
	AnswerSchema   json.RawMessage `json:"answer_schema"`
	MaxAnswerBytes int             `json:"max_answer_bytes"`
}

func newPendingQuestion(owner run.ProcessID, wait run.Wait) pendingQuestion {
	question := pendingQuestion{
		Wait:     wait.Key.ID(owner).String(),
		Question: wait.Question.JSON(), AnswerSchema: wait.AnswerSchema.JSON(), MaxAnswerBytes: wait.MaxAnswerBytes,
	}
	if !wait.Question.Valid() {
		question.Question = json.RawMessage(absentQuestionJSON)
	}
	if !wait.AnswerSchema.Valid() {
		question.AnswerSchema = json.RawMessage(unrestrictedAnswerSchemaJSON)
	}
	return question
}

func (p pendingQuestion) message(task *sdka2a.Task, content contentPolicy) (*sdka2a.Message, error) {
	id, err := identityDigest(questionMessageIdentityDomain, p.Wait)
	if err != nil {
		return nil, err
	}
	return &sdka2a.Message{
		ID: id, Role: sdka2a.MessageRoleAgent, TaskID: task.ID, ContextID: task.ContextID,
		Parts:    []*sdka2a.Part{content.part(p.Question)},
		Metadata: map[string]any{a2a.WaitMetadataKey: p.Wait, a2a.AnswerSchemaMetadataKey: string(p.AnswerSchema)},
	}, nil
}

func projectTask(k taskKey, head run.TreeInspection, content contentPolicy) (*sdka2a.Task, error) {
	root, found := head.Process(head.Root)
	if !found {
		return nil, sdka2a.ErrInternalError
	}
	task := &sdka2a.Task{ID: k.id, ContextID: k.context, Status: sdka2a.TaskStatus{State: sdka2a.TaskStateWorking}, Metadata: map[string]any{
		RootKey: head.Root.String(), ProgramKey: root.Program.String(), RootStatusKey: root.Status.String(),
	}}
	if root.Termination.Valid() {
		switch root.Termination.Status() {
		case run.StatusCompleted:
			task.Status.State = sdka2a.TaskStateCompleted
			if payload, ok := root.Termination.Output(); ok {
				task.Artifacts = []*sdka2a.Artifact{{ID: resultArtifactID, Parts: []*sdka2a.Part{content.part(payload.JSON())}}}
			}
		case run.StatusCanceled, run.StatusKilled:
			task.Status.State = sdka2a.TaskStateCanceled
		default:
			task.Status.State = sdka2a.TaskStateFailed
		}
		task.Metadata[TerminationKey] = root.Termination.Cause().String()
		return task, nil
	}
	var questions []pendingQuestion
	for _, process := range head.Processes {
		for _, wait := range process.Waits {
			questions = append(questions, newPendingQuestion(process.ID, wait))
		}
	}
	if len(questions) > 0 {
		message, err := questions[0].message(task, content)
		if err != nil {
			return nil, err
		}
		task.Metadata[PendingKey] = questions
		task.Status.State = sdka2a.TaskStateInputRequired
		task.Status.Message = message
	}
	return task, nil
}
