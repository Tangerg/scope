package openai

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/openai/openai-go/v4/responses"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/httpguard"
)

type responsesStreamPart struct {
	output int64
	kind   string
	index  int64
}

type responsesStreamState struct {
	attempts             *httpguard.Attempts
	parts                streamPartIndexes[responsesStreamPart]
	responseExtensionKey string
	identity             streamIdentity
	tools                responsesStreamTools
	content              responsesStreamContent
	reasoning            responsesStreamReasoning
	discovery            *responsesDiscovery
	discoveryItems       map[int64]jsontext.Value
	outputOrder          map[int64]struct{}
	lastOutput           int64
}

func newResponsesStreamState(provider string, attempts *httpguard.Attempts) *responsesStreamState {
	return &responsesStreamState{
		attempts:             attempts,
		responseExtensionKey: provider + ResponsesResponseExtensionSuffix,
		tools:                make(responsesStreamTools),
		reasoning: responsesStreamReasoning{
			codec: responsesReasoningCodec{provider: provider},
			items: make(map[int64]*responsesReasoningEvidence),
		},
	}
}

func (r *responsesStreamState) addEvent(event responses.ResponseStreamEventUnion) (*chat.ResponseDelta, error) {
	if err := validateResponseWire[struct {
		Type responseWireString `json:"type"`
	}](event.RawJSON()); err != nil {
		return nil, fmt.Errorf("%w: openai: responses: event: %w", chat.ErrInvalidResponse, err)
	}
	variant := event.AsAny()
	if err := admitResponsesEvent(event, variant); err != nil {
		return nil, err
	}
	switch typed := variant.(type) {
	case responses.ResponseCreatedEvent:
		return nil, r.bindResponseIdentity(typed.Response)
	case responses.ResponseFunctionCallArgumentsDoneEvent:
		return nil, r.tools.finishArguments(typed)
	case responses.ResponseContentPartDoneEvent, responses.ResponseTextDoneEvent, responses.ResponseRefusalDoneEvent:
		return nil, r.content.messages[event.OutputIndex].requireOpen()
	case responses.ResponseOutputItemDoneEvent:
		return r.finishItem(typed)
	case responses.ResponseCompletedEvent:
		return r.terminalDelta(typed.Response, responses.ResponseStatusCompleted)
	case responses.ResponseIncompleteEvent:
		return r.terminalDelta(typed.Response, responses.ResponseStatusIncomplete)
	case responses.ResponseFailedEvent:
		return nil, r.failure(typed.Response)
	case responses.ResponseErrorEvent:
		return nil, r.attempts.ResponseError(fmt.Errorf("openai: responses: %s: %s", typed.Code, typed.Message))
	}
	part, key, err := r.partDelta(variant)
	if err != nil || part == nil {
		return nil, err
	}
	return r.deltaResponse(key, *part)
}

// partDelta returns the content that an event adds to the open response, or
// nil if it adds none.
func (r *responsesStreamState) partDelta(variant any) (*chat.PartDelta, responsesStreamPart, error) {
	switch typed := variant.(type) {
	case responses.ResponseOutputItemAddedEvent:
		part, err := r.startItem(typed)
		return part, responsesStreamPart{output: typed.OutputIndex}, err
	case responses.ResponseTextDeltaEvent:
		part, err := r.content.addText(typed)
		return part, responsesStreamPart{output: typed.OutputIndex, kind: responsesContentTypeText, index: typed.ContentIndex}, err
	case responses.ResponseOutputTextAnnotationAddedEvent:
		part, err := r.content.annotate(typed)
		return part, responsesStreamPart{output: typed.OutputIndex, kind: responsesContentTypeText, index: typed.ContentIndex}, err
	case responses.ResponseRefusalDeltaEvent:
		part, err := r.content.addRefusal(typed)
		return part, responsesStreamPart{output: typed.OutputIndex, kind: responsesContentTypeRefusal, index: typed.ContentIndex}, err
	case responses.ResponseFunctionCallArgumentsDeltaEvent:
		part, err := r.tools.appendArguments(typed)
		return part, responsesStreamPart{output: typed.OutputIndex}, err
	case responses.ResponseReasoningTextDeltaEvent:
		return r.reasoning.delta(typed.OutputIndex, typed.JSON.OutputIndex.Valid() && typed.JSON.ContentIndex.Valid(), typed.Delta, responsesReasoningSegment{
			ItemID: typed.ItemID, Kind: responsesReasoningContent, Index: typed.ContentIndex,
		})
	case responses.ResponseReasoningSummaryTextDeltaEvent:
		return r.reasoning.delta(typed.OutputIndex, typed.JSON.OutputIndex.Valid() && typed.JSON.SummaryIndex.Valid(), typed.Delta, responsesReasoningSegment{
			ItemID: typed.ItemID, Kind: responsesReasoningSummary, Index: typed.SummaryIndex,
		})
	case responses.ResponseReasoningSummaryPartAddedEvent:
		return r.reasoning.delta(typed.OutputIndex, typed.JSON.OutputIndex.Valid() && typed.JSON.SummaryIndex.Valid(), typed.Part.Text, responsesReasoningSegment{
			ItemID: typed.ItemID, Kind: responsesReasoningSummary, Index: typed.SummaryIndex,
		})
	case responses.ResponseContentPartAddedEvent:
		if err := r.content.messages[typed.OutputIndex].requireOpen(); err != nil {
			return nil, responsesStreamPart{}, err
		}
		if typed.Part.Type != responsesReasoningContentText {
			return nil, responsesStreamPart{}, nil
		}
		return r.reasoning.delta(typed.OutputIndex, typed.JSON.OutputIndex.Valid() && typed.JSON.ContentIndex.Valid(), typed.Part.Text, responsesReasoningSegment{
			ItemID: typed.ItemID, Kind: responsesReasoningContent, Index: typed.ContentIndex,
		})
	default:
		return nil, responsesStreamPart{}, nil
	}
}

func (r *responsesStreamState) startItem(event responses.ResponseOutputItemAddedEvent) (*chat.PartDelta, error) {
	switch event.Item.Type {
	case responsesItemTypeMessage:
		return nil, r.content.startMessage(event)
	case responsesItemTypeFunctionCall:
		call := event.Item.AsFunctionCall()
		name, err := r.discovery.callName(call.Name, call.Namespace)
		if err != nil {
			return nil, err
		}
		return r.tools.add(event, name)
	default:
		return nil, nil
	}
}

// The SDK's event union loses the types of its variants.
func admitResponsesEvent(event responses.ResponseStreamEventUnion, variant any) error {
	switch variant.(type) {
	case responses.ResponseCreatedEvent, responses.ResponseCompletedEvent, responses.ResponseIncompleteEvent, responses.ResponseFailedEvent:
		return validateResponsesEvent[responsesSnapshotEventWire](event)
	case responses.ResponseOutputItemAddedEvent, responses.ResponseOutputItemDoneEvent:
		return validateResponsesEvent[responsesItemEventWire](event)
	case responses.ResponseTextDeltaEvent, responses.ResponseRefusalDeltaEvent, responses.ResponseFunctionCallArgumentsDeltaEvent, responses.ResponseReasoningTextDeltaEvent, responses.ResponseReasoningSummaryTextDeltaEvent:
		return validateResponsesEvent[responsesDeltaEventWire](event)
	case responses.ResponseOutputTextAnnotationAddedEvent:
		return validateResponsesEvent[responsesAnnotationEventWire](event)
	case responses.ResponseFunctionCallArgumentsDoneEvent:
		return validateResponsesEvent[responsesArgumentsDoneEventWire](event)
	case responses.ResponseReasoningSummaryPartAddedEvent, responses.ResponseContentPartAddedEvent, responses.ResponseContentPartDoneEvent, responses.ResponseTextDoneEvent, responses.ResponseRefusalDoneEvent:
		return validateResponsesEvent[responsesContentEventWire](event)
	case responses.ResponseErrorEvent:
		return validateResponsesEvent[responsesErrorEventWire](event)
	default:
		return nil
	}
}

func (r *responsesStreamState) finishItem(event responses.ResponseOutputItemDoneEvent) (*chat.ResponseDelta, error) {
	if event.Item.Type == responsesItemTypeMessage {
		return nil, r.content.finishMessage(event)
	}
	if event.Item.Type == responsesItemTypeFunctionCall {
		return nil, r.tools.finishItem(event)
	}
	if event.Item.Type == responsesSearchCall || event.Item.Type == responsesSearchOutput {
		item, err := r.observeDiscovery(event.OutputIndex, jsontext.Value(event.Item.RawJSON()))
		if err != nil || item == nil {
			return nil, err
		}
		return r.deltaResponse(responsesStreamPart{output: event.OutputIndex}, *item)
	}
	if event.Item.Type != responsesItemTypeReasoning {
		return nil, nil
	}
	part, key, err := r.reasoning.finish(event)
	if err != nil {
		return nil, err
	}
	return r.deltaResponse(key, *part)
}

func (r *responsesStreamState) bindResponseIdentity(response responses.Response) error {
	return r.identity.bind(response.ID, string(response.Model), int64(response.CreatedAt))
}

func (r *responsesStreamState) admitTerminal(response responses.Response, status responses.ResponseStatus) error {
	if response.Status != status {
		return fmt.Errorf("%w: openai: responses: response.%s carries status %q", chat.ErrInvalidResponse, status, response.Status)
	}
	return r.bindResponseIdentity(response)
}

func (r *responsesStreamState) failure(response responses.Response) error {
	if err := r.admitTerminal(response, responses.ResponseStatusFailed); err != nil {
		return err
	}
	return r.attempts.ResponseError(fmt.Errorf("openai: responses: failed: %s: %s", response.Error.Code, response.Error.Message))
}

func (r *responsesStreamState) terminalDelta(response responses.Response, status responses.ResponseStatus) (*chat.ResponseDelta, error) {
	if err := r.admitTerminal(response, status); err != nil {
		return nil, err
	}
	if err := r.tools.validateTerminal(response); err != nil {
		return nil, err
	}
	if err := r.content.validateTerminal(response); err != nil {
		return nil, err
	}
	if err := r.reasoning.validateTerminal(response); err != nil {
		return nil, err
	}
	if err := r.validateDiscoveryTerminal(response); err != nil {
		return nil, err
	}
	return responsesTerminalDelta(&response, r.responseExtensionKey, r.identity)
}

func (r *responsesStreamState) deltaResponse(key responsesStreamPart, part chat.PartDelta) (*chat.ResponseDelta, error) {
	if r.discovery != nil {
		if _, seen := r.outputOrder[key.output]; !seen {
			if key.output < r.lastOutput {
				return nil, fmt.Errorf("%w: Responses items arrived outside discovery order", chat.ErrInvalidResponse)
			}
			if r.outputOrder == nil {
				r.outputOrder = make(map[int64]struct{})
			}
			r.outputOrder[key.output] = struct{}{}
			r.lastOutput = key.output
		}
	}
	part.Index = r.parts.of(key)
	response := &chat.ResponseDelta{
		Parts:    []chat.PartDelta{part},
		Metadata: r.identity.metadata(),
	}
	if err := response.Validate(); err != nil {
		return nil, err
	}
	return response, nil
}

func (r *responsesStreamState) observeDiscovery(index int64, raw jsontext.Value) (*chat.PartDelta, error) {
	if r.discovery == nil {
		return nil, requireNoResponsesDiscovery(raw)
	}
	if _, duplicate := r.discoveryItems[index]; duplicate || index < 0 {
		return nil, fmt.Errorf("%w: duplicate or invalid hosted search index", chat.ErrInvalidResponse)
	}
	var delta chat.PartDelta
	if r.discovery.mode == chat.ToolDiscoveryClient {
		item, err := r.discovery.clientSearchDelta(raw)
		if err != nil {
			return nil, err
		}
		delta = item
	} else {
		item, err := r.discovery.item(raw)
		if err != nil {
			return nil, err
		}
		delta = chat.NewToolDiscoveryDelta(*item)
	}
	if r.discoveryItems == nil {
		r.discoveryItems = make(map[int64]jsontext.Value)
	}
	r.discoveryItems[index] = raw.Clone()
	return &delta, nil
}

func (r *responsesStreamState) validateDiscoveryTerminal(response responses.Response) error {
	matched := 0
	for index, item := range response.Output {
		if item.Type != responsesSearchCall && item.Type != responsesSearchOutput {
			continue
		}
		raw := jsontext.Value(item.RawJSON())
		if r.discovery == nil {
			if err := requireNoResponsesDiscovery(raw); err != nil {
				return err
			}
			continue
		}
		if value, found := r.discoveryItems[int64(index)]; !found || !equalDiscoveryJSON(value, raw) {
			return fmt.Errorf("%w: terminal response introduced or changed a tool discovery item", chat.ErrInvalidResponse)
		}
		matched++
	}
	if matched != len(r.discoveryItems) {
		return fmt.Errorf("%w: terminal response omitted tool search items", chat.ErrInvalidResponse)
	}
	return nil
}

func requireNoResponsesDiscovery(raw jsontext.Value) error {
	var item struct {
		Execution string `json:"execution"`
	}
	if err := jsonv2.Unmarshal(raw, &item); err != nil {
		return fmt.Errorf("%w: decode tool search item: %w", chat.ErrInvalidResponse, err)
	}
	if item.Execution == responsesSearchClient || item.Execution == responsesSearchServer {
		return fmt.Errorf("%w: received %s tool search for an unconfigured protocol", errors.ErrUnsupported, item.Execution)
	}
	return nil
}

func responsesStreamCitation(annotation responses.ResponseOutputTextAnnotationAddedEventAnnotationUnion) (content.Citation, bool, error) {
	switch typed := annotation.AsAny().(type) {
	case responses.ResponseOutputTextAnnotationAddedEventAnnotationURLCitation:
		return content.Citation{
			Source: content.CitationSource{Kind: content.CitationSourceURI, Value: typed.URL},
			Title:  typed.Title,
		}, true, nil
	case responses.ResponseOutputTextAnnotationAddedEventAnnotationFileCitation:
		return content.Citation{
			Source: content.CitationSource{Kind: content.CitationSourceReference, Value: typed.FileID},
			Title:  typed.Filename,
		}, true, nil
	case responses.ResponseOutputTextAnnotationAddedEventAnnotationContainerFileCitation:
		return content.Citation{
			Source: content.CitationSource{Kind: content.CitationSourceReference, Value: typed.FileID},
			Title:  typed.Filename,
		}, true, nil
	case responses.ResponseOutputTextAnnotationAddedEventAnnotationFilePath:
		return content.Citation{
			Source: content.CitationSource{Kind: content.CitationSourceReference, Value: typed.FileID},
		}, true, nil
	case nil:
		return content.Citation{}, false, nil
	default:
		return content.Citation{}, false, fmt.Errorf("openai: responses: unsupported stream annotation %T", typed)
	}
}
