package run

import (
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

// Log validation proves an intent matches its committed declaration through
// these comparisons, so each must distinguish every fact the wire form records
// and must never accept an invalid value as evidence.
func TestEqualityFollowsTheWireForm(t *testing.T) {
	definition := newTypedFixtureDefinition[int](t, "test.leaf")
	bind := func(revision string) ProgramRef {
		return must(kernelTestBuild.Bind[int, int](BindingConfig{Definition: definition, Revision: revision})).Ref()
	}
	root := must(ParseProcessID("root"))
	child := must(root.Child(must(ParseChildKey("child"))))
	sibling := must(root.Child(must(ParseChildKey("sibling"))))
	spec := ChildSpec{Key: must(ParseChildKey("child")), Program: bind("one"), Input: must(EncodePayload(0))}
	signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("input")), Payload: must(EncodePayload(1))}))
	call := must(NewDispatcherEffect(must(ParsePayload([]byte(`{"b":[1.0,-0.0],"a":"x"}`))), replayNever))
	childStart := must(NewChildStartEffect(spec))
	send := must(NewChildSignalEffect(child, signal))
	cancel := must(NewChildCancelEffect(child, "parent completed"))

	for name, pair := range map[string][2]Effect{
		"zero":    {{}, {}},
		"invalid": {{}, call},
	} {
		if pair[0].Equal(pair[1]) || pair[1].Equal(pair[0]) {
			t.Errorf("%s effect was accepted as committed evidence", name)
		}
	}
	variants := []Effect{call, childStart, send, cancel}
	for i, left := range variants {
		restored := roundTrip[Effect](t, left)
		if !left.Equal(restored) || !restored.Equal(left) {
			t.Errorf("variant %d changed across its wire form", i)
		}
		for j, right := range variants {
			if i != j && left.Equal(right) {
				t.Errorf("variants %d and %d compared equal", i, j)
			}
		}
	}

	if !call.Equal(must(NewDispatcherEffect(must(ParsePayload([]byte(` { "a" : "x", "b" : [1.0, -0.0] } `))), replayNever))) {
		t.Error("canonically equal payloads compared unequal")
	}
	raw := []byte(`{"n":1}`)
	owned := must(NewDispatcherEffect(must(ParsePayload(raw)), replayNever))
	raw[5] = '2'
	if !owned.Equal(must(NewDispatcherEffect(must(ParsePayload([]byte(`{"n":1}`))), replayNever))) {
		t.Error("caller bytes changed a constructed effect")
	}
	otherCapabilities := spec
	otherCapabilities.Capabilities = must(NewCapabilitySet(must(ParseCapability("tests.write"))))
	wait := must(ParseWaitKey("answer"))
	for name, changed := range map[string]Effect{
		"literal 1 and 1.0":   must(NewDispatcherEffect(must(ParsePayload([]byte(`1`))), replayNever)),
		"null payload":        must(NewDispatcherEffect(must(ParsePayload([]byte(`null`))), replayNever)),
		"child start key":     must(NewChildStartEffect(ChildSpec{Key: must(ParseChildKey("other")), Program: spec.Program, Input: spec.Input})),
		"child start program": must(NewChildStartEffect(ChildSpec{Key: spec.Key, Program: bind("two"), Input: spec.Input})),
		"child start input":   must(NewChildStartEffect(ChildSpec{Key: spec.Key, Program: spec.Program, Input: must(EncodePayload(1))})),
		"child start budget":  must(NewChildStartEffect(ChildSpec{Key: spec.Key, Program: spec.Program, Input: spec.Input, Budget: Budget{Steps: NewQuota(3)}})),
		"child start grants":  must(NewChildStartEffect(otherCapabilities)),
		"signal child":        must(NewChildSignalEffect(sibling, signal)),
		"signal id":           must(NewChildSignalEffect(child, must(NewSignal(SignalConfig{ID: must(ParseSignalID("other")), Payload: signal.Payload()})))),
		"signal wait":         must(NewChildSignalEffect(child, must(NewSignal(SignalConfig{ID: signal.ID(), Wait: wait, Payload: signal.Payload()})))),
		"signal payload":      must(NewChildSignalEffect(child, must(NewSignal(SignalConfig{ID: signal.ID(), Payload: must(EncodePayload(2))})))),
		"cancel child":        must(NewChildCancelEffect(sibling, "parent completed")),
		"cancel reason":       must(NewChildCancelEffect(child, "superseded")),
	} {
		for _, original := range variants {
			if original.Equal(changed) || changed.Equal(original) {
				t.Errorf("%s compared equal to an original effect", name)
			}
		}
	}
	if !must(NewDispatcherEffect(must(ParsePayload([]byte(`1`))), replayNever)).Equal(must(NewDispatcherEffect(must(ParsePayload([]byte(`1`))), replayNever))) {
		t.Error("identical literal payloads compared unequal")
	}

	question := kernelWait()
	transition := must(Yield(1, []Effect{call, childStart}, question))
	if restored := roundTrip[Transition](t, transition); !transition.equal(restored) {
		t.Error("transition changed across its wire form")
	}
	unvalidated := question
	unvalidated.AnswerSchema = jsonschema.Schema{}
	widened := question
	widened.MaxAnswerBytes++
	asked := question
	asked.Question = must(EncodePayload("Stop?"))
	stringAnswer := question
	stringAnswer.AnswerSchema = must(jsonschema.For[string]())
	failure := NewFailureClassification(FailureKindExecution, "tests.failed").Failure("failed")
	for name, changed := range map[string]Transition{
		"consumed":      must(Yield(2, []Effect{call, childStart}, question)),
		"effect order":  must(Yield(1, []Effect{childStart, call}, question)),
		"effect count":  must(Yield(1, []Effect{call}, question)),
		"kind":          must(Continue(1, call, childStart)),
		"answer schema": must(Yield(1, []Effect{call, childStart}, unvalidated)),
		"schema shape":  must(Yield(1, []Effect{call, childStart}, stringAnswer)),
		"answer bytes":  must(Yield(1, []Effect{call, childStart}, widened)),
		"question":      must(Yield(1, []Effect{call, childStart}, asked)),
	} {
		if transition.equal(changed) || changed.equal(transition) {
			t.Errorf("%s change compared equal", name)
		}
	}
	output := must(Complete(0, must(EncodePayload(1))))
	if output.equal(must(Complete(0, must(EncodePayload(2))))) || !output.equal(must(Complete(0, must(EncodePayload(1))))) {
		t.Error("completion output was not compared by value")
	}
	failed := must(Fail(0, failure))
	if failed.equal(must(Fail(0, NewFailureClassification(FailureKindExecution, "tests.failed").Failure("other")))) || !failed.equal(must(Fail(0, failure))) {
		t.Error("failure was not compared by value")
	}
	if (Transition{}).equal(Transition{}) {
		t.Error("invalid transition was accepted as committed evidence")
	}
}

func roundTrip[T any](t *testing.T, value T) T {
	t.Helper()
	var restored T
	if err := jsonv2.Unmarshal(must(jsonv2.Marshal(value)), &restored); err != nil {
		t.Fatal(err)
	}
	return restored
}
