package run

import (
	"fmt"
	"testing"
	"time"
)

func BenchmarkCheckpointDelivery(b *testing.B) {
	program := treeFixtureProgram(b, kernelRuntime(b, Config{}), 0, true, false, Budget{})
	root := hostStartID().Root()
	input := controlValue(EncodePayload(1))
	state := controlValue(NewExecutionState("sum", input))
	start := Started{Process: root, Program: program.ProgramRef(), Input: input, Limits: DefaultTreeLimits(), At: time.Unix(1, 0).UTC()}
	for _, sample := range []struct{ total, queued int }{{0, 0}, {1, 1}, {128, 128}, {2048, 1}, {2048, 2048}} {
		p := ProcessCheckpoint{Started: start, State: state, Progress: ProcessProgress{CommittedSteps: 1}}
		var inbox []Message
		for i := range sample.total {
			msg := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID(fmt.Sprintf("m%06d", i))), Payload: input}))
			if i+sample.queued >= sample.total {
				inbox = append(inbox, msg)
			} else {
				p.PriorReceipts = append(p.PriorReceipts, msg.receipt)
			}
		}
		p.Inbox = controlValue(NewInbox(inbox...))
		log := Log{Root: root, Entries: []Entry{{LSN: LSN(sample.total + 4), Epoch: 1, Record: Checkpoint{Processes: []ProcessCheckpoint{p}}}}}
		if err := log.Validate(); err != nil {
			b.Fatal(err)
		}
		key := fmt.Sprintf("receipts_%d/queued_%d", sample.total, sample.queued)
		restored := controlValue(log.fold(nil))
		b.Run(key+"/encode", func(b *testing.B) {
			var body []byte
			for b.Loop() {
				cp := Checkpoint{Processes: []ProcessCheckpoint{restored.rootProcess.materialize(state)}}
				var err error
				_, body, err = EncodeRecord(cp)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(body)), "encoded_B")
		})
		b.Run(key+"/recover", func(b *testing.B) {
			for b.Loop() {
				if err := log.Validate(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
