package chat

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
)

var ErrContextReplay = errors.New("chat: invalid context replay")

// ValidateContextReplacement protects replay records from text reduction.
// A replacement may drop ordinary call/result pairs and shorten ordinary
// output. Retained pairs must keep their issuing proposal, order, and the
// evidence for any disclosure. Messages with opaque provider state must stay
// intact with their tool results. The enclosing request's encoder enforces
// its own size and nesting limits.
func ValidateContextReplacement(original, replacement []Message, nativeDiscovery bool) error {
	source := replayCursor{messages: original, nativeDiscovery: nativeDiscovery}
	target := replayCursor{messages: replacement, nativeDiscovery: nativeDiscovery}
	next, err := target.next()
	if err != nil {
		return err
	}
	for len(source.messages) > 0 {
		prior, err := source.scan()
		if err != nil {
			return err
		}
		matched, err := prior.match(next)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrContextReplay, err)
		}
		if matched {
			next, err = target.next()
			if err != nil {
				return err
			}
		}
	}
	if len(next) != 0 {
		return fmt.Errorf("%w: replacement introduced or reordered replay records", ErrContextReplay)
	}
	return nil
}

// Call IDs are scoped to one proposal. Even identical calls can settle
// differently in another exchange.
type replayExchange []replayRecord

// A native record cannot be skipped, even when the rest of its exchange
// does not match the replacement.
func (r replayExchange) match(next replayExchange) (bool, error) {
	var consumed int
	matchedNative := false
	for _, record := range r {
		if consumed < len(next) && record.sameOutcome(next[consumed]) {
			equal, err := record.sameEvidence(next[consumed])
			if err != nil {
				return false, err
			}
			if equal {
				matchedNative = matchedNative || record.portable == nil
				consumed++
				continue
			}
		} else if err := record.validateEvidence(); err != nil {
			return false, err
		}
		if record.portable == nil {
			return false, errChangedReplay
		}
	}
	if matchedNative && consumed < len(next) {
		return false, errChangedReplay
	}
	return consumed > 0 && consumed == len(next), nil
}

var errChangedReplay = errors.New("replacement removed or changed a native replay record")

func (r *replayExchange) addPortable(p *Part) error {
	record := replayRecord{portable: p}
	if p.Kind == PartToolCall {
		if err := p.Validate(); err != nil {
			return err
		}
	} else {
		if err := p.validateShape(); err != nil {
			return err
		}
		if err := p.ToolResult.validateOutcome(); err != nil {
			return err
		}
		if p.ToolResult.Discovery != nil {
			record.evidence = &p.ToolResult.Output
		}
	}
	*r = append(*r, record)
	return nil
}

// Evidence borrows a message, part, or disclosed output. Each value owns
// both its validation and its deterministic protocol encoding.
type replayEvidence interface {
	jsonv2.MarshalerTo
	Validate() error
}

// Only portable parts can be dropped. A portable disclosure additionally
// protects its exact output, while a native record protects the whole value.
type replayRecord struct {
	portable *Part
	evidence replayEvidence
}

func (r replayRecord) sameOutcome(other replayRecord) bool {
	p, q := r.portable, other.portable
	if p == nil || q == nil {
		return p == q
	}
	if p.Kind != q.Kind || !p.Metadata.Equal(q.Metadata) {
		return false
	}
	if p.Kind == PartToolCall {
		return *p.ToolCall == *q.ToolCall
	}
	return p.ToolResult.sameOutcome(q.ToolResult)
}

func (r replayRecord) validateEvidence() error {
	if r.evidence == nil {
		return nil
	}
	return r.evidence.Validate()
}

func (r replayRecord) sameEvidence(other replayRecord) (bool, error) {
	// The replacement is already validated. Distinct Go representations
	// (such as nil and empty parts) can still have identical wire evidence.
	if reflect.DeepEqual(r.evidence, other.evidence) {
		return true, nil
	}
	left, err := jsonv2.Marshal(r.evidence)
	if err != nil {
		return false, err
	}
	right, err := jsonv2.Marshal(other.evidence)
	if err != nil {
		return false, err
	}
	return bytes.Equal(left, right), nil
}

type replayCursor struct {
	messages        []Message
	nativeDiscovery bool
	records         replayExchange
}

// Validate the entire exchange before offering a writable result or
// matching a replacement, including one with no corresponding source.
func (r *replayCursor) next() (replayExchange, error) {
	records, err := r.scan()
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if err := record.validateEvidence(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrContextReplay, err)
		}
	}
	return records, nil
}

// scan borrows one exchange and reuses its storage. A source exchange
// checks its evidence during matching, including records omitted by a reducer.
func (r *replayCursor) scan() (replayExchange, error) {
	r.records = r.records[:0]
	pending := make(pendingCalls)
	var nativeProposal bool
	for len(r.messages) > 0 {
		message := &r.messages[0]
		r.messages = r.messages[1:]
		if err := pending.before(message.Role); err != nil {
			return nil, err
		}
		kind := message.replayKind(r.nativeDiscovery)
		if kind == noReplay {
			continue
		}
		native := kind == nativeReplay
		if message.Role != RoleTool {
			nativeProposal = native
		}
		if native {
			r.records = append(r.records, replayRecord{evidence: message})
		}
		for i := range message.Parts {
			part := &message.Parts[i]
			if !part.Kind.isToolPart() {
				continue
			}
			if err := pending.pair(message.Role, part); err != nil {
				return nil, err
			}
			if native {
				continue
			}
			if result := part.ToolResult; result != nil && (nativeProposal || r.nativeDiscovery && result.Discovery != nil) {
				r.records = append(r.records, replayRecord{evidence: part})
			} else if err := r.records.addPortable(part); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrContextReplay, err)
			}
		}
		if len(pending) == 0 {
			return r.records, nil
		}
	}
	return nil, pending.complete()
}
