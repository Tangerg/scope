package chat

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
)

var ErrContextReplay = errors.New("chat: invalid context replay")

// ValidateContextReplacement protects replay records from text reduction.
// A replacement may drop ordinary call/result pairs and shorten ordinary
// output. Retained pairs must keep their issuing proposal, order, and the
// evidence for any disclosure. Messages with opaque provider state must stay
// intact with their tool results.
func ValidateContextReplacement(original, replacement []Message, nativeDiscovery bool) error {
	source := replayCursor{messages: original, nativeDiscovery: nativeDiscovery}
	target := replayCursor{messages: replacement, nativeDiscovery: nativeDiscovery}
	next, err := target.next()
	if err != nil {
		return err
	}
	for len(source.messages) > 0 {
		prior, err := source.next()
		if err != nil {
			return err
		}
		if len(next) > 0 && prior.contains(next) {
			next, err = target.next()
			if err != nil {
				return err
			}
		} else if prior.hasNative() {
			return fmt.Errorf("%w: replacement removed or changed a native replay record", ErrContextReplay)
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

func (r replayExchange) hasNative() bool {
	return slices.ContainsFunc(r, func(record replayRecord) bool { return record.portable == nil })
}

func (r replayExchange) contains(next replayExchange) bool {
	for _, record := range r {
		if len(next) > 0 && record.matches(next[0]) {
			next = next[1:]
		} else if record.portable == nil {
			return false
		}
	}
	return len(next) == 0
}

func (r *replayExchange) addNative(value jsonv2.MarshalerTo) error {
	wire, err := jsonv2.Marshal(value)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrContextReplay, err)
	}
	*r = append(*r, replayRecord{evidence: wire})
	return nil
}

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
			wire, err := jsonv2.Marshal(&p.ToolResult.Output)
			if err != nil {
				return err
			}
			record.evidence = wire
		}
	}
	*r = append(*r, record)
	return nil
}

// A portable record can be omitted with its pair. Evidence is the exact
// output of a portable disclosure, or the full wire of a mandatory record.
type replayRecord struct {
	portable *Part
	evidence []byte
}

func (r replayRecord) matches(other replayRecord) bool {
	if !bytes.Equal(r.evidence, other.evidence) {
		return false
	}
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

type replayCursor struct {
	messages        []Message
	nativeDiscovery bool
	records         replayExchange
}

// next borrows the messages and reuses the previous exchange's storage.
func (r *replayCursor) next() (replayExchange, error) {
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
			if err := r.records.addNative(message); err != nil {
				return nil, err
			}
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
				if err := r.records.addNative(part); err != nil {
					return nil, err
				}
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
