package managed

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/Tangerg/scope/a2a"
	"github.com/Tangerg/scope/agent/run"
)

const cancellationReason = "A2A cancellation requested"

var ErrInvalidConfig = errors.New("a2a/managed: invalid configuration")

type Config struct {
	Runtime *run.Runtime
	// Program executes new tasks. [run.Program.Erase] converts a typed program,
	// whose schemas still apply.
	Program run.Program[run.Payload, run.Payload]
	// Card describes the agent. Its input and output modes can be
	// [a2a.MediaTypePlainText] and [a2a.MediaTypeJSON], and a skill must have
	// the same modes. Without input modes it accepts both, and without output
	// modes it writes JSON. If plain text is an output mode, a string is
	// written as text. A client must accept all output modes.
	Card *sdka2a.AgentCard
	// Authority authenticates the caller and returns a stable name for the
	// authority that it acts under. A task is visible only under the authority
	// that started it. The tenant comes from the client and is not verified.
	Authority func(ctx context.Context, tenant string) (string, error)
	// Service names this endpoint. Endpoints with different names do not share
	// tasks, even if they share a store.
	Service string
	// MaxRequestBytes is that of [a2a.ServerConfig].
	MaxRequestBytes int64
}

type handler struct {
	runtime   *run.Runtime
	program   run.Program[run.Payload, run.Payload]
	authority func(context.Context, string) (string, error)
	service   string
	streaming bool
	content   contentPolicy
}

var _ a2asrv.RequestHandler = (*handler)(nil)

// NewHTTPHandler returns the handler of an A2A endpoint. It serves a copy of
// the card with [a2a.ExternalWaitExtension] added.
func NewHTTPHandler(config Config) (http.Handler, error) {
	if config.Card == nil || config.Runtime == nil || !config.Program.Valid() || config.Authority == nil || strings.TrimSpace(config.Service) == "" || !utf8.ValidString(config.Service) {
		return nil, fmt.Errorf("%w: runtime, program, card, service and authority are required", ErrInvalidConfig)
	}
	card := *config.Card
	card.Capabilities.Extensions = slices.Clone(card.Capabilities.Extensions)
	for _, extension := range card.Capabilities.Extensions {
		if extension.Required {
			return nil, fmt.Errorf("%w: managed handler cannot claim arbitrary required extensions", a2a.ErrInvalidCard)
		}
		if extension.URI == a2a.ExternalWaitExtension {
			return nil, fmt.Errorf("%w: external-wait capability is supplied by the binding", a2a.ErrInvalidCard)
		}
	}
	card.Capabilities.Extensions = append(card.Capabilities.Extensions, sdka2a.AgentExtension{URI: a2a.ExternalWaitExtension, Description: "Select a pending wait by " + a2a.WaitMetadataKey + " and answer its declared schema."})
	content, err := newContentPolicy(card)
	if err != nil {
		return nil, err
	}
	card.DefaultInputModes = slices.Clone(content.inputs)
	card.DefaultOutputModes = slices.Clone(content.outputs)
	h := &handler{runtime: config.Runtime, program: config.Program, authority: config.Authority, service: config.Service, streaming: card.Capabilities.Streaming, content: content}
	return a2a.NewProtocolHTTPHandler(a2a.ProtocolServerConfig{Card: &card, Handler: h, MaxRequestBytes: config.MaxRequestBytes})
}

func (h *handler) scope(ctx context.Context, tenant string) (string, error) {
	authority, err := h.authority(ctx, tenant)
	if err != nil || strings.TrimSpace(authority) == "" {
		return "", sdka2a.ErrTaskNotFound
	}
	key, err := identityDigest(h.service, authority)
	if err != nil {
		return "", sdka2a.ErrTaskNotFound
	}
	return authorityScopePrefix + key, nil
}

func (h *handler) resolveTaskKey(ctx context.Context, tenant string, id sdka2a.TaskID) (taskKey, error) {
	scope, err := h.scope(ctx, tenant)
	if err != nil {
		return taskKey{}, err
	}
	return parseTaskKey(scope, id)
}

func (h *handler) load(ctx context.Context, k taskKey) (run.TreeInspection, error) {
	head, err := h.runtime.Inspect(ctx, k.start.Root())
	if err != nil {
		return run.TreeInspection{}, taskReadError(err)
	}
	return head, nil
}

func taskReadError(err error) error {
	switch {
	case errors.Is(err, run.ErrTreeNotFound):
		return sdka2a.ErrTaskNotFound
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		return sdka2a.ErrInternalError
	}
}

func (h *handler) admit(ctx context.Context, request *sdka2a.SendMessageRequest) (taskKey, error) {
	if request == nil || request.Message == nil {
		return taskKey{}, sdka2a.ErrInvalidParams
	}
	scope, err := h.scope(ctx, request.Tenant)
	if err != nil {
		return taskKey{}, err
	}
	key, err := taskKeyFromMessage(scope, request.Message)
	if err != nil {
		return taskKey{}, err
	}
	payload, err := h.content.prepare(request)
	if err != nil {
		return taskKey{}, err
	}
	if request.Message.TaskID == "" {
		if _, present := request.Message.Metadata[a2a.WaitMetadataKey]; present {
			return taskKey{}, sdka2a.ErrInvalidParams
		}
		return key, h.startTask(ctx, key, payload)
	}
	return key, h.answerWait(ctx, key, request.Message.Metadata[a2a.WaitMetadataKey], payload)
}

func (h *handler) startTask(ctx context.Context, key taskKey, payload run.Payload) error {
	_, err := h.runtime.Start(ctx, h.program, run.StartRequest[run.Payload]{ID: key.start, Input: payload})
	if err == nil {
		return nil
	}
	if _, conflict := errors.AsType[*run.StartConflictError](err); conflict {
		return sdka2a.NewError(sdka2a.ErrInvalidRequest, "message identity already accepted a different input")
	}
	if errors.Is(err, run.ErrInvalidPayload) {
		return sdka2a.ErrInvalidParams
	}
	return sdka2a.NewError(sdka2a.ErrInternalError, "initial acceptance is unconfirmed; retry the same message and context IDs")
}

func (h *handler) answerWait(ctx context.Context, key taskKey, named any, payload run.Payload) error {
	name, _ := named.(string)
	wait, err := run.ParseWaitID(name)
	if err != nil {
		return sdka2a.ErrInvalidParams
	}
	if err = h.runtime.Process(key.start.Root()).Answer(ctx, wait, payload); err != nil {
		return answerFailure(err)
	}
	return nil
}

func answerFailure(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, run.ErrTreeNotFound):
		return sdka2a.ErrTaskNotFound
	case errors.Is(err, run.ErrSignalConflict), errors.Is(err, run.ErrSignalRejected), errors.Is(err, run.ErrWaitNotPending),
		errors.Is(err, run.ErrInvalidPayload), errors.Is(err, run.ErrProcessNotFound):
		return sdka2a.NewError(sdka2a.ErrInvalidRequest, "answer does not match the external wait")
	case errors.Is(err, run.ErrProcessFinished):
		return sdka2a.ErrUnsupportedOperation
	default:
		return sdka2a.NewError(sdka2a.ErrInternalError, "answer was not acknowledged; retry the same wait and answer")
	}
}

func (h *handler) GetTask(ctx context.Context, p *sdka2a.GetTaskRequest) (*sdka2a.Task, error) {
	if p == nil {
		return nil, sdka2a.ErrInvalidParams
	}
	if err := validateHistoryLength(p.HistoryLength); err != nil {
		return nil, err
	}
	k, err := h.resolveTaskKey(ctx, p.Tenant, p.ID)
	if err != nil {
		return nil, err
	}
	head, err := h.load(ctx, k)
	if err != nil {
		return nil, err
	}
	return projectTask(k, head, h.content)
}

func (h *handler) CancelTask(ctx context.Context, p *sdka2a.CancelTaskRequest) (*sdka2a.Task, error) {
	if p == nil {
		return nil, sdka2a.ErrInvalidParams
	}
	k, err := h.resolveTaskKey(ctx, p.Tenant, p.ID)
	if err != nil {
		return nil, err
	}
	head, err := h.load(ctx, k)
	if err != nil {
		return nil, err
	}
	err = h.runtime.Process(head.Root).Cancel(ctx, run.Cancellation{Target: head.Root, Reason: cancellationReason})
	if errors.Is(err, run.ErrProcessFinished) {
		return nil, sdka2a.ErrTaskNotCancelable
	}
	if err != nil {
		return nil, sdka2a.NewError(sdka2a.ErrInternalError, "cancellation was not acknowledged; read the task status")
	}
	head, err = h.load(ctx, k)
	if err != nil {
		return nil, err
	}
	return projectTask(k, head, h.content)
}

func (h *handler) SendMessage(ctx context.Context, p *sdka2a.SendMessageRequest) (sdka2a.SendMessageResult, error) {
	k, err := h.admit(ctx, p)
	if err != nil {
		return nil, err
	}
	if p.Config != nil && p.Config.ReturnImmediately {
		head, err := h.load(ctx, k)
		if err != nil {
			return nil, err
		}
		return projectTask(k, head, h.content)
	}
	for task, err := range h.views(ctx, k) {
		if err != nil {
			return nil, err
		}
		if settlesTurn(task.Status.State) {
			return task, nil
		}
	}
	return nil, sdka2a.ErrInternalError
}

func settlesTurn(s sdka2a.TaskState) bool {
	return s.Terminal() || s == sdka2a.TaskStateInputRequired
}

func (h *handler) views(ctx context.Context, k taskKey) iter.Seq2[*sdka2a.Task, error] {
	return func(yield func(*sdka2a.Task, error) bool) {
		for head, err := range h.runtime.Watch(ctx, k.start.Root()) {
			if err != nil {
				yield(nil, taskReadError(err))
				return
			}
			task, err := projectTask(k, head, h.content)
			if !yield(task, err) || err != nil || settlesTurn(task.Status.State) {
				return
			}
		}
	}
}

func (h *handler) events(ctx context.Context, k taskKey, subscribing bool) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) {
		first := true
		for t, err := range h.views(ctx, k) {
			if err != nil {
				yield(nil, err)
				return
			}
			if first {
				// A2A refuses a new subscription to an already terminal task.
				if subscribing && t.Status.State.Terminal() {
					yield(nil, sdka2a.ErrUnsupportedOperation)
					return
				}
				first = false
				if !yield(t, nil) {
					return
				}
				continue
			}
			for _, a := range t.Artifacts {
				e := sdka2a.NewArtifactEvent(t, a.Parts...)
				e.Artifact = a
				e.LastChunk = true
				if !yield(e, nil) {
					return
				}
			}
			e := sdka2a.NewStatusUpdateEvent(t, t.Status.State, t.Status.Message)
			e.Metadata = t.Metadata
			if !yield(e, nil) {
				return
			}
		}
	}
}

func (h *handler) SendStreamingMessage(ctx context.Context, p *sdka2a.SendMessageRequest) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) {
		if !h.streaming {
			yield(nil, sdka2a.ErrUnsupportedOperation)
			return
		}
		k, err := h.admit(ctx, p)
		if err != nil {
			yield(nil, err)
			return
		}
		h.events(ctx, k, false)(yield)
	}
}

func failStream(err error) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) { yield(nil, err) }
}

func (h *handler) SubscribeToTask(ctx context.Context, p *sdka2a.SubscribeToTaskRequest) iter.Seq2[sdka2a.Event, error] {
	if !h.streaming {
		return failStream(sdka2a.ErrUnsupportedOperation)
	}
	if p == nil {
		return failStream(sdka2a.ErrInvalidParams)
	}
	k, err := h.resolveTaskKey(ctx, p.Tenant, p.ID)
	if err != nil {
		return failStream(err)
	}
	return h.events(ctx, k, true)
}

func (h *handler) ListTasks(context.Context, *sdka2a.ListTasksRequest) (*sdka2a.ListTasksResponse, error) {
	return nil, sdka2a.ErrUnsupportedOperation
}

func (h *handler) GetTaskPushConfig(context.Context, *sdka2a.GetTaskPushConfigRequest) (*sdka2a.PushConfig, error) {
	return nil, sdka2a.ErrPushNotificationNotSupported
}

func (h *handler) ListTaskPushConfigs(context.Context, *sdka2a.ListTaskPushConfigRequest) (*sdka2a.ListTaskPushConfigResponse, error) {
	return nil, sdka2a.ErrPushNotificationNotSupported
}

func (h *handler) CreateTaskPushConfig(context.Context, *sdka2a.PushConfig) (*sdka2a.PushConfig, error) {
	return nil, sdka2a.ErrPushNotificationNotSupported
}

func (h *handler) DeleteTaskPushConfig(context.Context, *sdka2a.DeleteTaskPushConfigRequest) error {
	return sdka2a.ErrPushNotificationNotSupported
}

func (h *handler) GetExtendedAgentCard(context.Context, *sdka2a.GetExtendedAgentCardRequest) (*sdka2a.AgentCard, error) {
	return nil, sdka2a.ErrUnsupportedOperation
}
