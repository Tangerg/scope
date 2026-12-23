package run

import (
	"sync"
	"time"
)

const maxDeltaBytes = 1 << 20

type Delta struct {
	effect    EffectID
	epoch     Epoch
	sequence  uint64
	emittedAt time.Time
	payload   Payload
}

func (d Delta) ProcessID() ProcessID   { return d.effect.Process }
func (d Delta) EffectID() EffectID     { return d.effect }
func (d Delta) Epoch() Epoch           { return d.epoch }
func (d Delta) EffectSequence() uint64 { return d.sequence }
func (d Delta) EmittedAt() time.Time   { return d.emittedAt }
func (d Delta) Payload() Payload       { return d.payload }

func (d Delta) Valid() bool {
	return d.effect.Valid() && d.epoch > 0 && d.sequence > 0 && d.payload.Valid()
}

type deltaEmitter struct {
	mu       sync.Mutex
	effect   EffectID
	epoch    Epoch
	channel  chan<- Delta
	sequence uint64
}

func (d *deltaEmitter) emit(payload Payload) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sequence++
	if !payload.Valid() || payload.Size() > maxDeltaBytes {
		return
	}
	delta := Delta{effect: d.effect, epoch: d.epoch, sequence: d.sequence, emittedAt: recordedNow(), payload: payload}
	select {
	case d.channel <- delta:
	default:
	}
}
