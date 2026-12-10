package bedrock

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

func TestChatBuildConverseStreamInput(t *testing.T) {
	temperature := 0.4
	image, err := media.NewBytes("image/png", []byte("png"))
	if err != nil {
		t.Fatal(err)
	}
	reasoning, err := NewReasoningPart("thinking", []byte("sig"))
	if err != nil {
		t.Fatal(err)
	}
	request := &corechat.Request{
		Messages: []corechat.Message{
			corechat.NewSystemMessage("system"),
			corechat.NewUserMessage(corechat.NewTextPart("look"), corechat.NewMediaPart(image)),
			corechat.NewAssistantMessage(
				reasoning,
				corechat.NewToolCallPart(corechat.ToolCall{ID: "call-1", Name: "weather", Arguments: `{"city":"Paris"}`}),
			),
			corechat.NewToolMessage(corechat.ToolResult{
				ID: "call-1", Name: "weather", Output: toolcontract.NewTextOutput("rain"), IsError: true,
			}),
		},
		Tools: []toolcontract.Definition{{
			Name: "weather", Description: "Get weather", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
		}},
		Options: corechat.Options{Temperature: &temperature},
	}
	if setExtensionErr := request.Options.Extensions.Set(RequestExtensionKey, ChatRequestOptions{
		AdditionalModelRequestFields: metadata.Map{"thinking": []byte(`true`)},
		RequestMetadata:              map[string]string{"tenant": "test"},
	}); setExtensionErr != nil {
		t.Fatal(setExtensionErr)
	}

	model := &Chat{api: &api{}, defaults: corechat.Options{Model: "anthropic.claude-test"}}
	input, modelName, err := model.buildConverseStreamInput(request)
	if err != nil {
		t.Fatal(err)
	}
	if modelName != "anthropic.claude-test" || aws.ToString(input.ModelId) != modelName {
		t.Fatalf("model = %q / %q", modelName, aws.ToString(input.ModelId))
	}
	if len(input.System) != 1 || len(input.Messages) != 3 {
		t.Fatalf("system/messages = %d/%d", len(input.System), len(input.Messages))
	}
	if input.InferenceConfig == nil || input.InferenceConfig.Temperature == nil || *input.InferenceConfig.Temperature != 0.4 {
		t.Fatalf("inference = %#v", input.InferenceConfig)
	}
	if input.ToolConfig == nil || len(input.ToolConfig.Tools) != 1 {
		t.Fatalf("tools = %#v", input.ToolConfig)
	}
	if input.RequestMetadata["tenant"] != "test" || input.AdditionalModelRequestFields == nil {
		t.Fatalf("native options = %#v", input)
	}
	toolResult, ok := input.Messages[2].Content[0].(*types.ContentBlockMemberToolResult)
	if !ok || toolResult.Value.Status != types.ToolResultStatusError {
		t.Fatalf("tool result = %#v", input.Messages[2].Content[0])
	}
}

func TestProtocolChunkAccumulatorRetainsToolIdentity(t *testing.T) {
	accumulator := newStartedConverseStream(t, "model")
	index := int32(2)
	start := &types.ConverseStreamOutputMemberContentBlockStart{Value: types.ContentBlockStartEvent{
		ContentBlockIndex: &index,
		Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
			ToolUseId: aws.String("call-1"), Name: aws.String("weather"),
		}},
	}}
	response, include, err := accumulator.add(start)
	if err != nil || !include || response.Parts[0].ToolCall.Name != "weather" {
		t.Fatalf("start = %#v, %v, %v", response, include, err)
	}

	arguments := `{"city":"Paris"}`
	delta := &types.ConverseStreamOutputMemberContentBlockDelta{Value: types.ContentBlockDeltaEvent{
		ContentBlockIndex: &index,
		Delta:             &types.ContentBlockDeltaMemberToolUse{Value: types.ToolUseBlockDelta{Input: &arguments}},
	}}
	response, include, err = accumulator.add(delta)
	if err != nil || !include {
		t.Fatalf("delta = %#v, %v, %v", response, include, err)
	}
	call := response.Parts[0].ToolCall
	if call.ID != "call-1" || call.Name != "weather" || call.Arguments != arguments {
		t.Fatalf("tool call = %#v", call)
	}
}

func TestProtocolChunkAccumulatorRejectsCompetingToolIdentities(t *testing.T) {
	for name, conflicting := range map[string]types.ContentBlockStartEvent{
		"repeated start": {
			ContentBlockIndex: aws.Int32(0),
			Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
				ToolUseId: aws.String("call-1"), Name: aws.String("weather"),
			}},
		},
		"changed identity": {
			ContentBlockIndex: aws.Int32(0),
			Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
				ToolUseId: aws.String("call-2"), Name: aws.String("delete"),
			}},
		},
		"reused id": {
			ContentBlockIndex: aws.Int32(1),
			Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
				ToolUseId: aws.String("call-1"), Name: aws.String("weather"),
			}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			accumulator := newStartedConverseStream(t, "model")
			start := &types.ConverseStreamOutputMemberContentBlockStart{Value: types.ContentBlockStartEvent{
				ContentBlockIndex: aws.Int32(0),
				Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
					ToolUseId: aws.String("call-1"), Name: aws.String("weather"),
				}},
			}}
			if _, _, err := accumulator.add(start); err != nil {
				t.Fatal(err)
			}
			if _, _, err := accumulator.add(&types.ConverseStreamOutputMemberContentBlockStart{Value: conflicting}); !errors.Is(err, corechat.ErrInvalidResponse) {
				t.Fatalf("conflicting start = %v, want ErrInvalidResponse", err)
			}
			delta, _, err := accumulator.add(&types.ConverseStreamOutputMemberContentBlockDelta{Value: types.ContentBlockDeltaEvent{
				ContentBlockIndex: aws.Int32(0),
				Delta:             &types.ContentBlockDeltaMemberToolUse{Value: types.ToolUseBlockDelta{Input: aws.String(`{}`)}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			call := delta.Parts[0].ToolCall
			if call.ID != "call-1" || call.Name != "weather" {
				t.Fatalf("rejected event replaced the original tool identity: %#v", call)
			}
		})
	}
}

// A toolUse block start is the only place Converse names a tool call, so one
// that opens without an index, id, or name leaves nothing to attach its input
// deltas to. Ignoring it used to be indistinguishable from ignoring the start
// of a text block: with input deltas the stream then failed on an "unknown
// content block", and with none the call disappeared entirely.
func TestProtocolChunkAccumulatorRejectsAnUnidentifiedToolBlockStart(t *testing.T) {
	index := int32(0)
	tests := map[string]types.ContentBlockStartEvent{
		"no index": {
			Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
				ToolUseId: aws.String("call-1"), Name: aws.String("weather"),
			}},
		},
		"no id": {
			ContentBlockIndex: &index,
			Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
				Name: aws.String("weather"),
			}},
		},
		"no name": {
			ContentBlockIndex: &index,
			Start: &types.ContentBlockStartMemberToolUse{Value: types.ToolUseBlockStart{
				ToolUseId: aws.String("call-1"),
			}},
		},
	}

	for name, event := range tests {
		t.Run(name, func(t *testing.T) {
			accumulator := newStartedConverseStream(t, "model")
			_, _, err := accumulator.add(&types.ConverseStreamOutputMemberContentBlockStart{Value: event})
			if err == nil {
				t.Fatal("add() = nil error, want the unidentified toolUse block reported")
			}
		})
	}
}

func TestProtocolChunkAccumulatorRejectsMissingBlockStartPayload(t *testing.T) {
	accumulator := newStartedConverseStream(t, "model")
	delta, include, err := accumulator.add(&types.ConverseStreamOutputMemberContentBlockStart{
		Value: types.ContentBlockStartEvent{ContentBlockIndex: aws.Int32(0)},
	})
	if !errors.Is(err, corechat.ErrInvalidResponse) || include || delta != nil {
		t.Fatalf("add() = %#v, %v, %v; want ErrInvalidResponse", delta, include, err)
	}
}

func TestProtocolChunkAccumulatorPreservesReasoningKind(t *testing.T) {
	accumulator := newStartedConverseStream(t, "model")
	index := int32(0)
	event := &types.ConverseStreamOutputMemberContentBlockDelta{Value: types.ContentBlockDeltaEvent{
		ContentBlockIndex: &index,
		Delta: &types.ContentBlockDeltaMemberReasoningContent{Value: &types.ReasoningContentBlockDeltaMemberText{
			Value: "thinking",
		}},
	}}
	delta, include, err := accumulator.add(event)
	if err != nil || !include || len(delta.Parts) != 1 {
		t.Fatalf("reasoning delta = %#v, %v, %v", delta, include, err)
	}
	part := delta.Parts[0]
	kind, found, err := part.Metadata.Decode[string](chatReasoningKindKey)
	if err != nil || !found || kind != chatReasoningText || part.Text != "thinking" {
		t.Fatalf("reasoning part = %#v, %q, %v, %v", part, kind, found, err)
	}
}

func TestMapProtocolToolsPreservesPortableChoice(t *testing.T) {
	definitions := []toolcontract.Definition{{Name: "weather", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}}

	configuration, err := mapProtocolTools(definitions, &corechat.ToolChoice{Mode: corechat.ToolChoiceRequired})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := configuration.ToolChoice.(*types.ToolChoiceMemberAny); !ok {
		t.Fatalf("required choice = %#v", configuration.ToolChoice)
	}

	configuration, err = mapProtocolTools(definitions, &corechat.ToolChoice{Mode: corechat.ToolChoiceNamed, Name: "weather"})
	if err != nil {
		t.Fatal(err)
	}
	named, ok := configuration.ToolChoice.(*types.ToolChoiceMemberTool)
	if !ok || aws.ToString(named.Value.Name) != "weather" {
		t.Fatalf("named choice = %#v", configuration.ToolChoice)
	}

	configuration, err = mapProtocolTools(definitions, &corechat.ToolChoice{Mode: corechat.ToolChoiceNone})
	if err != nil || configuration != nil {
		t.Fatalf("none choice = %#v, %v", configuration, err)
	}

	_, err = mapProtocolTools(definitions, &corechat.ToolChoice{
		Mode: corechat.ToolChoiceAuto, Parallelism: corechat.ToolParallelismSingle,
	})
	if err == nil {
		t.Fatal("single parallelism was silently ignored")
	}
}

func TestMediaToBlockSupportsOfficialConverseModalities(t *testing.T) {
	document, err := media.NewBytes("application/pdf", []byte("pdf"))
	if err != nil {
		t.Fatal(err)
	}
	document.Name = "design.pdf"
	block, err := mediaToBlock(document)
	if err != nil {
		t.Fatalf("document: %v", err)
	}
	documentBlock, ok := block.(*types.ContentBlockMemberDocument)
	if !ok || documentBlock.Value.Format != types.DocumentFormatPdf || aws.ToString(documentBlock.Value.Name) != "design" {
		t.Fatalf("document block = %#v", block)
	}

	audio, err := media.NewURI("audio/wav", "s3://bucket/input.wav")
	if err != nil {
		t.Fatal(err)
	}
	block, err = mediaToBlock(audio)
	if err != nil {
		t.Fatalf("audio: %v", err)
	}
	audioBlock, ok := block.(*types.ContentBlockMemberAudio)
	if !ok || audioBlock.Value.Format != types.AudioFormatWav {
		t.Fatalf("audio block = %#v", block)
	}
	source, ok := audioBlock.Value.Source.(*types.AudioSourceMemberS3Location)
	if !ok || aws.ToString(source.Value.Uri) != "s3://bucket/input.wav" {
		t.Fatalf("audio source = %#v", audioBlock.Value.Source)
	}
}

// Converse's MaxTokens is an int32 while Core carries an int64 it only checks
// for being positive. A bare conversion wraps a larger value to a negative
// token limit and sends it, so the bound is checked before narrowing, and a
// default beyond it fails the binding rather than every call.
func TestInferenceOptionsRejectMaxTokensBeyondInt32(t *testing.T) {
	t.Parallel()

	beyond := int64(math.MaxInt32) + 1
	err := ChatConfig{DefaultOptions: corechat.Options{MaxOutputTokens: &beyond}}.Validate()
	if err == nil || !strings.Contains(err.Error(), "exceeds the int32 Converse accepts") {
		t.Fatalf("Validate() = %v, want an int32 bound error", err)
	}

	within := int64(math.MaxInt32)
	if err := (ChatConfig{DefaultOptions: corechat.Options{MaxOutputTokens: &within}}).Validate(); err != nil {
		t.Fatalf("Validate(MaxInt32) = %v, want nil", err)
	}
	configuration := mapInferenceOptions(corechat.Options{MaxOutputTokens: &within})
	if configuration.MaxTokens == nil || *configuration.MaxTokens != math.MaxInt32 {
		t.Fatalf("MaxTokens = %v, want %d", configuration.MaxTokens, int32(math.MaxInt32))
	}
}

func TestConverseStreamPreservesNativeDocuments(t *testing.T) {
	event := &types.ConverseStreamOutputMemberMessageStop{Value: types.MessageStopEvent{
		StopReason:                    types.StopReasonEndTurn,
		AdditionalModelResponseFields: document.NewLazyDocument(map[string]any{"provider_count": int64(9007199254740993)}),
	}}
	mapper := newStartedConverseStream(t, "model")
	delta, include, err := mapper.add(event)
	if err != nil || !include {
		t.Fatalf("add = %v, %v", include, err)
	}
	native, found, err := delta.Metadata.Extra.Decode[json.RawMessage](ChatMessageStopExtensionKey)
	if err != nil || !found || !strings.Contains(string(native), `"AdditionalModelResponseFields":{"provider_count":9007199254740993}`) {
		t.Fatalf("native event = %s, %v, %v", native, found, err)
	}
	model := &Chat{defaults: corechat.Options{Model: "model"}, api: &scriptedConverse{events: []types.ConverseStreamOutput{messageStartEvent(), event, &types.ConverseStreamOutputMemberMetadata{Value: types.ConverseStreamMetadataEvent{Usage: &types.TokenUsage{InputTokens: aws.Int32(11), OutputTokens: aws.Int32(7), CacheReadInputTokens: aws.Int32(3)}}}}}}
	response, err := model.Call(t.Context(), &corechat.Request{Messages: []corechat.Message{corechat.NewUserMessage(corechat.NewTextPart("hello"))}})
	if err != nil {
		t.Fatal(err)
	}
	preserved, found, err := response.Metadata.Extra.Decode[json.RawMessage](ChatMessageStopExtensionKey)
	if err != nil || !found || string(preserved) != string(native) {
		t.Fatalf("aggregated native stop = %s, %v, %v", preserved, found, err)
	}
	usage := response.Metadata.Usage
	if usage.InputTokens != 14 || usage.OutputTokens != 7 || usage.CacheReadInputTokens == nil || *usage.CacheReadInputTokens != 3 {
		t.Fatalf("usage = %#v", usage)
	}
	event.Value.AdditionalModelResponseFields = document.NewLazyDocument(make(chan int))
	if delta, _, err := newStartedConverseStream(t, "model").add(event); err == nil || delta != nil {
		t.Fatalf("invalid native document = %v, %v", delta, err)
	}
}

func TestRedactedReasoningPartReplaysAsRedactedContent(t *testing.T) {
	if _, err := NewRedactedReasoningPart(nil); err == nil {
		t.Fatal("empty redacted reasoning admitted")
	}
	part, err := NewRedactedReasoningPart([]byte("opaque"))
	if err != nil {
		t.Fatal(err)
	}
	kind, found, err := ReasoningBlockKindOf(part)
	if err != nil || !found || kind != ReasoningBlockRedacted {
		t.Fatalf("kind = %q, %t, %v; want redacted", kind, found, err)
	}
	if textKind, textFound, textErr := ReasoningBlockKindOf(corechat.NewTextPart("plain")); textErr != nil || textFound || textKind != "" {
		t.Fatalf("text part kind = %q, %t, %v; want none", textKind, textFound, textErr)
	}
	request := &corechat.Request{Messages: []corechat.Message{
		corechat.NewUserMessage(corechat.NewTextPart("question")),
		corechat.NewAssistantMessage(part, corechat.NewTextPart("answer")),
		corechat.NewUserMessage(corechat.NewTextPart("follow up")),
	}}
	model := &Chat{api: &api{}, defaults: corechat.Options{Model: "anthropic.claude-test"}}
	input, _, err := model.buildConverseStreamInput(request)
	if err != nil {
		t.Fatal(err)
	}
	block, ok := input.Messages[1].Content[0].(*types.ContentBlockMemberReasoningContent)
	if !ok {
		t.Fatalf("assistant content[0] = %T, want reasoning content", input.Messages[1].Content[0])
	}
	redacted, ok := block.Value.(*types.ReasoningContentBlockMemberRedactedContent)
	if !ok || string(redacted.Value) != "opaque" {
		t.Fatalf("reasoning block = %#v, want redacted opaque bytes", block.Value)
	}
}
