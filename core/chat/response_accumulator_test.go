package chat_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	corecontent "github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
)

func TestResponseAccumulatorPromotesTerminalStream(t *testing.T) {
	chunks := []*chat.ResponseDelta{
		{
			Parts:    []chat.PartDelta{chat.NewReasoningDelta("step ", []byte("state-"))},
			Metadata: &chat.ResponseMetadata{ID: "response-1", Model: "model-initial"},
		},
		{Parts: []chat.PartDelta{
			chat.NewReasoningDelta("one", []byte("final")),
			at(1, chat.NewTextDelta("hel")),
			at(2, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-1", Name: "search", Arguments: `{"q":"`})),
		}},
		{
			Parts: []chat.PartDelta{
				at(2, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-1", Name: "search", Arguments: `scope"}`})),
				at(1, chat.NewTextDelta("lo")),
			},
			FinishReason: chat.FinishReasonToolCalls,
			Metadata:     &chat.ResponseMetadata{Model: "model-final", Usage: &chat.Usage{InputTokens: 12, OutputTokens: 5}},
		},
	}
	if err := chunks[0].Metadata.Extra.Set("test/value", "first"); err != nil {
		t.Fatal(err)
	}
	if err := chunks[2].Metadata.Extra.Set("test/value", "last"); err != nil {
		t.Fatal(err)
	}
	if err := chunks[2].Metadata.Extra.Set("test/finish", true); err != nil {
		t.Fatal(err)
	}

	var accumulator chat.ResponseAccumulator
	for _, chunk := range chunks {
		if err := accumulator.Add(chunk); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatalf("Response: %v", err)
	}
	if response.Metadata.ID != "response-1" || response.Metadata.Model != "model-final" {
		t.Errorf("identity = %q/%q", response.Metadata.ID, response.Metadata.Model)
	}
	wantKinds := []chat.PartKind{chat.PartReasoning, chat.PartText, chat.PartToolCall}
	if got := partKinds(response.Message); !slices.Equal(got, wantKinds) {
		t.Fatalf("part kinds = %v; want %v", got, wantKinds)
	}
	if response.Message.Parts[0].Text != "step one" || string(response.Message.Parts[0].ReasoningState) != "state-final" {
		t.Errorf("reasoning = %#v", response.Message.Parts[0])
	}
	if response.Message.Parts[1].Text != "hello" {
		t.Errorf("text interleaved with a tool call = %q", response.Message.Parts[1].Text)
	}
	call := response.Message.Parts[2].ToolCall
	if call == nil || call.ID != "call-1" || call.Name != "search" || call.Arguments != `{"q":"scope"}` {
		t.Errorf("tool call = %#v", call)
	}
	if response.FinishReason != chat.FinishReasonToolCalls {
		t.Errorf("finish = %q", response.FinishReason)
	}
	if response.Metadata.Usage.InputTokens != 12 || response.Metadata.Usage.OutputTokens != 5 {
		t.Errorf("usage = %#v", response.Metadata.Usage)
	}
	if got := decode[string](t, response.Metadata.Extra, "test/value"); got != "last" {
		t.Errorf("response metadata = %q", got)
	}
	if got := decode[bool](t, response.Metadata.Extra, "test/finish"); !got {
		t.Error("terminal response metadata was not merged")
	}
}

func TestResponseAccumulatorMergesInterleavedParallelToolCalls(t *testing.T) {
	chunks := []*chat.ResponseDelta{
		{Parts: []chat.PartDelta{
			chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-a", Name: "a", Arguments: `{"a":`}),
			at(1, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-b", Name: "b", Arguments: `{"b":`})),
		}},
		{Parts: []chat.PartDelta{
			chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-a", Name: "a", Arguments: `1}`}),
			at(1, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-b", Name: "b", Arguments: `2}`})),
		}, FinishReason: chat.FinishReasonToolCalls},
	}
	var accumulator chat.ResponseAccumulator
	for _, chunk := range chunks {
		if err := accumulator.Add(chunk); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 2 || parts[0].ToolCall.Arguments != `{"a":1}` || parts[1].ToolCall.Arguments != `{"b":2}` {
		t.Fatalf("parallel tools = %#v", parts)
	}
}

func TestResponseAccumulatorAttachesCitationsAndRefusal(t *testing.T) {
	citation := corecontent.Citation{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceURI, Value: "https://example.com/source"}, Title: "Source"}
	chunks := []*chat.ResponseDelta{
		{Parts: []chat.PartDelta{chat.NewTextDelta("claim"), chat.NewCitationDelta(citation)}},
		{Parts: []chat.PartDelta{at(1, chat.NewRefusalDelta("cannot continue"))}, FinishReason: chat.FinishReasonRefusal},
	}
	var accumulator chat.ResponseAccumulator
	for _, chunk := range chunks {
		if err := accumulator.Add(chunk); err != nil {
			t.Fatal(err)
		}
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 2 || len(parts[0].Citations) != 1 || parts[1].Kind != chat.PartRefusal {
		t.Fatalf("parts = %#v", parts)
	}
}

func TestResponseAccumulatorPromotesCompleteMediaDelta(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	var accumulator chat.ResponseAccumulator
	err = accumulator.Add(&chat.ResponseDelta{
		Parts:        []chat.PartDelta{chat.NewMediaDelta(image)},
		FinishReason: chat.FinishReasonStop,
	})
	if err != nil {
		t.Fatal(err)
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	part := response.Message.Parts[0]
	if part.Kind != chat.PartMedia || part.Media == image {
		t.Fatalf("media part = %#v", part)
	}
}

func TestResponseAccumulatorUsesLatestUsageSnapshot(t *testing.T) {
	reasoning := int64(2)
	chunks := []*chat.ResponseDelta{
		{Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 8}}},
		{Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 8, OutputTokens: 3, ReasoningTokens: &reasoning}}, FinishReason: chat.FinishReasonStop},
	}
	var accumulator chat.ResponseAccumulator
	for _, chunk := range chunks {
		if err := accumulator.Add(chunk); err != nil {
			t.Fatal(err)
		}
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	usage := response.Metadata.Usage
	if usage.InputTokens != 8 || usage.OutputTokens != 3 || usage.ReasoningTokens == nil || *usage.ReasoningTokens != 2 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestResponseAccumulatorExposesInterruptedPartsInMessageOrder(t *testing.T) {
	var stream chat.ResponseAccumulator
	for _, part := range []chat.PartDelta{
		at(4, chat.NewTextDelta("A")), at(2, chat.NewRefusalDelta("B")),
		at(3, chat.NewReasoningDelta("thought", []byte{1})), at(4, chat.NewTextDelta("C")),
	} {
		if err := stream.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{part}}); err != nil {
			t.Fatal(err)
		}
	}
	parts := slices.Collect(stream.Parts())
	if len(parts) != 3 || parts[0].Text != "AC" || parts[1].Kind != chat.PartRefusal || parts[1].Text != "B" || parts[2].Kind != chat.PartReasoning {
		t.Fatalf("observed parts = %+v", parts)
	}
	parts[2].ReasoningState[0] = 2
	if _, err := stream.Response(); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("interrupted response = %v", err)
	}
	if err := stream.Add(&chat.ResponseDelta{FinishReason: chat.FinishReasonStop}); err != nil {
		t.Fatal(err)
	}
	response, err := stream.Response()
	if err != nil {
		t.Fatal(err)
	}
	if got := response.Message.Parts[2]; got.Text != "thought" || got.ReasoningState[0] != 1 {
		t.Fatalf("final reasoning = %+v", got)
	}
}

func TestResponseAccumulatorDoesNotManufacturePartialResponse(t *testing.T) {
	var accumulator chat.ResponseAccumulator
	if accumulator.HasDeltas() || (*chat.ResponseAccumulator)(nil).HasDeltas() {
		t.Fatal("empty accumulator established stream evidence")
	}
	if err := accumulator.Add(nil); err == nil || accumulator.HasDeltas() {
		t.Fatal("rejected delta established stream evidence")
	}
	if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("partial")}}); err != nil {
		t.Fatal(err)
	}
	if !accumulator.HasDeltas() {
		t.Fatal("admitted partial delta lost its execution evidence")
	}
	if accumulator.Text() != "partial" {
		t.Fatalf("Text = %q", accumulator.Text())
	}
	if _, err := accumulator.Response(); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("Response error = %v, want ErrInvalidResponse", err)
	}
	if err := accumulator.Add(&chat.ResponseDelta{FinishReason: chat.FinishReasonStop}); err != nil {
		t.Fatal(err)
	}
	first, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	first.Message.Parts[0].Text = "mutated"
	second, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	if second.Text() != "partial" {
		t.Fatalf("snapshot mutation changed accumulator to %q", second.Text())
	}
}

func TestResponseAccumulatorKeepsEarlierSnapshotsAcrossIndexGaps(t *testing.T) {
	var stream chat.ResponseAccumulator
	call := chat.ToolCallDelta{ID: "read", Name: "lookup", Arguments: "{"}
	if err := stream.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{
		chat.NewTextDelta("start"), at(1, chat.NewToolCallDelta(call)),
	}}); err != nil {
		t.Fatal(err)
	}
	before := slices.Collect(stream.Parts())
	call.Arguments = "}"
	err := stream.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{
		at(99, chat.NewRefusalDelta("discard")),
		at(1, chat.NewToolCallDelta(call)),
		at(99, chat.NewTextDelta("conflict")),
	}, FinishReason: chat.FinishReasonStop})
	if !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("conflicting delta = %v", err)
	}
	if err = stream.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{
		at(99, chat.NewTextDelta("a")), at(2, chat.NewTextDelta("b")),
		at(99, chat.NewTextDelta("c")), at(1, chat.NewToolCallDelta(call)),
		chat.NewTextDelta("-end"),
	}, FinishReason: chat.FinishReasonToolCalls}); err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 || before[0].Text != "start" || before[1].ToolCall.Arguments != "{" {
		t.Fatalf("previous snapshot = %+v", before)
	}
	before[1].ToolCall.ID = "changed"
	response, err := stream.Response()
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 4 || parts[1].ToolCall.ID != "read" || parts[1].ToolCall.Arguments != "{}" ||
		response.Text() != "start-endacb" || stream.Text() != response.Text() {
		t.Fatalf("final parts = %+v", parts)
	}
}

func TestResponseAccumulatorObservesDeltasWithoutParts(t *testing.T) {
	var state metadata.Map
	if err := state.Set("test/key", "value"); err != nil {
		t.Fatal(err)
	}
	for _, delta := range []*chat.ResponseDelta{
		{Metadata: &chat.ResponseMetadata{}},
		{MessageMetadata: state},
		{FinishReason: chat.FinishReasonStop},
	} {
		var stream chat.ResponseAccumulator
		if err := stream.Add(delta); err != nil || !stream.HasDeltas() {
			t.Fatalf("missing evidence for %+v, error = %v", delta, err)
		}
	}
}

func TestResponseAccumulatorRejectsConflictingToolIdentityAtomically(t *testing.T) {
	var accumulator chat.ResponseAccumulator
	if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-1", Name: "search", Arguments: "{"})}}); err != nil {
		t.Fatal(err)
	}
	err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-1", Name: "lookup", Arguments: "}"})}})
	if err == nil {
		t.Fatal("Add accepted conflicting tool name")
	}
	addErr := accumulator.Add(&chat.ResponseDelta{
		Parts:        []chat.PartDelta{chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call-1", Name: "search", Arguments: "}"})},
		FinishReason: chat.FinishReasonToolCalls,
	})
	if addErr != nil {
		t.Fatal(addErr)
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	call := response.Message.Parts[0].ToolCall
	if call.Name != "search" || call.Arguments != "{}" {
		t.Fatalf("failed Add mutated accumulator: %#v", call)
	}
}

func TestResponseAccumulatorRejectsNilEmptyAndPostTerminalDeltas(t *testing.T) {
	var accumulator chat.ResponseAccumulator
	if _, err := accumulator.Response(); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("empty Response error = %v", err)
	}
	if err := accumulator.Add(nil); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("Add(nil) error = %v", err)
	}
	if err := accumulator.Add(&chat.ResponseDelta{}); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("Add(empty) error = %v", err)
	}
	if err := accumulator.Add(&chat.ResponseDelta{FinishReason: chat.FinishReasonStop}); err != nil {
		t.Fatal(err)
	}
	if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("late")}}); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("Add(post-terminal) error = %v, want ErrInvalidResponse", err)
	}
	var nilAccumulator *chat.ResponseAccumulator
	if err := nilAccumulator.Add(&chat.ResponseDelta{FinishReason: chat.FinishReasonStop}); err == nil {
		t.Fatal("nil accumulator accepted Add")
	}
}

func at(index int, delta chat.PartDelta) chat.PartDelta {
	delta.Index = index
	return delta
}

func partKinds(message *chat.Message) []chat.PartKind {
	if message == nil {
		return nil
	}
	kinds := make([]chat.PartKind, len(message.Parts))
	for index := range message.Parts {
		kinds[index] = message.Parts[index].Kind
	}
	return kinds
}

func decode[T any](t *testing.T, values metadata.Map, key string) T {
	t.Helper()
	value, found, err := values.Decode[T](key)
	if err != nil {
		t.Fatalf("Decode %q: %v", key, err)
	}
	if !found {
		t.Fatalf("metadata %q not found", key)
	}
	return value
}

func TestResponseAccumulatorRejectsWholeDeltaBeforeMutation(t *testing.T) {
	for _, last := range []chat.PartDelta{
		at(1, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call", Name: "different", Arguments: "bad"})),
		at(1, chat.NewCitationDelta(corecontent.Citation{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceURI, Value: "https://example.com"}})),
	} {
		var accumulator chat.ResponseAccumulator
		initial := &chat.ResponseDelta{
			Parts:           []chat.PartDelta{chat.NewTextDelta("before"), at(1, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call", Name: "write", Arguments: "{"}))},
			Metadata:        &chat.ResponseMetadata{ID: "original", Extra: modeltest.Metadata(t, map[string]string{"value": "original"})},
			MessageMetadata: modeltest.Metadata(t, map[string]string{"value": "original"}),
		}
		if err := accumulator.Add(initial); err != nil {
			t.Fatal(err)
		}
		rejected := &chat.ResponseDelta{
			Parts: []chat.PartDelta{
				chat.NewTextDelta("rejected"),
				at(2, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "new", Name: "new", Arguments: "{}"})), last,
			},
			FinishReason:    chat.FinishReasonToolCalls,
			Metadata:        &chat.ResponseMetadata{ID: "rejected", Extra: modeltest.Metadata(t, map[string]string{"value": "rejected"})},
			MessageMetadata: modeltest.Metadata(t, map[string]string{"value": "rejected"}),
		}
		if err := accumulator.Add(rejected); !errors.Is(err, chat.ErrInvalidResponse) {
			t.Fatalf("Add error = %v", err)
		}
		initial.Metadata.Extra.Delete("value")
		initial.MessageMetadata.Delete("value")
		if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{at(1, chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call", Name: "write", Arguments: "}"}))}, FinishReason: chat.FinishReasonToolCalls}); err != nil {
			t.Fatal(err)
		}
		response, err := accumulator.Response()
		if err != nil {
			t.Fatal(err)
		}
		parts := response.Message.Parts
		if len(parts) != 2 || parts[0].Text != "before" || parts[1].ToolCall.Arguments != "{}" || response.Metadata.ID != "original" {
			t.Fatalf("response = %#v, parts = %#v", response, parts)
		}
		for _, extra := range []metadata.Map{response.Metadata.Extra, response.Message.Metadata} {
			if got := decode[string](t, extra, "value"); got != "original" {
				t.Fatalf("metadata = %q", got)
			}
		}
	}
}

func TestResponseAccumulatorRejectsConflictingNewToolWithinDelta(t *testing.T) {
	var accumulator chat.ResponseAccumulator
	err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{
		chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call", Name: "first", Arguments: "{"}),
		chat.NewToolCallDelta(chat.ToolCallDelta{ID: "call", Name: "second", Arguments: "}"}),
	}})
	if !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("Add = %v", err)
	}
	if addErr := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("clean")}, FinishReason: chat.FinishReasonStop}); addErr != nil {
		t.Fatal(addErr)
	}
	response, err := accumulator.Response()
	if err != nil || response.Text() != "clean" || len(response.Message.Parts) != 1 {
		t.Fatalf("response = %#v, error = %v", response, err)
	}
}

func TestUsagePresenceSurvivesStreamingAndExplicitZero(t *testing.T) {
	for _, test := range []struct {
		final *chat.Usage
		want  int64
	}{{nil, 8}, {&chat.Usage{}, 0}} {
		var accumulator chat.ResponseAccumulator
		for _, delta := range []*chat.ResponseDelta{
			{Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 8}}},
			{Metadata: &chat.ResponseMetadata{ID: "response-without-accounting"}},
			{FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{Usage: test.final}},
		} {
			if err := accumulator.Add(delta); err != nil {
				t.Fatal(err)
			}
		}
		response, err := accumulator.Response()
		if err != nil {
			t.Fatal(err)
		}
		if response.Metadata.Usage == nil || response.Metadata.Usage.InputTokens != test.want {
			t.Fatalf("usage = %+v, want %d", response.Metadata.Usage, test.want)
		}
	}
}

func TestResponseAccumulatorRetainsCitationMetadata(t *testing.T) {
	citation := chat.NewCitationDelta(corecontent.Citation{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceURI, Value: "https://example.com"}})
	if err := citation.Metadata.Set("provider_state", map[string]int{"page": 2}); err != nil {
		t.Fatal(err)
	}
	var accumulator chat.ResponseAccumulator
	if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("claim"), citation}}); err != nil {
		t.Fatal(err)
	}
	citation.Metadata.Delete("provider_state")
	if err := accumulator.Add(&chat.ResponseDelta{FinishReason: chat.FinishReasonStop}); err != nil {
		t.Fatal(err)
	}
	response, err := accumulator.Response()
	if err != nil {
		t.Fatal(err)
	}
	part := response.Message.Parts[0]
	if len(part.Citations) != 1 || string(part.Metadata.Raw("provider_state")) != `{"page":2}` {
		t.Fatalf("citation metadata = %v", part)
	}
}

func TestResponseAccumulatorSeparatesAdjacentPartsOnlyByIndex(t *testing.T) {
	citation := corecontent.Citation{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceURI, Value: "https://example.com/second"}}
	first := chat.NewTextDelta("first ")
	if err := first.Metadata.Set("test/state", 1); err != nil {
		t.Fatal(err)
	}
	continued := chat.NewTextDelta("block")
	if err := continued.Metadata.Set("test/state", 2); err != nil {
		t.Fatal(err)
	}
	response, err := chat.Collect(func(yield func(*chat.ResponseDelta, error) bool) {
		yield(&chat.ResponseDelta{Parts: []chat.PartDelta{first, continued, at(1, chat.NewTextDelta("second")), at(1, chat.NewCitationDelta(citation))}, FinishReason: chat.FinishReasonStop}, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 2 || parts[0].Text != "first block" || parts[1].Text != "second" {
		t.Fatalf("parts = %#v", parts)
	}
	if len(parts[0].Citations) != 0 || len(parts[1].Citations) != 1 {
		t.Fatalf("citations attached to the wrong part: %#v", parts)
	}
	if got := decode[int](t, parts[0].Metadata, "test/state"); got != 2 {
		t.Fatalf("metadata within one part = %d; want the latest value", got)
	}
}

func TestResponseAccumulatorLetsCitationOpenItsTextPart(t *testing.T) {
	citation := corecontent.Citation{Source: corecontent.CitationSource{Kind: corecontent.CitationSourceURI, Value: "https://example.com"}}
	response, err := chat.Collect(func(yield func(*chat.ResponseDelta, error) bool) {
		_ = yield(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewCitationDelta(citation)}}, nil) &&
			yield(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("cited")}, FinishReason: chat.FinishReasonStop}, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 1 || parts[0].Text != "cited" || len(parts[0].Citations) != 1 {
		t.Fatalf("parts = %#v", parts)
	}
	_, err = chat.Collect(func(yield func(*chat.ResponseDelta, error) bool) {
		yield(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewCitationDelta(citation)}, FinishReason: chat.FinishReasonStop}, nil)
	})
	if !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("citation without text = %v, want ErrInvalidResponse", err)
	}
}

func TestResponseAccumulatorRejectsDeltasThatCannotExtendTheirPart(t *testing.T) {
	image, err := media.NewBytes("image/png", []byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		opening, extension chat.PartDelta
	}{
		"kind":  {chat.NewReasoningDelta("thought", nil), chat.NewTextDelta("answer")},
		"media": {chat.NewMediaDelta(image), chat.NewMediaDelta(image)},
		"tool":  {chat.NewToolCallDelta(chat.ToolCallDelta{ID: "a", Name: "search"}), chat.NewToolCallDelta(chat.ToolCallDelta{ID: "b", Name: "search"})},
	} {
		t.Run(name, func(t *testing.T) {
			var accumulator chat.ResponseAccumulator
			if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{test.opening}}); err != nil {
				t.Fatal(err)
			}
			if err := accumulator.Add(&chat.ResponseDelta{Parts: []chat.PartDelta{test.extension}}); !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("Add = %v, want ErrInvalidResponse", err)
			}
		})
	}
	if err := at(-1, chat.NewTextDelta("negative")).Validate(); !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("negative index Validate = %v, want ErrInvalidResponse", err)
	}
}
