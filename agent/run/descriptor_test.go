package run

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"runtime"
	"sync"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func TestDescriptorOwnsContractAndValidatesValues(t *testing.T) {
	descriptor := testDescriptor(t)
	if !descriptor.Valid() || !descriptor.Digest().Valid() {
		t.Fatalf("descriptor is not valid: %+v", descriptor)
	}
	if _, err := descriptor.AdmitInput(controlValue(EncodePayload(wireFixture{Message: "hello"}))); err != nil {
		t.Fatal(err)
	}
	if _, err := descriptor.AdmitOutput(controlValue(ParsePayload([]byte(`{"message":false}`)))); !errors.Is(err, ErrInvalidPayload) {
		t.Fatalf("AdmitOutput error = %v, want ErrInvalidPayload", err)
	}
	config := descriptorConfig(t)
	config.OutputSchema = controlValue(jsonschema.For[struct {
		Count int `json:"count"`
	}]())
	if controlValue(NewDescriptor(config)).Digest() == descriptor.Digest() {
		t.Fatal("descriptor digest did not change with output schema")
	}
}

func TestDescriptorDigestFollowsItsContract(t *testing.T) {
	descriptor := testDescriptor(t)
	data, err := jsonv2.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Descriptor
	if unmarshalErr := jsonv2.Unmarshal(data, &decoded); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	if decoded.Digest() != descriptor.Digest() {
		t.Fatalf("decoded digest = %q, want %q", decoded.Digest(), descriptor.Digest())
	}

	var wire map[string]any
	if unmarshalErr := jsonv2.Unmarshal(data, &wire); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	wire["description"] = "Changed descriptor."
	changed := controlValue(jsonv2.Marshal(wire))
	if err := jsonv2.Unmarshal(changed, &decoded); err != nil || decoded.Digest() == descriptor.Digest() {
		t.Fatalf("changed contract kept its digest: %v", err)
	}
	wire["description"], wire["digest"] = descriptor.Description(), descriptor.Digest().String()
	stored := controlValue(jsonv2.Marshal(wire))
	if err := jsonv2.Unmarshal(stored, &decoded); !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("stored descriptor digest error = %v, want ErrInvalidDescriptor", err)
	}
}

func TestDescriptorRejectsInvalidIdentity(t *testing.T) {
	valid := descriptorConfig(t)
	for name, mutate := range map[string]func(*DescriptorConfig){
		"empty name":        func(config *DescriptorConfig) { config.Name = "" },
		"uppercase name":    func(config *DescriptorConfig) { config.Name = "Chat" },
		"empty description": func(config *DescriptorConfig) { config.Description = "" },
	} {
		t.Run(name, func(t *testing.T) {
			config := valid
			mutate(&config)
			if _, err := NewDescriptor(config); !errors.Is(err, ErrInvalidDescriptor) {
				t.Fatalf("NewDescriptor error = %v, want ErrInvalidDescriptor", err)
			}
		})
	}
}

func testDescriptor(t *testing.T) Descriptor {
	t.Helper()
	descriptor, err := NewDescriptor(descriptorConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	return descriptor
}

func descriptorConfig(t *testing.T) DescriptorConfig {
	t.Helper()
	inputSchema, err := jsonschema.For[wireFixture]()
	if err != nil {
		t.Fatal(err)
	}
	outputSchema, err := jsonschema.For[wireFixture]()
	if err != nil {
		t.Fatal(err)
	}
	return DescriptorConfig{
		Name:         "interaction.chat",
		Description:  "Runs one model and tool interaction.",
		InputSchema:  inputSchema,
		OutputSchema: outputSchema,
	}
}

func TestDescriptorDecodingEnforcesConstructionRules(t *testing.T) {
	descriptor := controlValue(NewDescriptor(descriptorConfig(t)))
	for _, description := range []string{" leading", "", "trailing "} {
		wire := descriptorConfig(t)
		wire.SignalSchema = descriptor.SignalSchema()
		wire.Description = description
		data, err := jsonv2.Marshal(wire)
		if err != nil {
			t.Fatal(err)
		}
		decoded := descriptor
		if err := jsonv2.Unmarshal(data, &decoded); !errors.Is(err, ErrInvalidDescriptor) {
			t.Fatalf("decode description %q: %v", description, err)
		}
		if !decoded.Valid() || decoded.Digest() != descriptor.Digest() {
			t.Fatal("failed decoding changed the valid descriptor")
		}
	}
	if (Descriptor{}).Valid() {
		t.Fatal("zero Descriptor is valid")
	}
}

func TestDescriptorSignalContractIsFrozenAndRequiredOnWire(t *testing.T) {
	config := descriptorConfig(t)
	rejecting := controlValue(NewDescriptor(config))
	input := controlValue(EncodePayload(wireFixture{Message: "hello"}))
	if _, err := rejecting.AdmitSignal(input); !errors.Is(err, ErrSignalRejected) {
		t.Fatalf("default Signal admission=%v", err)
	}
	config.SignalSchema = config.InputSchema
	accepting := controlValue(NewDescriptor(config))
	if accepting.Digest() == rejecting.Digest() {
		t.Fatal("signal policy is absent from descriptor identity")
	}
	if _, err := accepting.AdmitSignal(input); err != nil {
		t.Fatal(err)
	}
	if _, err := accepting.AdmitSignal(controlValue(EncodePayload(42))); !errors.Is(err, ErrSignalRejected) {
		t.Fatalf("invalid Signal admission=%v", err)
	}
	data := controlValue(jsonv2.Marshal(accepting))
	if accepting.Digest() != ComputeDigest(data) {
		t.Fatal("descriptor identity differs from its wire contract")
	}
	var restored Descriptor
	if err := jsonv2.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.AdmitSignal(input); restored.Digest() != accepting.Digest() || err != nil {
		t.Fatal("signal contract changed on round trip")
	}
	var wire map[string]json.RawMessage
	if err := jsonv2.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	delete(wire, "signal_schema")
	if err := jsonv2.Unmarshal(controlValue(jsonv2.Marshal(wire)), &restored); !errors.Is(err, ErrInvalidDescriptor) {
		t.Fatalf("missing signal contract accepted: %v", err)
	}
}

func TestAdmissionIsLocalToOneImmutableValueAndContract(t *testing.T) {
	d := kernelDescriptor(t, "test.admission")
	input := controlValue(d.EncodeInput(7))
	answer := controlValue(d.DecodeOutput[Payload](input))
	signal := controlValue(d.AdmitSignal(answer))
	wait := kernelWait()
	accepted := controlValue(wait.AdmitAnswer(signal))
	if !input.Equal(accepted) || input.digest() != accepted.digest() || string(controlValue(jsonv2.Marshal(accepted))) != "7" {
		t.Fatal("admission changed the wire identity")
	}
	different := jsonschema.MustParse([]byte(`{"type":"integer","maximum":6}`))
	wait.AnswerSchema = different
	if v, err := wait.AdmitAnswer(accepted); !errors.Is(err, ErrSignalRejected) || v.Valid() {
		t.Fatalf("changed wait reused an unrelated contract: %v", err)
	}
	wait.AnswerSchema = d.InputSchema()
	wait.MaxAnswerBytes = 1
	if _, err := wait.AdmitAnswer(controlValue(d.EncodeInput(77))); !errors.Is(err, ErrSignalRejected) {
		t.Fatalf("checked answer bypassed the new byte limit: %v", err)
	}
	overwritten := accepted
	if err := jsonv2.Unmarshal([]byte(`"new value"`), &overwritten); err != nil {
		t.Fatal(err)
	}
	if v, err := d.AdmitInput(overwritten); !errors.Is(err, ErrInvalidPayload) || v.Valid() {
		t.Fatalf("overwriting a checked value retained its old admission: %v", err)
	}
	if got := controlValue(accepted.Decode[int]()); got != 7 {
		t.Fatal("overwriting a copy changed the original")
	}
	if v, err := accepted.CheckedAgainst(jsonschema.Schema{}); !errors.Is(err, jsonschema.ErrInvalid) || v.Valid() {
		t.Fatalf("zero schema admitted value: %v", err)
	}
}

func TestAdmissionDoesNotKeepValidatorsAlive(t *testing.T) {
	value, witness := checkWithTransientContract(t)
	runtime.GC()
	runtime.GC()
	if witness.Value().Valid() {
		t.Fatal("retaining a payload pinned its validator")
	}
	if got := controlValue(value.Decode[int]()); got != 7 {
		t.Fatal("collecting a validator changed the payload")
	}
	small := jsonschema.MustParse([]byte(`{"type":"integer","maximum":6}`))
	if v, err := value.CheckedAgainst(small); !errors.Is(err, jsonschema.ErrValidation) || v.Valid() {
		t.Fatalf("stale admission survived collection: %v", err)
	}
	runtime.KeepAlive(value)
}

func checkWithTransientContract(t *testing.T) (Payload, jsonschema.WeakSchema) {
	t.Helper()
	contract := jsonschema.MustParse([]byte(`{"title":"short lived","type":"integer","minimum":7}`))
	v := controlValue(controlValue(EncodePayload(7)).CheckedAgainst(contract))
	return v, contract.Weak()
}

func TestAdmissionCopiesCanUseDifferentContractsConcurrently(t *testing.T) {
	input := controlValue(kernelDescriptor(t, "test.parallel").EncodeInput(7))
	lower := jsonschema.MustParse([]byte(`{"minimum":7}`))
	higher := jsonschema.MustParse([]byte(`{"minimum":8}`))
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			for range 20 {
				checked, err := input.CheckedAgainst(lower)
				if err != nil || !checked.Equal(input) {
					t.Errorf("lost valid admission: %v", err)
					return
				}
				if _, err = checked.CheckedAgainst(higher); !errors.Is(err, jsonschema.ErrValidation) {
					t.Errorf("different contract accepted: %v", err)
					return
				}
			}
		})
	}
	group.Wait()
}
