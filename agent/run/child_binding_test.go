package run

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStaticChildrenRequireOneBindingPerReference(t *testing.T) {
	build := kernelRuntime(t, Config{}).Build()
	child := BindingConfig{
		Definition: &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.child")},
		Dispatcher: succeedingDispatcher(&dispatchJournal{}),
		Revision:   "one",
	}
	first := must(build.Bind[int, int](child))
	independent := must(build.Bind[int, int](child))
	child.Revision = "two"
	revised := must(build.Bind[int, int](child))
	parent := &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.parent")}
	bind := func(children ...Program[Payload, Payload]) (Program[int, int], error) {
		return build.Bind[int, int](BindingConfig{Definition: parent, Children: children, Revision: "parent"})
	}

	if first.Ref() != independent.Ref() {
		t.Fatal("binding the same declaration twice changed its reference")
	}
	if program, err := bind(first.Erase(), revised.Erase(), independent.Erase()); !errors.Is(err, ErrInvalidProgram) || program.Valid() {
		t.Fatalf("independent bindings for one child reference accepted: valid=%t err=%v", program.Valid(), err)
	}
	copied := first
	original := must(bind(first.Erase(), revised.Erase()))
	repeated := must(bind(revised.Erase(), copied.Erase(), first.Erase().Erase()))
	if original.Ref() != repeated.Ref() {
		t.Fatal("reordering or repeating a binding changed the parent reference")
	}
}

func TestStaticChildDispatchIsLocalToEachParent(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	parent := func(journal *dispatchJournal) Program[int, int] {
		child := lifecycleCallProgram(t, runtime, replayNever, succeedingDispatcher(journal))
		return treeFixtureParent(t, runtime, false, Budget{}, child.Erase(), child.Erase())
	}
	var a, b dispatchJournal
	first, second := parent(&a), parent(&b)
	if first.Ref() != second.Ref() {
		t.Fatal("a dispatcher changed the parent reference")
	}
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	check := func(program Program[int, int], wantA, wantB int) {
		t.Helper()
		exits := must(runtime.Run(ctx, program, 0))
		left, right := len(a.snapshot()), len(b.snapshot())
		if exits != 2 || left != wantA || right != wantB {
			t.Fatalf("exits=%d calls=(%d, %d), want 2 exits and (%d, %d) calls", exits, left, right, wantA, wantB)
		}
	}
	check(first, 2, 0)
	check(second, 2, 2)
}

func TestStaticChildrenResolveDistinctRevisions(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	first := newTypedFixtureDefinition[int](t, "test.leaf")
	second := newTypedFixtureDefinition[int](t, "test.leaf")
	one := must(runtime.Build().Bind[int, int](BindingConfig{Definition: first, Revision: "one"}))
	two := must(runtime.Build().Bind[int, int](BindingConfig{Definition: second, Revision: "two"}))
	parent := treeFixtureParent(t, runtime, false, Budget{}, two.Erase(), one.Erase(), two.Erase())

	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	exits, err := runtime.Run(ctx, parent, 0)
	if err != nil || exits != 3 || first.starts != 1 || second.starts != 2 {
		t.Fatalf("exits=%d starts=(%d, %d) err=%v", exits, first.starts, second.starts, err)
	}
}

func TestChildResolutionRejectsWrongResolverRevision(t *testing.T) {
	var child Program[int, int]
	var resolutions int
	runtime := kernelRuntime(t, Config{ProgramResolver: recoveryResolver(func(ProgramRef) (Program[Payload, Payload], error) {
		resolutions++
		return child.Erase(), nil
	})})
	leaf := newTypedFixtureDefinition[int](t, "test.leaf")
	child = must(runtime.Build().Bind[int, int](BindingConfig{Definition: leaf, Revision: "one"}))
	requested := must(runtime.Build().Bind[int, int](BindingConfig{Definition: leaf, Revision: "two"})).Ref()
	spec := ChildSpec{Key: must(ParseChildKey("leaf")), Program: requested, Input: must(EncodePayload(1))}
	runRejectedChild(t, runtime, child.Erase(), spec, failureChildRequestInvalid)
	if leaf.starts != 0 || resolutions != 1 {
		t.Fatalf("mismatched child: starts=%d resolutions=%d", leaf.starts, resolutions)
	}
}

func TestChildAdmissionFollowsThePayloadAndTheResolvedContract(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	ints := newTypedFixtureDefinition[int](t, "test.ints")
	numbers := must(runtime.Build().Bind[int, int](BindingConfig{Definition: ints, Revision: "r1"}))
	text := newTypedFixtureDefinition[string](t, "test.string")
	words := must(runtime.Build().Bind[string, string](BindingConfig{Definition: text, Revision: "r1"}))
	key := must(ParseChildKey("leaf"))
	valid := must((ChildBinding{Program: numbers.Erase()}).Spec(key, must(EncodePayload(1))))
	t.Run("different target", func(t *testing.T) {
		spec := valid
		spec.Program = words.Ref()
		runRejectedChild(t, runtime, words.Erase(), spec, failureChildRequestInvalid)
	})
	t.Run("different value", func(t *testing.T) {
		spec := valid
		spec.Input = must(words.Descriptor().EncodeInput("not an integer"))
		runRejectedChild(t, runtime, numbers.Erase(), spec, failureChildRequestInvalid)
	})
	if ints.starts != 0 || text.starts != 0 {
		t.Fatalf("mismatched contract reached Start: %d integer and %d string starts", ints.starts, text.starts)
	}
}

func TestARejectedStartNamesTheGrantItsParentLacks(t *testing.T) {
	runtime := kernelRuntime(t, Config{Budget: Budget{Steps: NewQuota(8)}})
	child := newTypedFixtureDefinition[int](t, "test.child")
	program := must(runtime.Build().Bind[int, int](BindingConfig{Definition: child, Revision: "one"})).Erase()
	valid := must((ChildBinding{Program: program}).Spec(must(ParseChildKey("child")), must(EncodePayload(1))))
	for name, test := range map[string]struct {
		change func(*ChildSpec)
		want   FailureClassification
	}{
		"capability": {func(c *ChildSpec) { c.Capabilities = must(NewCapabilitySet(must(ParseCapability("test.write")))) }, ErrCapabilityDenied.Classification()},
		"budget":     {func(c *ChildSpec) { c.Budget.Steps = NewQuota(9) }, ErrResourceLimitExceeded.Classification()},
	} {
		t.Run(name, func(t *testing.T) {
			spec := valid
			test.change(&spec)
			runRejectedChild(t, runtime, program, spec, test.want)
		})
	}
	if child.starts != 0 {
		t.Fatalf("a refused child started %d times", child.starts)
	}
}

func runRejectedChild(t *testing.T, runtime *Runtime, child Program[Payload, Payload], spec ChildSpec, want FailureClassification) {
	t.Helper()
	start := must(NewChildStartEffect(spec))
	parent := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.parent"), step: func(_ context.Context, turn Turn) (Transition, error) {
		if turn.Step == 1 {
			return Yield([]Effect{start})
		}
		rejection, ok := turn.Inbox.Messages()[0].(StartRejection)
		child, err := turn.Process.Child(spec.Key)
		if !ok || err != nil || rejection.Child != child || rejection.Failure.Classification() != want {
			return Transition{}, errors.New("expected a rejected child start")
		}
		return Complete(must(EncodePayload(0)))
	}}
	program := must(runtime.Build().Bind[int, int](BindingConfig{
		Definition: parent, Children: []Program[Payload, Payload]{child}, Revision: "parent", Configuration: spec,
	}))
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	if _, err := runtime.Run(ctx, program, 0); err != nil {
		t.Fatal(err)
	}
}

func TestChildBindingFreezesAuthorityIntoAnAdmittedChildSpec(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	program := treeFixtureProgram(t, runtime, 0, false, false, Budget{})
	capabilities := must(NewCapabilitySet(must(ParseCapability("test.read"))))
	binding := ChildBinding{Program: program.Erase(), Timeout: time.Minute, Budget: Budget{Steps: NewQuota(3)}, Capabilities: capabilities}
	key := must(ParseChildKey("child"))
	input := must(EncodePayload(1))
	spec := must(binding.Spec(key, input))
	binding.Timeout, binding.Budget.Steps = time.Hour, NewQuota(9)
	binding.Capabilities = CapabilitySet{}
	if !spec.Valid() || spec.Key != key || spec.Program != program.Ref() || spec.Timeout != time.Minute || spec.Budget.Steps != NewQuota(3) || !spec.Capabilities.Allows(capabilities) || !spec.Input.Equal(input) {
		t.Fatal("child specification retained mutable binding authority")
	}
	for _, test := range []struct {
		name    string
		binding ChildBinding
		key     ChildKey
		input   Payload
	}{
		{"missing binding", ChildBinding{}, key, input},
		{"negative timeout", ChildBinding{Program: program.Erase(), Timeout: -1}, key, input},
		{"missing identity", binding, ChildKey{}, input},
		{"missing input", binding, key, Payload{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := test.binding.Spec(test.key, test.input); !errors.Is(err, ErrInvalidChildStart) {
				t.Fatal(err)
			}
		})
	}
	if _, err := binding.Spec(key, must(EncodePayload("wrong contract"))); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("child binding bypassed its declared input contract: %v", err)
	}
}

func TestDeclaredChildBindingIdentifiesTheProgramAndItsGrant(t *testing.T) {
	runtime := kernelRuntime(t, Config{})
	child := treeFixtureProgram(t, runtime, 0, false, false, Budget{}).Erase()
	other := treeFixtureProgram(t, runtime, 1, false, false, Budget{}).Erase()
	read := must(NewCapabilitySet(must(ParseCapability("test.read"))))
	parent := func(binding ChildBinding) ProgramRef {
		return must(runtime.Build().Bind[int, int](BindingConfig{
			Definition:    &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.parent")},
			Children:      []Program[Payload, Payload]{child, other},
			Configuration: binding,
		})).Ref()
	}
	granted := ChildBinding{Program: child, Timeout: time.Minute, Budget: Budget{Steps: NewQuota(3)}, Capabilities: read}
	original := parent(granted)
	if original != parent(granted) {
		t.Fatal("declaring one binding twice changed the parent reference")
	}
	for name, changed := range map[string]ChildBinding{
		"program":      {Program: other, Timeout: granted.Timeout, Budget: granted.Budget, Capabilities: read},
		"timeout":      {Program: child, Budget: granted.Budget, Capabilities: read},
		"budget":       {Program: child, Timeout: granted.Timeout, Budget: Budget{Steps: NewQuota(4)}, Capabilities: read},
		"capabilities": {Program: child, Timeout: granted.Timeout, Budget: granted.Budget},
	} {
		if parent(changed) == original {
			t.Errorf("changing the child's %s kept the parent reference", name)
		}
	}
	if _, err := runtime.Build().Bind[int, int](BindingConfig{
		Definition:    &treeFixtureDefinition{descriptor: kernelDescriptor(t, "test.parent")},
		Configuration: ChildBinding{},
	}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("an unbound child was declared: %v", err)
	}
}
