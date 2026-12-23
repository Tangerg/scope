package chat

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
)

var ErrContextReplay = errors.New("chat: invalid context replay")

// ValidateContextReplacement checks that a provider can replay replacement in
// place of original. A replacement may drop ordinary call and result pairs and
// shorten their output. A retained pair keeps its proposal, order, and outcome,
// including the tools a search disclosed. A message that carries opaque
// provider state stays intact together with its tool results. nativeDiscovery
// reports whether the request sets Discovery.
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

type replayExchange []replayRecord

func (r replayExchange) match(next replayExchange) (bool, error) {
	var consumed int
	matchedNative := false
	for _, record := range r {
		if consumed < len(next) {
			same, err := record.matches(next[consumed])
			if err != nil {
				return false, err
			}
			if same {
				matchedNative = matchedNative || record.native != nil
				consumed++
				continue
			}
		}
		if record.native != nil {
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
	if err := p.validatePayload(); err != nil {
		return err
	}
	if p.ToolResult != nil {
		if err := p.ToolResult.validateOutcome(); err != nil {
			return err
		}
	}
	*r = append(*r, replayRecord{portable: p})
	return nil
}

type nativeRecord interface {
	jsonv2.MarshalerTo
	Validate() error
}

type replayRecord struct {
	portable *Part
	native   nativeRecord
}

func (r replayRecord) matches(other replayRecord) (bool, error) {
	switch {
	case (r.native == nil) != (other.native == nil):
		return false, nil
	case r.native == nil:
		return r.portable.sameToolPart(other.portable), nil
	case reflect.DeepEqual(r.native, other.native):
		return true, nil
	}
	left, err := jsonv2.Marshal(r.native)
	if err != nil {
		return false, err
	}
	right, err := jsonv2.Marshal(other.native)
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

func (r *replayCursor) next() (replayExchange, error) {
	records, err := r.scan()
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if record.native == nil {
			continue
		}
		if err := record.native.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrContextReplay, err)
		}
	}
	return records, nil
}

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
			r.records = append(r.records, replayRecord{native: message})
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
			if part.ToolResult != nil && nativeProposal {
				r.records = append(r.records, replayRecord{native: part})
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
