package session_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestChatSummarizerRecordsUsageWithoutReadingBeyondItsLimit(t *testing.T) {
	temporary := errors.New("lost model transport")
	var calls int
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		calls++
		if len(request.Messages) != 2 || !strings.Contains(request.Messages[1].Text(), "metric units") {
			t.Errorf("summarizer lost the original message: %v", request.Messages)
		}
		switch calls {
		case 1:
			return &chat.Response{Output: &chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart("Use metric units."))), FinishReason: chat.FinishReasonStop}, Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 11}}}, nil
		case 2:
			return nil, temporary
		case 3:
			return nil, nil
		default:
			return &chat.Response{Output: &chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart("Use metr"))), FinishReason: chat.FinishReasonLength}}, nil
		}
	})
	var receipts []metering.Receipt
	ctx := metering.NewRecorder(func(receipt metering.Receipt) error { receipts = append(receipts, receipt); return nil }).WithContext(t.Context())
	config := session.ChatSummarizerConfig{Model: model, MaxSourceBytes: 250}
	summarizer, err := session.NewChatSummarizer(config)
	if err != nil {
		t.Fatal(err)
	}
	input := []chat.Message{chat.NewUserMessage(chat.NewTextPart("Please use metric units."))}
	got, err := summarizer.Summarize(ctx, input)
	if err != nil || got != "Use metric units." || len(receipts) != 1 || receipts[0].Counts.Input != metering.Reported(11) {
		t.Fatalf("summary = %q %v, receipts=%+v", got, err, receipts)
	}
	for _, expected := range []error{temporary, chat.ErrInvalidResponse, session.ErrUnsafeCompaction} {
		if _, summarizeErr := summarizer.Summarize(ctx, input); !errors.Is(summarizeErr, expected) {
			t.Fatalf("want %v, got %v", expected, summarizeErr)
		}
	}
	config.MaxSourceBytes = 1
	summarizer, err = session.NewChatSummarizer(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, limitErr := summarizer.Summarize(ctx, input); !errors.Is(limitErr, chat.ErrContextLimit) || calls != 4 {
		t.Fatalf("limited source caused model I/O: calls=%d err=%v", calls, limitErr)
	}
	if _, configErr := session.NewChatSummarizer(session.ChatSummarizerConfig{}); configErr == nil {
		t.Fatal("accepted missing summarizer")
	}
	config.Options.Model = " invalid"
	if _, configErr := session.NewChatSummarizer(config); configErr == nil {
		t.Fatal("accepted invalid model options")
	}
}

func TestRecallToolUsesHostConversationAndClosesWithIt(t *testing.T) {
	store := new(inmemory.Store)
	batch, err := session.NewBatch("selected", "first", chat.NewUserMessage(chat.NewTextPart("Keep metric measurements")))
	if err != nil {
		t.Fatal(err)
	}
	if _, appendErr := store.Append(t.Context(), batch); appendErr != nil {
		t.Fatal(appendErr)
	}
	recall, err := session.NewRecall(session.RecallConfig{Reader: store, Conversation: "selected", MaxScanMessages: 4, MaxMatches: 1, MaxExcerptBytes: 30})
	if err != nil {
		t.Fatal(err)
	}
	executable, err := recall.Tool()
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(executable)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: "recall_session", Arguments: `{"text":"metric"}`}, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := binding.Call(t.Context(), invocation)
	if err != nil || !strings.Contains(string(result.Output.Details), `"conversation":"selected"`) {
		t.Fatalf("recall result = %+v, %v", result, err)
	}
	if _, invalidQuery := recall.Search(t.Context(), session.RecallQuery{Text: "  "}); invalidQuery == nil {
		t.Fatal("empty query was accepted")
	}
	if checkErr := store.Clear(t.Context(), "selected"); checkErr != nil {
		t.Fatal(checkErr)
	}
	if _, queryErr := recall.Search(t.Context(), session.RecallQuery{Text: "metric"}); !errors.Is(queryErr, session.ErrConversationClosed) {
		t.Fatal(queryErr)
	}
	active, err := session.NewActiveReader(store)
	if err != nil {
		t.Fatal(err)
	}
	if messages, err := active.Read(t.Context(), "selected"); len(messages) != 0 || err != nil {
		t.Fatalf("closed active context = %v, %v", messages, err)
	}
}

func TestCompletionValidationPreservesFullToolExchanges(t *testing.T) {
	call := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "id", Name: "lookup"}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "id", Name: "lookup", Output: tool.NewTextOutput("Found")})
	final := chat.NewAssistantMessage(chat.NewTextPart("Finished"))
	base := session.TurnCompletion{RunRef: "run"}
	base.Messages = []chat.Message{call, result, final}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, messages := range [][]chat.Message{{call}, {result}, {call, final}, {call, chat.NewToolMessage(chat.ToolResult{ID: "wrong", Name: "lookup"})}} {
		base.Messages = messages
		if err := base.Validate(); err == nil {
			t.Fatalf("invalid exchanges admitted: %+v", messages)
		}
	}
}

func TestCompletionMatchesOnlyTheIssuingExchange(t *testing.T) {
	callA := chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"})
	callB := chat.NewToolCallPart(chat.ToolCall{ID: "b", Name: "search"})
	issue := chat.NewAssistantMessage(callA, callB)
	a := chat.ToolResult{ID: "a", Name: "read"}
	b := chat.ToolResult{ID: "b", Name: "search", IsError: true, Output: tool.NewTextOutput("failed")}
	first, second := chat.NewToolMessage(a), chat.NewToolMessage(b)
	for _, messages := range [][]chat.Message{
		{issue, chat.NewToolMessage(b, a)},
		{issue, second, first},
		{issue, second, first, issue, first, second},
	} {
		completion := session.TurnCompletion{RunRef: "run", Messages: messages}
		if err := completion.Validate(); err != nil {
			t.Errorf("complete results rejected: %v", err)
		}
	}
	for _, messages := range [][]chat.Message{
		{issue, first, first},
		{issue, second, issue, first},
		{issue, first, chat.NewAssistantMessage(chat.NewTextPart("skipped")), second},
	} {
		completion := session.TurnCompletion{RunRef: "run", Messages: messages}
		if err := completion.Validate(); !errors.Is(err, chat.ErrContextReplay) {
			t.Errorf("invalid exchange returned %v", err)
		}
	}
}

type rangeProbe func(context.Context, session.ConversationID, session.Range) (session.Page, error)

func (r rangeProbe) ReadRange(ctx context.Context, id session.ConversationID, query session.Range) (session.Page, error) {
	return r(ctx, id, query)
}

func TestRecallValidatesPagesAndStopsAtTheFirstObservedHead(t *testing.T) {
	one := chat.NewUserMessage(chat.NewTextPart("No match in this message"))
	two := chat.NewUserMessage(chat.NewTextPart("Original"))
	newer := chat.NewUserMessage(chat.NewTextPart("Query in newer message"))
	for _, trial := range []struct {
		page session.Page
		want error
	}{
		{session.Page{Messages: []chat.Message{one}, Head: 1}, nil},
		{session.Page{}, nil},
		{session.Page{Head: 2}, session.ErrInvalidRange},
		{session.Page{Messages: []chat.Message{one, two}, Head: 1}, session.ErrInvalidRange},
	} {
		recall, err := session.NewRecall(session.RecallConfig{Conversation: "scope", MaxScanMessages: 4, MaxMatches: 2, MaxExcerptBytes: 20,
			Reader: rangeProbe(func(_ context.Context, id session.ConversationID, query session.Range) (session.Page, error) {
				if id != "scope" || query.After != 0 {
					t.Fatalf("recall changed the slice or scope: %q, %v", id, query)
				}
				return trial.page, nil
			}),
		})
		if err != nil {
			t.Fatal(err)
		}
		if result, searchErr := recall.Search(t.Context(), session.RecallQuery{Text: "query"}); !errors.Is(searchErr, trial.want) || len(result.Matches) != 0 {
			t.Fatalf("recall page = %+v, %v", result, searchErr)
		}
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, cancelErr := recall.Search(canceled, session.RecallQuery{Text: "query"}); !errors.Is(cancelErr, context.Canceled) {
			t.Fatal(cancelErr)
		}
	}
	config := session.RecallConfig{Conversation: "scope", MaxScanMessages: 3, MaxMatches: 2, MaxExcerptBytes: 20}
	if _, err := session.NewRecall(config); err == nil {
		t.Fatal("missing reader accepted")
	}
	config.Reader = rangeProbe(func(_ context.Context, _ session.ConversationID, query session.Range) (session.Page, error) {
		if query.After == 0 {
			return session.Page{Messages: []chat.Message{one}, Head: 2}, nil
		}
		if query.Limit != 1 {
			t.Fatalf("requested messages beyond the observed head: %+v", query)
		}
		return session.Page{Messages: []chat.Message{two}, Head: 3}, nil
	})
	recall, err := session.NewRecall(config)
	if err != nil {
		t.Fatal(err)
	}
	if page, searchErr := recall.Search(t.Context(), session.RecallQuery{Text: "query"}); searchErr != nil || page.Next != 2 || page.Head != 2 || len(page.Matches) != 0 {
		t.Fatalf("moving raw head leaked into recall page: %+v, %v", page, searchErr)
	}
	for _, second := range []session.Page{{Head: 3}, {Messages: []chat.Message{newer}, Head: 2}} {
		config.Reader = rangeProbe(func(_ context.Context, _ session.ConversationID, query session.Range) (session.Page, error) {
			if query.After == 0 {
				return session.Page{Messages: []chat.Message{one}, Head: 3}, nil
			}
			return second, nil
		})
		config.MaxMatches = 1
		recall, err = session.NewRecall(config)
		if err != nil {
			t.Fatal(err)
		}
		if _, searchErr := recall.Search(t.Context(), session.RecallQuery{Text: "query"}); !errors.Is(searchErr, session.ErrInvalidRange) {
			t.Errorf("reader failed to deliver the original prefix: %+v, %v", second, searchErr)
		}
	}
}

func TestCompactorRejectsUnsafeTurnBoundaryAndPreservesViewOnFailure(t *testing.T) {
	store := new(inmemory.Store)
	if _, err := session.NewActiveReader(nil); !errors.Is(err, session.ErrNilReader) {
		t.Fatal(err)
	}
	var zero session.ActiveReader
	if _, err := zero.Read(t.Context(), "c"); !errors.Is(err, session.ErrNilReader) {
		t.Fatal(err)
	}
	batch, err := session.NewBatch("c", "raw", chat.NewUserMessage(chat.NewTextPart("Early constraint")),
		chat.NewAssistantMessage(chat.NewTextPart("Saved")), chat.NewUserMessage(chat.NewTextPart("Latest")))
	if err != nil {
		t.Fatal(err)
	}
	if _, appendErr := store.Append(t.Context(), batch); appendErr != nil {
		t.Fatal(appendErr)
	}
	summary, err := session.NewSummary(1, "Valid summary")
	if err != nil {
		t.Fatal(err)
	}
	if compactErr := store.Compact(t.Context(), "c", session.ViewRevision{Head: 3}, summary); !errors.Is(compactErr, session.ErrUnsafeCompaction) {
		t.Fatalf("compacted through assistant turn: %v", compactErr)
	}
	sporadic := errors.New("summary provider error")
	compactor, err := session.NewCompactor(session.CompactorConfig{Store: store, KeepTurns: 1, Summarizer: session.SummarizerFunc(func(context.Context, []chat.Message) (string, error) { return "unused answer", sporadic })})
	if err != nil {
		t.Fatal(err)
	}
	if compacted, compactErr := compactor.Compact(t.Context(), "c"); compacted || !errors.Is(compactErr, sporadic) {
		t.Fatalf("failed summary amended context: %t, %v", compacted, compactErr)
	}
	active, err := store.View(t.Context(), "c")
	if err != nil || active.Revision().Head != 3 || active.Revision().Covered != 0 || active.Summary.Text() != "" {
		t.Fatalf("committed view changed: %+v, %v", active, err)
	}
}

func TestAcceptTurnOwnsTheSelectedInput(t *testing.T) {
	config := session.TurnConfig{RunRef: "run", Binding: "program",
		System: []chat.Message{chat.NewSystemMessage("policy")}, User: chat.NewUserMessage(chat.NewTextPart("question")),
		Options: chat.Options{Temperature: new(0.5), Stop: []string{"done"}},
	}
	request, err := session.NewTurnIntent(config)
	if err != nil {
		t.Fatal(err)
	}
	view := session.ContextView{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("history"))}}
	turn, err := session.AcceptTurn(request, view)
	if err != nil {
		t.Fatal(err)
	}
	config.System[0].Parts[0].Text = "new policy"
	config.User.Parts[0].Text = "another user"
	*config.Options.Temperature = 1
	config.Options.Stop[0] = "past"
	view.Messages[0].Parts[0].Text = "different history"
	copyOfTurn := turn.Clone()
	copyOfTurn.History[0].Parts[0].Text = "different copy"
	exposed := copyOfTurn.Intent.Config()
	exposed.User.Parts[0].Text = "different question"
	exposed.Options.Stop[0] = "different stop"
	*turn.Input().Options.Temperature = 2
	input := turn.Input()
	if len(input.Messages) != 3 || input.Messages[0].Text() != "policy" || input.Messages[1].Text() != "history" || input.Messages[2].Text() != "question" {
		t.Fatalf("accepted input changed: %v", input.Messages)
	}
	if *input.Options.Temperature != 0.5 || input.Options.Stop[0] != "done" {
		t.Fatalf("accepted options changed: %+v", input.Options)
	}
	for _, tc := range []struct {
		message chat.Message
		want    error
	}{
		{chat.NewSystemMessage("another policy"), session.ErrSystemMessage},
		{chat.NewToolMessage(chat.ToolResult{ID: "missing", Name: "read"}), chat.ErrContextReplay},
		{chat.Message{}, chat.ErrInvalidRequest},
	} {
		view.Messages[0] = tc.message
		if _, err = session.AcceptTurn(request, view); !errors.Is(err, tc.want) {
			t.Fatalf("history %v: %v", tc.message, err)
		}
	}
}

func TestAcceptTurnRejectsInconsistentSummaryBoundaries(t *testing.T) {
	intent, err := session.NewTurnIntent(session.TurnConfig{Binding: "chat", RunRef: "run", User: chat.NewUserMessage(chat.NewTextPart("next"))})
	if err != nil {
		t.Fatal(err)
	}
	for _, trial := range []struct {
		covered session.Cursor
		text    string
	}{
		{0, "unexpected summary"}, {1, " "}, {2, ""}, {1, "\xff"}, {1, strings.Repeat("x", (64<<10)+1)},
	} {
		if _, err = session.NewSummary(trial.covered, trial.text); !errors.Is(err, session.ErrUnsafeCompaction) {
			t.Fatalf("admitted %d messages with %d byte summary: %v", trial.covered, len(trial.text), err)
		}
	}
	summary, err := session.NewSummary(1, "prior")
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []session.ContextView{
		{Summary: summary},
		{Summary: summary, Messages: []chat.Message{chat.NewAssistantMessage(chat.NewTextPart("answer"))}},
	} {
		if _, acceptErr := session.AcceptTurn(intent, view); !errors.Is(acceptErr, session.ErrUnsafeCompaction) {
			t.Errorf("accepted view %+v: %v", view, acceptErr)
		}
	}
}

func TestSummaryKeepsUsageAfterContradictoryFailure(t *testing.T) {
	failure := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("declined after output")}
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		observed := response(chat.NewAssistantMessage(chat.NewTextPart("completed")))
		observed.Metadata = &chat.ResponseMetadata{Usage: &chat.Usage{OutputTokens: 7}}
		return observed, failure
	})
	summarizer, err := session.NewChatSummarizer(session.ChatSummarizerConfig{Model: model, MaxSourceBytes: 2048})
	if err != nil {
		t.Fatal(err)
	}
	var receipts []metering.Receipt
	ctx := metering.NewRecorder(func(receipt metering.Receipt) error {
		receipts = append(receipts, receipt)
		return nil
	}).WithContext(t.Context())
	summary, err := summarizer.Summarize(ctx, []chat.Message{chat.NewUserMessage(chat.NewTextPart("question"))})
	if summary != "" || !errors.Is(err, failure) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
		t.Fatalf("summary: %q, %v", summary, err)
	}
	if len(receipts) != 1 || receipts[0].Source != metering.Summary || receipts[0].Counts.Output != metering.Reported(7) {
		t.Fatalf("summary usage: %+v", receipts)
	}
}

func TestRecallRejectsHeadRegressionAfterGrowth(t *testing.T) {
	heads := []session.Cursor{3, 5, 4}
	reader := rangeProbe(func(_ context.Context, _ session.ConversationID, query session.Range) (session.Page, error) {
		return session.Page{
			Head:     heads[query.After],
			Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("match"))},
		}, nil
	})
	recall, err := session.NewRecall(session.RecallConfig{Conversation: "c", Reader: reader, MaxScanMessages: 3, MaxMatches: 3, MaxExcerptBytes: 24})
	if err != nil {
		t.Fatal(err)
	}
	if result, searchErr := recall.Search(t.Context(), session.RecallQuery{Text: "match"}); !errors.Is(searchErr, session.ErrInvalidRange) || len(result.Matches) != 0 {
		t.Fatalf("regressing page returned partial results: %+v, %v", result, searchErr)
	}
}

func TestPageAdvancesOnlyByDeliveredMessages(t *testing.T) {
	const last = ^session.Cursor(0)
	window := session.Range{After: last - 2, Limit: session.MaxPageMessages}
	message := chat.NewUserMessage(chat.NewTextPart("retained"))
	page := session.Page{Head: last, Messages: []chat.Message{message}}
	if end, err := window.End(last); err != nil || end != last {
		t.Fatalf("bounded end = %d, %v", end, err)
	}
	if next, err := page.Next(window); err != nil || next != last-1 {
		t.Fatalf("short page = %d, %v", next, err)
	}
	page.Messages = append(page.Messages, message)
	if next, err := page.Next(window); err != nil || next != last {
		t.Fatalf("last page = %d, %v", next, err)
	}
	window.Limit = 1
	if _, err := page.Next(window); !errors.Is(err, session.ErrInvalidRange) {
		t.Fatalf("accepted more than requested: %v", err)
	}
	window.After = last
	if _, err := page.Next(window); !errors.Is(err, session.ErrInvalidRange) {
		t.Fatalf("accepted cursor overflow: %v", err)
	}
}

type fixedContext struct {
	view session.ContextView
}

func (f fixedContext) View(context.Context, session.ConversationID) (session.ContextView, error) {
	return f.view, nil
}
func (f fixedContext) Compact(context.Context, session.ConversationID, session.ViewRevision, session.Summary) error {
	return errors.New("unexpected compaction")
}

func TestContextConsumersRejectInvalidBoundariesBeforeSummarization(t *testing.T) {
	summary, err := session.NewSummary(1, "earlier conversation")
	if err != nil {
		t.Fatal(err)
	}
	store := fixedContext{view: session.ContextView{Summary: summary, Messages: []chat.Message{
		chat.NewAssistantMessage(chat.NewTextPart("answer")), chat.NewUserMessage(chat.NewTextPart("next")),
	}}}
	reader, err := session.NewActiveReader(store)
	if err != nil {
		t.Fatal(err)
	}
	if messages, readErr := reader.Read(t.Context(), "c"); !errors.Is(readErr, session.ErrUnsafeCompaction) || messages != nil {
		t.Fatalf("invalid active history = %+v, %v", messages, readErr)
	}
	compactor, err := session.NewCompactor(session.CompactorConfig{
		Store: store, KeepTurns: 1, Summarizer: session.SummarizerFunc(func(context.Context, []chat.Message) (string, error) {
			t.Fatal("summarizer received a split turn")
			return "", nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if changed, compactErr := compactor.Compact(t.Context(), "c"); changed || !errors.Is(compactErr, session.ErrUnsafeCompaction) {
		t.Fatalf("compacted incomplete turn = %v, %v", changed, compactErr)
	}
}

func TestRecallResumesAtTheFirstUnreadMessage(t *testing.T) {
	store := new(inmemory.Store)
	match := chat.NewUserMessage(chat.NewTextPart("needle"))
	skip := chat.NewUserMessage(chat.NewTextPart("other"))
	batch, err := session.NewBatch("c", "first", skip, match, match, skip)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Append(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	recall, err := session.NewRecall(session.RecallConfig{Reader: store, Conversation: "c", MaxScanMessages: 4, MaxMatches: 1, MaxExcerptBytes: 20})
	if err != nil {
		t.Fatal(err)
	}
	query := session.RecallQuery{Text: "needle"}
	for _, want := range []session.Cursor{2, 3, 4} {
		result, searchErr := recall.Search(t.Context(), query)
		if searchErr != nil || result.Head != 4 || result.Next != want {
			t.Fatalf("after %d: %+v, %v", query.After, result, searchErr)
		}
		if want < 4 && (len(result.Matches) != 1 || result.Matches[0].Position != want) || want == 4 && len(result.Matches) != 0 {
			t.Fatalf("matches at %d: %+v", want, result.Matches)
		}
		query.After = result.Next
	}
}
