package openai

import (
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	sdkopenai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared/constant"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
)

type openAIStreamTool struct {
	id               string
	name             string
	pendingArguments string
}

type chatStreamPart struct {
	kind  chat.PartKind
	block string
}

var (
	chatStreamText    = chatStreamPart{kind: chat.PartText}
	chatStreamRefusal = chatStreamPart{kind: chat.PartRefusal}
	chatStreamAudio   = chatStreamPart{kind: chat.PartMedia}
)

type openAIStreamState struct {
	identity   streamIdentity
	parts      streamPartIndexes[chatStreamPart]
	tools      map[int64]openAIStreamTool
	sequence   uint64
	dialect    responseDialect
	chunkKey   string
	refused    bool
	stopReason string
	params     *sdkopenai.ChatCompletionNewParams
	audioID    string
	audio      []byte
	transcript strings.Builder
	hasText    bool
}

func newOpenAIStreamState(dialect chatDialect) *openAIStreamState {
	var response responseDialect
	if dialect.response != nil {
		response = dialect.response()
	}
	return &openAIStreamState{
		tools:    make(map[int64]openAIStreamTool),
		dialect:  response,
		chunkKey: protocolStreamChunkExtensionKey(dialect.Provider),
	}
}

func (o *openAIStreamState) mapChunk(chunk sdkopenai.ChatCompletionChunk) (*chat.ResponseDelta, error) {
	if err := validateResponseWire[chatChunkWire](chunk.RawJSON()); err != nil {
		return nil, fmt.Errorf("%w: openai: stream response: %w", chat.ErrInvalidResponse, err)
	}
	o.sequence++
	if err := o.identity.bind(chunk.ID, chunk.Model, chunk.Created); err != nil {
		return nil, err
	}
	mapped := &chat.ResponseDelta{Metadata: o.identity.metadata()}
	usage, err := mapUsage(chunk.Usage)
	if err != nil {
		return nil, err
	}
	mapped.Metadata.Usage = usage
	if len(chunk.Choices) > 1 {
		return nil, fmt.Errorf("%w: openai: stream chunk has %d choices; Core supports one output", chat.ErrInvalidResponse, len(chunk.Choices))
	}
	if len(chunk.Choices) == 1 {
		parts, err := o.mapChunkOutput(chunk.Choices[0])
		if err != nil {
			return nil, fmt.Errorf("openai: stream output: %w", err)
		}
		mapped.Parts = parts
	}
	if err := mapped.Metadata.Extra.Set(o.chunkKey, exactProviderResponse(chunk.RawJSON(), chunk)); err != nil {
		return nil, err
	}
	if err := mapped.Validate(); err != nil {
		return nil, fmt.Errorf("openai: mapped stream response: %w", err)
	}
	if len(chunk.Choices) == 1 && chunk.Choices[0].FinishReason != "" {
		o.stopReason = chunk.Choices[0].FinishReason
	}
	return mapped, nil
}

func (o *openAIStreamState) finished() bool {
	return o.stopReason != ""
}

func (o *openAIStreamState) complete(delta *chat.ResponseDelta) (*chat.ResponseDelta, error) {
	if delta == nil || o.stopReason == "" {
		return nil, fmt.Errorf("%w: openai: stream: missing terminal response", chat.ErrInvalidResponse)
	}
	if o.stopReason == finishReasonToolCalls && len(o.tools) == 0 {
		return nil, fmt.Errorf("%w: openai: tool_calls finish reason without a tool call", chat.ErrInvalidResponse)
	}
	for _, index := range slices.Sorted(maps.Keys(o.tools)) {
		tool := o.tools[index]
		if tool.id != "" && tool.name != "" {
			continue
		}
		return nil, fmt.Errorf("%w: openai: stream: tool_calls[%d] ended with id=%q name=%q and %d buffered argument byte(s), so the call cannot be reported",
			chat.ErrInvalidResponse, index, tool.id, tool.name, len(tool.pendingArguments))
	}
	if o.audioID != "" || len(o.audio) != 0 {
		format := string(o.params.Audio.Format)
		if format == "" {
			if audio, ok := o.params.ExtraFields()["audio"].(map[string]any); ok {
				format, _ = audio["format"].(string)
			}
		}
		var value *media.Media
		var err error
		if len(o.audio) != 0 {
			value, err = media.NewBytes(audioMIME(format), o.audio)
		} else {
			value, err = media.NewReference(audioMIME(format), o.audioID)
		}
		if err != nil {
			return nil, err
		}
		value.ID = o.audioID
		if !o.hasText && o.transcript.Len() != 0 {
			delta.Parts = append(delta.Parts, o.delta(chatStreamText, chat.NewTextDelta(o.transcript.String())))
		}
		delta.Parts = append(delta.Parts, o.delta(chatStreamAudio, chat.NewMediaDelta(value)))
	}
	delta.FinishReason = normalizeFinishReason(o.stopReason)
	delta.Metadata.NativeFinishReason = o.stopReason
	if o.refused {
		delta.FinishReason = chat.FinishReasonRefusal
	}
	if err := delta.Validate(); err != nil {
		return nil, fmt.Errorf("openai: terminal stream response: %w", err)
	}
	return delta, nil
}

func (o *openAIStreamState) mapChunkOutput(choice sdkopenai.ChatCompletionChunkChoice) ([]chat.PartDelta, error) {
	if present(choice.Delta.JSON.FunctionCall) || choice.FinishReason == string(constant.ValueOf[constant.FunctionCall]()) {
		return nil, fmt.Errorf("%w: deprecated function_call cannot identify a Core tool proposal", errors.ErrUnsupported)
	}
	if index, present := responseIndex(choice.JSON.Index); !present || index != 0 {
		return nil, fmt.Errorf("%w: choice index must be the reported integer zero", chat.ErrInvalidResponse)
	}
	if o.finished() {
		return nil, validateOpenAIStreamTail(choice)
	}
	parts, err := o.reasoningParts(choice.Delta)
	if err != nil {
		return nil, err
	}
	if choice.Delta.Content != "" {
		o.hasText = true
		parts = append(parts, o.delta(chatStreamText, chat.NewTextDelta(choice.Delta.Content)))
	}
	citations, err := o.citationParts(choice.Delta)
	if err != nil {
		return nil, err
	}
	parts = append(parts, citations...)
	for i := range choice.Delta.ToolCalls {
		call, include, err := o.mapChunkTool(choice.Delta.ToolCalls[i])
		if err != nil {
			return nil, fmt.Errorf("tool_calls[%d]: %w", i, err)
		}
		if include {
			parts = append(parts, call)
		}
	}
	if choice.Delta.Refusal != "" {
		o.refused = true
		parts = append(parts, o.delta(chatStreamRefusal, chat.NewRefusalDelta(choice.Delta.Refusal)))
	}
	if present(choice.Delta.JSON.Audio) {
		if err := o.accumulateAudio(choice.Delta.Audio); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

func (o *openAIStreamState) reasoningParts(delta sdkopenai.ChatCompletionChunkChoiceDelta) ([]chat.PartDelta, error) {
	if o.dialect == nil {
		return nil, nil
	}
	reasoning, err := o.dialect.ReasoningDeltas(delta, o.sequence)
	if err != nil {
		return nil, fmt.Errorf("response dialect: %w", err)
	}
	parts := make([]chat.PartDelta, 0, len(reasoning))
	for _, block := range reasoning {
		part := chat.NewReasoningDelta(block.part.Text, block.part.ReasoningState)
		part.Metadata = block.part.Metadata
		parts = append(parts, o.delta(chatStreamPart{kind: chat.PartReasoning, block: block.block}, part))
	}
	return parts, nil
}

func (o *openAIStreamState) citationParts(delta sdkopenai.ChatCompletionChunkChoiceDelta) ([]chat.PartDelta, error) {
	field, found := delta.JSON.ExtraFields[chunkAnnotationsField]
	if !found || !present(field) {
		return nil, nil
	}
	var annotations []sdkopenai.ChatCompletionMessageAnnotation
	if err := jsonv2.Unmarshal([]byte(field.Raw()), &annotations); err != nil {
		return nil, fmt.Errorf("annotations: %w", err)
	}
	parts := make([]chat.PartDelta, 0, len(annotations))
	for _, annotation := range annotations {
		citation := content.Citation{Source: content.CitationSource{Kind: content.CitationSourceURI, Value: annotation.URLCitation.URL}, Title: annotation.URLCitation.Title}
		parts = append(parts, o.delta(chatStreamText, chat.NewCitationDelta(citation)))
	}
	return parts, nil
}

// The SDK has no field for this member of a delta.
const chunkAnnotationsField = "annotations"

func (o *openAIStreamState) accumulateAudio(audio sdkopenai.ChatCompletionChunkChoiceDeltaAudio) error {
	if audio.ID != "" {
		if o.audioID != "" && o.audioID != audio.ID {
			return fmt.Errorf("%w: audio identity changed from %q to %q", chat.ErrInvalidResponse, o.audioID, audio.ID)
		}
		o.audioID = audio.ID
	}
	data, err := base64.StdEncoding.DecodeString(audio.Data)
	if err != nil {
		return fmt.Errorf("%w: audio data: %w", chat.ErrInvalidResponse, err)
	}
	o.audio = append(o.audio, data...)
	o.transcript.WriteString(audio.Transcript)
	return nil
}

// OpenAI sends the expiry of audio in a choice of its own after the finish
// reason.
func validateOpenAIStreamTail(choice sdkopenai.ChatCompletionChunkChoice) error {
	if choice.FinishReason != "" {
		return fmt.Errorf("%w: more than one finish reason", chat.ErrInvalidResponse)
	}
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal([]byte(choice.Delta.RawJSON()), &fields); err != nil {
		return fmt.Errorf("%w: invalid terminal delta: %w", chat.ErrInvalidResponse, err)
	}
	if len(fields) == 0 {
		return nil
	}
	if len(fields) == 1 && fields["audio"] != nil {
		var expiry struct {
			ExpiresAt *int64 `json:"expires_at"`
		}
		if err := jsonv2.Unmarshal(fields["audio"], &expiry, jsonv2.RejectUnknownMembers(true)); err == nil && expiry.ExpiresAt != nil {
			return nil
		}
	}
	return fmt.Errorf("%w: generation continued after finish reason", chat.ErrInvalidResponse)
}

func (o *openAIStreamState) delta(part chatStreamPart, delta chat.PartDelta) chat.PartDelta {
	delta.Index = o.parts.of(part)
	return delta
}

func (o *openAIStreamState) mapChunkTool(delta sdkopenai.ChatCompletionChunkChoiceDeltaToolCall) (chat.PartDelta, bool, error) {
	index, indexed := responseIndex(delta.JSON.Index)
	if !indexed {
		return chat.PartDelta{}, false, fmt.Errorf("%w: tool fragment requires a nonnegative index", chat.ErrInvalidResponse)
	}
	if delta.Type != "" && delta.Type != string(constant.ValueOf[constant.Function]()) {
		return chat.PartDelta{}, false, fmt.Errorf("%w: tool type %q", errors.ErrUnsupported, delta.Type)
	}
	state := o.tools[index]
	if delta.ID != "" {
		if state.id != "" && state.id != delta.ID {
			return chat.PartDelta{}, false, fmt.Errorf("%w: tool index %d changed id from %q to %q", chat.ErrInvalidResponse, index, state.id, delta.ID)
		}
		for otherIndex, tool := range o.tools {
			if otherIndex != index && tool.id == delta.ID {
				return chat.PartDelta{}, false, fmt.Errorf("%w: tool id %q reused at index %d", chat.ErrInvalidResponse, delta.ID, index)
			}
		}
		state.id = delta.ID
	}
	if delta.Function.Name != "" {
		if state.name != "" && state.name != delta.Function.Name {
			return chat.PartDelta{}, false, fmt.Errorf("%w: tool index %d changed name from %q to %q", chat.ErrInvalidResponse, index, state.name, delta.Function.Name)
		}
		state.name = delta.Function.Name
	}
	state.pendingArguments += delta.Function.Arguments
	o.tools[index] = state
	if state.id == "" || state.name == "" {
		return chat.PartDelta{}, false, nil
	}
	arguments := state.pendingArguments
	state.pendingArguments = ""
	o.tools[index] = state
	part := chat.NewToolCallDelta(chat.ToolCallDelta{ID: state.id, Name: state.name, Arguments: arguments})
	return o.delta(chatStreamPart{kind: chat.PartToolCall, block: strconv.FormatInt(index, 10)}, part), true, nil
}
