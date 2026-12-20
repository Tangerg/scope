package chat

import (
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
)

// ResponseAccumulator is the only promotion path from transport deltas to a
// complete Response. Its zero value is ready to use. It must not be copied after
// first use and is not safe for concurrent use.
type ResponseAccumulator struct {
	metadata        *ResponseMetadata
	parts           []*accumulatedPart
	byIndex         map[int]*accumulatedPart
	messageMetadata metadata.Map
	finishReason    FinishReason
}

// Parts stay at stable addresses because a live Builder cannot be copied.
// Appending leaves all previously published string snapshots intact.
type accumulatedPart struct {
	part    Part
	content strings.Builder
}

func (a *accumulatedPart) snapshot() Part {
	part := a.part.Clone()
	if part.Kind == PartToolCall {
		part.ToolCall.Arguments = a.content.String()
	} else {
		part.Text = a.content.String()
	}
	return part
}

// Add applies one delta atomically. A failed merge leaves the stream unchanged.
func (r *ResponseAccumulator) Add(delta *ResponseDelta) error {
	if r == nil {
		return errors.New("chat: nil response accumulator")
	}
	if err := delta.Validate(); err != nil {
		return fmt.Errorf("chat: accumulate: %w", err)
	}
	if r.finishReason != "" {
		return fmt.Errorf("chat: accumulate: %w: stream emitted a delta after its finish reason", ErrInvalidResponse)
	}

	// New identities stay private until every extension agrees with its
	// opening, including openings earlier in this same delta.
	var opened map[int]*accumulatedPart
	for i := range delta.Parts {
		part := &delta.Parts[i]
		current := r.lookup(part.Index)
		if current == nil {
			current = opened[part.Index]
		}
		if current == nil {
			if opened == nil {
				opened = make(map[int]*accumulatedPart)
			}
			opened[part.Index] = openPart(part)
		} else if err := current.admit(part); err != nil {
			return fmt.Errorf("chat: accumulate: %w: part %d at index %d: %w", ErrInvalidResponse, i, part.Index, err)
		}
	}
	r.merge(delta, opened)
	return nil
}

// Collect drains one stream to its terminal response. A downstream failure after
// completion retains that generation and its usage without reporting success.
func Collect(sequence iter.Seq2[*ResponseDelta, error]) (*Response, error) {
	if sequence == nil {
		return nil, ErrNilStream
	}
	var accumulator ResponseAccumulator
	for delta, err := range sequence {
		if err == nil {
			err = accumulator.Add(delta)
		}
		if err == nil {
			continue
		}
		if accumulator.HasDeltas() {
			err = invocation.OutputObserved.Reconcile(err)
		}
		if accumulator.finishReason == "" {
			return nil, err
		}
		response, admission := accumulator.Response()
		if admission != nil {
			return nil, errors.Join(err, admission)
		}
		return response, err
	}
	return accumulator.Response()
}

// HasDeltas reports admitted stream evidence without promoting an incomplete
// generation to a Response. Failed Add calls never establish this evidence.
func (r *ResponseAccumulator) HasDeltas() bool {
	return r != nil && (r.metadata != nil || len(r.parts) != 0 || r.messageMetadata.Len() != 0 || r.finishReason != "")
}

// Text returns the currently accumulated visible text without manufacturing a
// partial Response.
func (r *ResponseAccumulator) Text() string {
	if r == nil {
		return ""
	}
	text := make([]string, 0, len(r.parts))
	for _, part := range r.parts {
		if part.part.Kind == PartText {
			text = append(text, part.content.String())
		}
	}
	return strings.Join(text, "")
}

// Parts yields independently owned snapshots of admitted parts in message order.
// They can be inspected before a finish reason, including incomplete tool arguments.
func (r *ResponseAccumulator) Parts() iter.Seq[Part] {
	return func(yield func(Part) bool) {
		if r == nil {
			return
		}
		for _, part := range r.parts {
			if !yield(part.snapshot()) {
				return
			}
		}
	}
}

// Response promotes the accumulated stream only after a terminal finish reason
// has been observed and returns an independently owned snapshot.
func (r *ResponseAccumulator) Response() (*Response, error) {
	if !r.HasDeltas() {
		return nil, fmt.Errorf("%w: stream produced no deltas", ErrInvalidResponse)
	}
	if r.finishReason == "" {
		return nil, fmt.Errorf("%w: stream ended without a finish reason", ErrInvalidResponse)
	}
	response := &Response{FinishReason: r.finishReason}
	if len(r.parts) > 0 || r.messageMetadata.Len() > 0 {
		response.Message = &Message{
			Role: RoleAssistant, Metadata: r.messageMetadata.Clone(),
			Parts: slices.AppendSeq(make([]Part, 0, len(r.parts)), r.Parts()),
		}
	}
	if r.metadata != nil {
		response.Metadata = r.metadata.clone()
	}
	if err := response.Validate(); err != nil {
		return nil, fmt.Errorf("chat: accumulated response: %w", err)
	}
	return response, nil
}

func openPart(delta *PartDelta) *accumulatedPart {
	part := Part{Kind: delta.Kind.partKind()}
	if call := delta.ToolCall; call != nil {
		part.ToolCall = &ToolCall{ID: call.ID, Name: call.Name}
	}
	return &accumulatedPart{part: part}
}

func (a *accumulatedPart) admit(delta *PartDelta) error {
	switch {
	case delta.Kind.partKind() != a.part.Kind:
		return fmt.Errorf("%s delta cannot extend a %s part", delta.Kind, a.part.Kind)
	case delta.Kind == PartDeltaMedia:
		return errors.New("media delta cannot extend a complete media part")
	case delta.Kind == PartDeltaDiscovery:
		return errors.New("tool discovery delta cannot extend a complete item")
	case delta.Kind == PartDeltaToolCall && (delta.ToolCall.ID != a.part.ToolCall.ID || delta.ToolCall.Name != a.part.ToolCall.Name):
		return fmt.Errorf("tool call %q (%q) cannot extend tool call %q (%q)", delta.ToolCall.ID, delta.ToolCall.Name, a.part.ToolCall.ID, a.part.ToolCall.Name)
	default:
		return nil
	}
}

func (r *ResponseAccumulator) merge(delta *ResponseDelta, opened map[int]*accumulatedPart) {
	if delta.Metadata != nil {
		if r.metadata == nil {
			r.metadata = &ResponseMetadata{}
		}
		r.metadata.mergeValidated(*delta.Metadata)
	}
	r.finishReason = delta.FinishReason
	r.messageMetadata.Merge(delta.MessageMetadata)
	r.parts = slices.Grow(r.parts, len(opened))
	for i := range delta.Parts {
		part := &delta.Parts[i]
		current := r.lookup(part.Index)
		if current == nil {
			current = opened[part.Index]
			r.addPart(part.Index, current)
		}
		current.merge(part)
	}
}

// Arrival order doubles as the index until the first gap or reordering.
func (r *ResponseAccumulator) addPart(index int, part *accumulatedPart) {
	if r.byIndex == nil && index != len(r.parts) {
		r.byIndex = make(map[int]*accumulatedPart, cap(r.parts))
		for i, existing := range r.parts {
			r.byIndex[i] = existing
		}
	}
	if r.byIndex != nil {
		r.byIndex[index] = part
	}
	r.parts = append(r.parts, part)
}

func (r *ResponseAccumulator) lookup(index int) *accumulatedPart {
	if r.byIndex == nil && index < len(r.parts) {
		return r.parts[index]
	}
	return r.byIndex[index]
}

func (a *accumulatedPart) merge(delta *PartDelta) {
	a.part.Metadata.Merge(delta.Metadata)
	switch delta.Kind {
	case PartDeltaText, PartDeltaRefusal:
		a.content.WriteString(delta.Text)
	case PartDeltaReasoning:
		a.content.WriteString(delta.Text)
		a.part.ReasoningState = append(a.part.ReasoningState, delta.ReasoningState...)
	case PartDeltaToolCall:
		a.content.WriteString(delta.ToolCall.Arguments)
	case PartDeltaMedia:
		a.part.Media = delta.Media.Clone()
	case PartDeltaDiscovery:
		a.part.Discovery = delta.Discovery.Clone()
	case PartDeltaCitation:
		a.part.Citations = append(a.part.Citations, *delta.Citation)
	}
}
