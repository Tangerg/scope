package run

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"
)

func TestFailureNormalizesDynamicTextButDecodesStrictly(t *testing.T) {
	failure, err := NewFailure(FailureKindExecution, "step.failed", " failure: \xff\n")
	if err != nil || failure.Message() != "failure: \ufffd" {
		t.Fatalf("NewFailure = %q, %v", failure.Message(), err)
	}
	for _, message := range []string{` failure`, `failure: \u0000\n`, ``} {
		var decoded Failure
		data := `{"kind":"execution","code":"step.failed","message":"` + message + `"}`
		if err := jsonv2.Unmarshal([]byte(data), &decoded); !errors.Is(err, ErrInvalidFailure) {
			t.Fatalf("decoded unnormalized message %q: %v", message, err)
		}
	}
}

func TestFailureOwnsTerminationClassificationAndDiagnostic(t *testing.T) {
	for _, kind := range []FailureKind{FailureKindExecution, FailureKindContract, FailureKindExternal, FailureKindPanic} {
		t.Run(string(kind), func(t *testing.T) {
			failure, err := NewFailure(kind, "step.failed", "failure")
			if err != nil {
				t.Fatal(err)
			}
			data, err := jsonv2.Marshal(failure.termination())
			if err != nil {
				t.Fatal(err)
			}
			failureJSON, err := jsonv2.Marshal(failure)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != `{"failure":`+string(failureJSON)+`}` {
				t.Fatalf("termination duplicates failure facts: %s", data)
			}
			var restored Termination
			if restoreErr := jsonv2.Unmarshal(data, &restored); restoreErr != nil {
				t.Fatal(restoreErr)
			}
			if restored.Status() != StatusFailed || restored.Cause() != kind.terminationCause() || restored.Reason() != failure.Message() {
				t.Fatalf("restored failure changed: %+v", restored)
			}
			for _, wire := range []terminationWire{
				{Cause: kind.terminationCause(), Failure: &failure},
				{Reason: failure.Message(), Failure: &failure},
				{Cause: TerminationCauseCompletion, Failure: &failure},
			} {
				wireData, marshalErr := jsonv2.Marshal(wire)
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				if restoreErr := jsonv2.Unmarshal(wireData, &restored); !errors.Is(restoreErr, errInvalidTermination) {
					t.Fatalf("accepted duplicate terminal facts %s: %v", wireData, restoreErr)
				}
			}
		})
	}
}

func TestTerminationRestorationEnforcesReasonBounds(t *testing.T) {
	for name, reason := range map[string]string{
		"whitespace": " reason ",
		"too long":   strings.Repeat("a", 4097),
	} {
		t.Run(name, func(t *testing.T) {
			for _, wire := range []terminationWire{
				{Cause: TerminationCauseHostCancellation, Reason: reason},
				{Cause: TerminationCauseRuntimeKill, Reason: reason},
			} {
				data, err := jsonv2.Marshal(wire)
				if err != nil {
					t.Fatal(err)
				}
				var restored Termination
				if err := jsonv2.Unmarshal(data, &restored); !errors.Is(err, errInvalidTermination) {
					t.Errorf("restore %s = %v, want invalid termination", wire.Cause, err)
				}
			}
		})
	}
}

func TestDeclaredClassificationsMatchRecordedFailures(t *testing.T) {
	declared := NewFailureClassification(FailureKindExternal, "strategy.model.rejected")
	recorded, err := NewFailure(FailureKindExternal, "strategy.model.rejected", "model rejected")
	if err != nil {
		t.Fatal(err)
	}
	if recorded.Classification() != declared {
		t.Fatalf("recorded %+v does not match declared %+v", recorded.Classification(), declared)
	}
	sentinel := NewClassifiedError(FailureKindExternal, "strategy.model.invalid", "strategy: invalid model")
	if sentinel.Classification() != NewFailureClassification(FailureKindExternal, "strategy.model.invalid") {
		t.Fatalf("sentinel classification = %+v", sentinel.Classification())
	}
	for name, declare := range map[string]func(){
		"missing kind": func() { NewFailureClassification(FailureKindInvalid, "strategy.model.rejected") },
		"invalid code": func() { NewFailureClassification(FailureKindExternal, "Strategy Rejected") },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if err, _ := recover().(error); !errors.Is(err, ErrInvalidFailure) {
					t.Fatalf("panic = %v, want ErrInvalidFailure", err)
				}
			}()
			declare()
		})
	}
}
