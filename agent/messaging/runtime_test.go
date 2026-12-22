package messaging

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/jsonschema"
)

func require[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func senderProgram(runtime *run.Runtime, port DeliveryPort) run.Program[Message, Receipt] {
	return require(Compile(runtime.Compiler(), Config{Name: "test.sender", Description: "Deliver one message.", Port: port}))
}

type recipientPort struct {
	runtime   *run.Runtime
	store     run.Store
	mu        sync.Mutex
	calls     []run.Signal
	loseFirst bool
}

func (r *recipientPort) Deliver(ctx context.Context, sender, recipient run.ProcessID, signal run.Signal) error {
	if !sender.Valid() || !recipient.Valid() || !signal.Valid() {
		return errors.New("delivery received an invalid address or signal")
	}
	r.mu.Lock()
	r.calls = append(r.calls, signal)
	first := len(r.calls) == 1
	r.mu.Unlock()
	log, found, err := r.store.Load(ctx, recipient.Root())
	if err != nil {
		return err
	}
	if found {
		for _, entry := range log.Entries {
			admission, ok := entry.Record.(run.SignalAdmitted)
			if !ok || admission.Process != recipient || admission.Signal.ID() != signal.ID() {
				continue
			}
			if admission.Signal.Wait() != signal.Wait() || !bytes.Equal(admission.Signal.Payload().JSON(), signal.Payload().JSON()) {
				return run.ErrSignalConflict
			}
			return nil
		}
	}
	target, found := r.runtime.Process(recipient)
	if !found {
		return run.ErrProcessNotFound
	}
	if _, err := target.DeliverSignals(ctx, signal); err != nil {
		return err
	}
	if first && r.loseFirst {
		return errors.New("delivery acknowledgment lost")
	}
	return nil
}

func (r *recipientPort) recorded() []run.Signal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]run.Signal(nil), r.calls...)
}

func TestMessageDeliveryReconcilesLostAcknowledgmentWithSameSignalIdentity(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	schema := require(jsonschema.For[string]())
	gate := require(coordination.Compile[string, string](runtime.Compiler(), coordination.Config{Name: "test.recipient", Description: "Receive one answer.", Policy: coordination.InputGate{RequestSchema: schema, AnswerSchema: schema}}))
	recipient := require(runtime.Start(t.Context(), gate, run.StartRequest[string]{ID: run.StartID{Scope: "recipient", Key: t.Name()}, Input: "question"}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var key run.WaitKey
	for view, err := range runtime.Watch(ctx, recipient.ID()) {
		if err != nil {
			t.Fatal(err)
		}
		process, _ := view.Process(recipient.ID())
		if len(process.Waits) == 1 {
			key = process.Waits[0].Key
			break
		}
	}
	if !key.Valid() {
		t.Fatal("tree exited before publishing the expected wait")
	}
	port := &recipientPort{runtime: runtime, store: store, loseFirst: true}
	sender := senderProgram(runtime, port)
	message := Message{Recipient: recipient.ID(), WaitKey: key, Payload: require(run.EncodePayload("answer"))}
	handle := require(runtime.Start(ctx, sender, run.StartRequest[Message]{ID: run.StartID{Scope: "sender", Key: t.Name()}, Input: message}))
	var unknown run.EffectID
	for view, err := range runtime.Watch(ctx, handle.ID()) {
		if err != nil {
			t.Fatal(err)
		}
		process, _ := view.Process(handle.ID())
		for _, pending := range process.PendingEffects {
			if pending.Outcome.Status() == run.SettlementStatusUnknown {
				unknown = pending.Request.ID()
				if pending.Request.Effect().Policy().Replay != run.ReplayPolicySameIdentity {
					t.Fatal("delivery cannot replay by recipient receipt")
				}
			}
		}
		if unknown.Valid() {
			break
		}
	}
	if !unknown.Valid() {
		t.Fatal("tree exited before publishing the unknown delivery")
	}
	recipientResult := require(recipient.Await(ctx))
	answer := require(recipientResult.Output())
	if answer != "answer" {
		t.Fatal("recipient answer changed")
	}
	if err := handle.ReplayUnknownEffect(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	result := require(handle.Await(ctx))
	receipt := require(result.Output())
	calls := port.recorded()
	if len(calls) != 2 || calls[0].ID() != calls[1].ID() || receipt.SignalID != calls[0].ID() {
		t.Fatalf("replay changed delivery identity: %+v", calls)
	}
	log, _, err := store.Load(ctx, recipient.ID())
	if err != nil {
		t.Fatal(err)
	}
	admissions := 0
	for _, entry := range log.Entries {
		if _, ok := entry.Record.(run.SignalAdmitted); ok {
			admissions++
		}
	}
	if admissions != 1 {
		t.Fatalf("recipient admitted %d copies", admissions)
	}
}

type uncalledPort struct{}

func (*uncalledPort) Deliver(context.Context, run.ProcessID, run.ProcessID, run.Signal) error {
	panic("an invalid message reached delivery")
}

func TestDeliveryAuthorityIsRequired(t *testing.T) {
	var typedNil *uncalledPort
	for _, port := range []DeliveryPort{nil, typedNil} {
		program, err := Compile(conformancetest.Compiler(t), Config{Name: "test.sender", Description: "Deliver one message.", Port: port})
		if program.Valid() || !errors.Is(err, ErrNilDeliveryPort) {
			t.Fatalf("missing delivery authority produced %v", err)
		}
	}
}

func TestMalformedMessageNeverReachesDelivery(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	program := senderProgram(runtime, &uncalledPort{}).Erase()
	for _, raw := range []string{
		`null`, `{}`, `{"recipient":"peer","payload":"answer","unexpected":true}`,
		`{"recipient":"peer","payload":"answer","wait_key":""}`, `{"recipient":"","payload":"answer"}`,
		`{"payload":"answer"}`, `{"recipient":"peer"}`,
	} {
		if output, err := runtime.Run(t.Context(), program, require(run.ParsePayload([]byte(raw)))); err == nil || output.Valid() {
			t.Errorf("%s was delivered: %v", raw, err)
		}
	}
}

type capturedDelivery struct {
	sender, recipient run.ProcessID
	signal            run.Signal
}

type capturePort struct{ deliveries chan capturedDelivery }

func (c capturePort) Deliver(_ context.Context, sender, recipient run.ProcessID, signal run.Signal) error {
	c.deliveries <- capturedDelivery{sender: sender, recipient: recipient, signal: signal}
	return nil
}

func TestUnaddressedMessageKeepsItsNullPayloadAndDerivedReceipt(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	port := capturePort{deliveries: make(chan capturedDelivery, 2)}
	program := senderProgram(runtime, port)
	message := Message{Recipient: require(run.ParseProcessID("peer")), Payload: require(run.EncodePayload[any](nil))}
	var previous run.SignalID
	for _, key := range []string{"first", "second"} {
		handle := require(runtime.Start(t.Context(), program, run.StartRequest[Message]{ID: run.StartID{Scope: "message-boundary", Key: key}, Input: message}))
		receipt := require(require(handle.Await(t.Context())).Output())
		delivery := <-port.deliveries
		if delivery.sender != handle.ID() || delivery.recipient != message.Recipient || delivery.signal.Wait().Valid() || string(delivery.signal.Payload().JSON()) != "null" {
			t.Fatalf("delivery changed the address or payload: %+v", delivery)
		}
		if receipt.SignalID != delivery.signal.ID() || receipt.SignalID == previous {
			t.Fatal("receipt did not identify one distinct delivery")
		}
		previous = receipt.SignalID
	}
}

func TestAnyStrategySendsAMessageByStartingAChild(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	port := capturePort{deliveries: make(chan capturedDelivery, 1)}
	sender := senderProgram(runtime, port)
	peer := require(run.ParseProcessID("peer"))
	notify := require(workflow.Adapt(runtime.Compiler(), workflow.AdaptConfig{
		Name: "test.notify", Description: "Announce one result.", Revision: "announce",
	}, sender,
		func(result string) (Message, error) {
			payload, err := run.EncodePayload(result)
			return Message{Recipient: peer, Payload: payload}, err
		},
		func(receipt Receipt) (run.SignalID, error) { return receipt.SignalID, nil },
	))
	handle := require(runtime.Start(t.Context(), notify, run.StartRequest[string]{ID: run.StartID{Scope: "notify", Key: "one"}, Input: "done"}))
	admitted := require(require(handle.Await(t.Context())).Output())
	delivery := <-port.deliveries
	if parent, child := delivery.sender.Parent(); !child || parent != handle.ID() || delivery.signal.ID() != admitted {
		t.Fatalf("delivery %+v is not attributed to %v", delivery, handle.ID())
	}
}
