package run

import (
	"encoding"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestPathIdentityOwnsAncestryAndCoordinates(t *testing.T) {
	root := (StartID{Scope: "tests", Key: "path"}).Root()
	child := controlValue(root.Child(controlValue(ParseChildKey("worker"))))
	grandchild := controlValue(child.Child(controlValue(ParseChildKey("task"))))
	if !root.IsRoot() || child.IsRoot() || grandchild.IsRoot() || (ProcessID{}).IsRoot() {
		t.Fatal("only a valid path without ancestors can own a log")
	}
	if grandchild.Root() != root || grandchild.Depth() != 2 || !root.Contains(grandchild) || !child.Contains(grandchild) || grandchild.Contains(root) {
		t.Fatal("ancestry was not derived from the path")
	}
	if root.Depth() != 0 || !root.Contains(root) || !grandchild.Contains(grandchild) || child.Contains(root) {
		t.Fatal("a subtree must contain its own root and a root process must have depth zero")
	}
	if parent, ok := grandchild.Parent(); !ok || parent != child {
		t.Fatalf("parent=%s present=%t", parent, ok)
	}
	if key, ok := grandchild.Key(); !ok || key.String() != "task" {
		t.Fatalf("key=%s present=%t", key, ok)
	}
	if _, ok := root.Key(); ok || root.Contains(controlValue(ParseProcessID(root.String()+"suffix"))) {
		t.Fatal("root path was matched by a textual prefix")
	}
	for _, value := range []string{"", "/root", "root/", "root//task", "root/../task", "root/a b", strings.Repeat("x", maxIdentityBytes+1)} {
		if _, err := ParseProcessID(value); !errors.Is(err, ErrInvalidIdentity) {
			t.Fatalf("accepted invalid path %q: %v", value, err)
		}
	}
	for _, value := range []EffectID{{Process: grandchild, Step: 1}, {Process: root, Step: math.MaxUint64, Index: math.MaxUint32}} {
		parsed := controlValue(ParseEffectID(value.String()))
		if parsed != value {
			t.Fatal("structural EffectID lost coordinates")
		}
		wire := controlValue(jsonv2.Marshal(value))
		if string(wire) != `"`+value.String()+`"` {
			t.Fatalf("effect JSON differs from its path: %s", wire)
		}
		var decoded EffectID
		if err := jsonv2.Unmarshal(wire, &decoded); err != nil || decoded != value {
			t.Fatalf("effect wire=%s error=%v", wire, err)
		}
		if err := controlValue(jsonschema.For[EffectID]()).Validate(wire); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"root/0/0", "root/01/0", "root/1/01", "root/+1/0", "root/1/+0", "root/-1/0", "root/1/4294967296", "root/a/0", "root/1", "root/18446744073709551616/0"} {
		if _, err := ParseEffectID(value); !errors.Is(err, ErrInvalidIdentity) {
			t.Fatalf("accepted invalid coordinates %q", value)
		}
	}
	previous := EffectID{Process: root, Step: 17}
	path := controlValue(previous.AppendText([]byte("effect:")))
	if string(path) != "effect:"+root.String()+"/17/0" {
		t.Fatalf("effect lost its prefix or index: %s", path)
	}
	invalid := EffectID{Process: root}
	if path, err := invalid.AppendText([]byte("prefix")); !errors.Is(err, ErrInvalidIdentity) || string(path) != "prefix" {
		t.Fatalf("invalid EffectID changed its destination: %s %v", path, err)
	}
	for _, wire := range []string{`null`, `""`, `"root/01/0"`, `"root/1/00"`, `"root/1"`, `"root/0/1"`, `{}`, `{"process":"root","step":1,"index":0}`} {
		id := previous
		if err := jsonv2.Unmarshal([]byte(wire), &id); err == nil || id != previous {
			t.Fatalf("accepted ambiguous EffectID %s", wire)
		}
	}
}

func TestLogicalKeysHaveOneStrictTextRepresentation(t *testing.T) {
	for _, value := range []string{"logical:request-1", "alpha.beta", "a_b"} {
		for _, destination := range []encoding.TextUnmarshaler{new(SignalID), new(WaitKey), new(ChildKey)} {
			if err := destination.UnmarshalText([]byte(value)); err != nil {
				t.Fatal(err)
			}
			encoded, err := destination.(encoding.TextMarshaler).MarshalText()
			if err != nil || string(encoded) != value {
				t.Fatalf("key was silently normalized: %s %v", encoded, err)
			}
		}
	}
	for _, value := range []string{"", ".", "..", "x/y", "x%20y", " a", "a\n", "中文"} {
		for _, destination := range []encoding.TextUnmarshaler{new(SignalID), new(WaitKey), new(ChildKey)} {
			if err := destination.UnmarshalText([]byte(value)); !errors.Is(err, ErrInvalidIdentity) {
				t.Fatalf("invalid key %q admitted by %T: %v", value, destination, err)
			}
		}
	}
}

func TestInboxPersistsClosedMessageVariants(t *testing.T) {
	root := controlValue(ParseProcessID("root"))
	child := controlValue(root.Child(controlValue(ParseChildKey("child"))))
	outcome := controlValue(NewSettlement(SettlementStatusSucceeded, controlValue(ParsePayload([]byte(`null`)))))
	inbox := controlValue(NewInbox(
		controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("application:ordinary-user-id")), Payload: controlValue(EncodePayload("wait_opened"))})),
		Completion{Effect: EffectID{Process: root, Step: 1}, Outcome: outcome},
		Exit{Child: child, Termination: Termination{output: controlValue(EncodePayload(0))}},
		StartRejection{Child: child, Failure: NewFailureClassification(FailureKindExternal, "test.rejected").Failure("child rejected")},
	))
	wire := controlValue(jsonv2.Marshal(inbox))
	var restored Inbox
	if err := jsonv2.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if !(Turn{Process: root, Step: 2, Messages: restored}).Valid() {
		t.Fatal("valid typed messages did not survive persistence")
	}
	if _, ok := restored.At(0).(Signal); !ok {
		t.Fatal("a user signal's identifier or payload changed its kind")
	}
	if restored.At(3) != inbox.At(3) {
		t.Fatalf("a rejection changed across persistence: %+v", restored.At(3))
	}
	for _, bad := range []Message{nil, new(inbox.At(0).(Signal)), Signal{}, Completion{Effect: EffectID{Process: root, Step: 1}, Outcome: controlValue(NewSettlement(SettlementStatusUnknown, nullPayload))}, Exit{}, StartRejection{Child: child}} {
		if value, err := NewInbox(bad); !errors.Is(err, ErrInvalidMessage) || value.Len() != 0 {
			t.Fatalf("invalid message %#v admitted: %v", bad, err)
		}
	}
	replaced := restored
	replacement := controlValue(jsonv2.Marshal(controlValue(NewInbox(inbox.At(2)))))
	if err := jsonv2.Unmarshal(replacement, &replaced); err != nil || replaced.Len() != 1 || string(controlValue(jsonv2.Marshal(restored))) != string(wire) {
		t.Fatalf("replacing one inbox changed a retained copy: %v", err)
	}
	mixed := controlValue(jsonv2.Marshal([]messageWire{
		{Signal: new(inbox.At(0).(Signal))},
		{Signal: new(inbox.At(0).(Signal)), Completion: new(inbox.At(1).(Completion))},
	}))
	if err := jsonv2.Unmarshal(mixed, &restored); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("signal and completion accepted together: %v", err)
	}
	if string(controlValue(jsonv2.Marshal(restored))) != string(wire) {
		t.Fatal("invalid message replaced the existing inbox")
	}
	for _, raw := range []string{`[{}]`, `[null]`, `[{"signal":null}]`, `[{"completion":{},"signal":{}}]`, `[{"opened":{}}]`} {
		if err := jsonv2.Unmarshal([]byte(raw), &restored); err == nil {
			t.Fatalf("unknown or mixed message accepted: %s", raw)
		}
	}
}

func TestEffectsAndTransitionsUseOneCurrentWireSchema(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	root := controlValue(ParseProcessID("root"))
	child := controlValue(root.Child(controlValue(ParseChildKey("child"))))
	signal := controlValue(NewSignal(SignalConfig{ID: controlValue(ParseSignalID("input")), Payload: controlValue(EncodePayload(1))}))
	effects := []Effect{
		controlValue(NewDispatcherEffect(controlValue(ParsePayload([]byte(`{}`))), replayNever)),
		controlValue(NewChildStartEffect(ChildSpec{Key: controlValue(ParseChildKey("child")), Program: program.Ref(), Input: controlValue(EncodePayload(0))})),
		controlValue(NewChildSignalEffect(child, signal)),
		controlValue(NewChildCancelEffect(child, "parent completed")),
	}
	for _, effect := range effects {
		wire := controlValue(jsonv2.Marshal(effect))
		var restored Effect
		if err := jsonv2.Unmarshal(wire, &restored); err != nil || !restored.Equal(effect) {
			t.Fatalf("effect wire %s: %v", wire, err)
		}
		transition := controlValue(Yield(0, []Effect{effect}, kernelWait()))
		wire = controlValue(jsonv2.Marshal(transition))
		var decoded Transition
		if err := jsonv2.Unmarshal(wire, &decoded); err != nil || !decoded.equal(transition) {
			t.Fatalf("transition wire %s: %v", wire, err)
		}
	}
	if spec, ok := effects[1].ChildStart(); !ok || spec.Program != program.Ref() || spec.Key.String() != "child" {
		t.Fatalf("child start declaration changed: %+v", spec)
	}
	if _, ok := effects[0].ChildStart(); ok {
		t.Fatal("Call was decoded as a child start")
	}
	call := string(controlValue(jsonv2.Marshal(effects[0])))
	cancel := string(controlValue(jsonv2.Marshal(effects[3])))
	mixed := strings.TrimSuffix(call, "}") + "," + strings.TrimPrefix(cancel, "{")
	original := effects[1]
	if err := jsonv2.Unmarshal([]byte(mixed), &original); !errors.Is(err, ErrInvalidEffect) || !original.Equal(effects[1]) {
		t.Fatalf("mixed effect changed the original operation or returned the wrong error: %v", err)
	}
	for _, raw := range []string{`{}`, `{"call":0,"child_start":{}}`, `{"operation":"wait","payload":{}}`, `{"child_signal":{"child":"root","signal":{}}}`, `{"child_cancel":{"child":"root","reason":" "}}`} {
		var effect Effect
		if err := jsonv2.Unmarshal([]byte(raw), &effect); err == nil {
			t.Fatalf("invalid Effect accepted: %s", raw)
		}
	}
	for _, raw := range []string{`{}`, `{"kind":"continue"}`, `{"kind":"continue","consumed":null}`, `{"kind":"continue","consumed":-1}`, `{"kind":"continue","consumed":0,"output":null}`, `{"kind":"checkpoint","consumed":0}`, `{"kind":"yield","consumed":0,"waits":[{}]}`, `{"kind":"fail","consumed":0}`} {
		var transition Transition
		if err := jsonv2.Unmarshal([]byte(raw), &transition); err == nil {
			t.Fatalf("invalid Transition accepted: %s", raw)
		}
	}
	if !controlValue(Continue(0)).equal(controlValue(Continue(0, []Effect{}...))) {
		t.Fatal("empty and absent effect lists changed the same transition")
	}
	var policy EffectPolicy
	if err := jsonv2.Unmarshal([]byte(`{"replay":"never"}`), &policy); err == nil {
		t.Fatal("a persisted policy omitted its capability declaration")
	}
	for _, raw := range []string{`{"replay":"never","required_capabilities":[]}`, `{"replay":"same_identity","required_capabilities":[]}`} {
		if err := jsonv2.Unmarshal([]byte(raw), &policy); err != nil || !policy.Valid() {
			t.Fatalf("valid policy rejected: %v", err)
		}
	}
}

func TestTransitionConstructionRejectsIncompleteDecisions(t *testing.T) {
	for _, test := range []struct {
		name string
		make func() (Transition, error)
	}{
		{"invalid effect", func() (Transition, error) { return Continue(0, Effect{}) }},
		{"invalid wait", func() (Transition, error) { return Yield(0, nil, Wait{}) }},
		{"repeated wait", func() (Transition, error) { return Yield(0, nil, kernelWait(), kernelWait()) }},
		{"absent output", func() (Transition, error) { return Complete(0, Payload{}) }},
		{"absent failure", func() (Transition, error) { return Fail(0, Failure{}) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			transition, err := test.make()
			if !errors.Is(err, ErrInvalidTransition) || transition.Valid() {
				t.Fatalf("incomplete decision was published: transition=%+v error=%v", transition, err)
			}
		})
	}
	for _, kind := range []TransitionKind{TransitionKindContinue, TransitionKindYield, TransitionKindComplete, TransitionKindFail} {
		if !kind.Valid() || kind.String() != string(kind) {
			t.Fatalf("valid transition vocabulary changed: %q", kind)
		}
	}
	if TransitionKindInvalid.Valid() || TransitionKind("retired").String() != "invalid" {
		t.Fatal("unknown transition became a public state")
	}
	failure := NewFailureClassification(FailureKindExecution, "test.failed").Failure("step rejected")
	decision := controlValue(Fail(2, failure))
	var restored Transition
	if err := jsonv2.Unmarshal(controlValue(jsonv2.Marshal(decision)), &restored); err != nil {
		t.Fatal(err)
	}
	if actual, ok := restored.Failure(); !ok || actual != failure || restored.Kind() != TransitionKindFail || restored.Consumed() != 2 {
		t.Fatal("failure transition lost its domain decision")
	}
	if _, err := jsonv2.Marshal(Transition{}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("zero transition encoded as a decision: %v", err)
	}
}

func TestCapabilityGrantsRejectMalformedAuthority(t *testing.T) {
	for _, name := range []string{"", "Read.files", " files.read", "files/read", "files read"} {
		if _, err := ParseCapability(name); !errors.Is(err, ErrInvalidCapability) {
			t.Fatalf("invalid authority %q admitted: %v", name, err)
		}
		var capability Capability
		if err := capability.UnmarshalText([]byte(name)); !errors.Is(err, ErrInvalidCapability) || capability.Valid() {
			t.Fatalf("invalid wire authority %q admitted: %v", name, err)
		}
	}
	if _, err := NewCapabilitySet(Capability{}); !errors.Is(err, ErrInvalidCapability) {
		t.Fatal("a zero capability became a grant")
	}
	read := controlValue(ParseCapability("files.read"))
	write := controlValue(ParseCapability("files.write"))
	grants := controlValue(NewCapabilitySet(write, read, read))
	if read.String() != "files.read" || grants.Contains(Capability{}) || !grants.Contains(read) || !grants.Contains(write) {
		t.Fatal("grant membership changed authority semantics")
	}
	values := grants.Values()
	values[0] = Capability{}
	if !grants.Contains(read) || string(controlValue(jsonv2.Marshal(grants))) != `["files.read","files.write"]` {
		t.Fatal("a grant view changed the compiled authority")
	}
	for _, wire := range []string{`null`, `{}`, `[null]`, `["invalid/name"]`, `["files.read","files.read"]`} {
		var restored CapabilitySet
		if err := jsonv2.Unmarshal([]byte(wire), &restored); err == nil {
			t.Fatalf("invalid persisted authority accepted: %s", wire)
		}
	}
}

func TestEffectPositionIsExactlyTheLocalSuffix(t *testing.T) {
	root := controlValue(ParseProcessID("owner/member"))
	for _, pos := range []EffectPosition{{Step: 1}, {Step: math.MaxUint64, Index: math.MaxUint32}} {
		id := pos.ID(root)
		encoded := controlValue(jsonv2.Marshal(pos))
		if id.Position() != pos || string(encoded) != `"`+strings.TrimPrefix(id.String(), root.String()+"/")+`"` {
			t.Fatalf("different positions for %v and %s", id, encoded)
		}
		var got EffectPosition
		if err := jsonv2.Unmarshal(encoded, &got); err != nil || got != pos {
			t.Fatalf("position %s decoded to %v: %v", encoded, got, err)
		}
	}
	for _, wire := range []string{`null`, `{}`, `"0/1"`, `"01/0"`, `"1"`, `"1/"`, `"1/01"`, `"other/1/2"`, `"1/4294967296"`} {
		previous := EffectPosition{Step: 42}
		got := previous
		if err := jsonv2.Unmarshal([]byte(wire), &got); err == nil || got != previous {
			t.Fatalf("invalid position %s set %v", wire, got)
		}
	}
}
