package run

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

func ExampleQuota() {
	unlimited := Quota{}
	finite := NewQuota(3)
	zero := NewQuota(0)
	fmt.Println(unlimited.Allows(10001), finite.Allows(2, 1), finite.Allows(3, 1), zero.Allows(1))
	// Output: true true false false
}

func TestQuotaPreservesUnlimitedFiniteAndZero(t *testing.T) {
	schema := controlValue(jsonschema.For[Quota]())
	for _, test := range []struct {
		name      string
		quota     Quota
		wire      string
		allowsOne bool
	}{
		{"unlimited", Quota{}, `{"maximum":null}`, true},
		{"zero", NewQuota(0), `{"maximum":0}`, false},
		{"finite", NewQuota(3), `{"maximum":3}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := jsonv2.Marshal(test.quota)
			if err != nil || string(encoded) != test.wire {
				t.Fatalf("encoding=%s error=%v", encoded, err)
			}
			if validateErr := schema.Validate(encoded); validateErr != nil {
				t.Fatalf("quota schema rejected its encoding: %v", validateErr)
			}
			var restored Quota
			if err := jsonv2.Unmarshal(encoded, &restored); err != nil || restored != test.quota {
				t.Fatalf("round trip=%+v error=%v", restored, err)
			}
			if restored.Allows(1) != test.allowsOne {
				t.Fatal("quota changed its bound")
			}
		})
	}
	for _, data := range []string{`0`, `null`, `{}`, `{"maximum":-1}`, `{"maximum":1,"extra":true}`, `{"maximum":18446744073709551616}`} {
		var quota Quota
		if err := jsonv2.Unmarshal([]byte(data), &quota); err == nil {
			t.Fatalf("invalid quota accepted: %s", data)
		}
	}
	if !NewQuota(^uint64(0)).Allows(^uint64(0)-1, 1) || NewQuota(^uint64(0)).Allows(^uint64(0), 1) {
		t.Fatal("finite quota arithmetic overflowed")
	}
	if !(Quota{}).Allows(^uint64(0), ^uint64(0)) {
		t.Fatal("unlimited quota became a machine-sized budget")
	}
}

func TestBudgetAllocationIsIndependentPerDimension(t *testing.T) {
	finite := Budget{Steps: NewQuota(10), Effects: NewQuota(10), Messages: NewQuota(10)}
	child := Budget{Steps: NewQuota(3), Effects: NewQuota(4), Messages: NewQuota(5)}
	for _, test := range []struct {
		name          string
		parent, child Budget
		debit         allocation
		allowed       bool
	}{
		{"finite finite", finite, child, allocation{Steps: 3, Effects: 4, Messages: 5}, true},
		{"unlimited finite", Budget{}, child, allocation{}, true},
		{"unlimited unlimited", Budget{}, Budget{}, allocation{}, true},
		{"finite unlimited", finite, Budget{}, allocation{}, false},
		{"mixed", Budget{Effects: NewQuota(10)}, Budget{Effects: NewQuota(4)}, allocation{Effects: 4}, true},
		{"mixed escalation", Budget{Effects: NewQuota(10)}, Budget{}, allocation{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			debit, ok := test.parent.allocate(allocation{}, test.child)
			if ok != test.allowed || ok && debit != test.debit {
				t.Fatalf("debit=%+v allowed=%t", debit, ok)
			}
		})
	}
	total, fits := finite.allocate(allocation{Steps: 1}, child)
	if !fits || !finite.covers(Usage{CommittedSteps: 6}, total, 5) {
		t.Fatal("prepared parent work was not reserved at the exact boundary")
	}
	if finite.covers(Usage{CommittedSteps: 7}, total, 0) || finite.covers(Usage{}, total, 6) {
		t.Fatal("parent spent granted steps or reserved messages twice")
	}
}

func TestChildGrantsAccumulateOnlyWithinEachFiniteQuota(t *testing.T) {
	budget := Budget{Steps: NewQuota(^uint64(0)), Messages: NewQuota(5)}
	first := Budget{Steps: NewQuota(^uint64(0) - 1), Messages: NewQuota(3)}
	second := Budget{Steps: NewQuota(1), Effects: NewQuota(^uint64(0)), Messages: NewQuota(2)}
	granted, ok := budget.allocate(allocation{}, first)
	if !ok {
		t.Fatal("first grant rejected")
	}
	total, ok := budget.allocate(granted, second)
	if !ok || total != (allocation{Steps: ^uint64(0), Messages: 5}) {
		t.Fatalf("exact grant=%+v allowed=%t", total, ok)
	}
	for _, extra := range []Budget{
		{Steps: NewQuota(1), Messages: NewQuota(0)},
		{Steps: NewQuota(0), Messages: NewQuota(1)},
	} {
		if invalid, allowed := budget.allocate(total, extra); allowed || invalid != (allocation{}) {
			t.Fatalf("excess grant=%+v allowed=%t", invalid, allowed)
		}
	}
}

func TestBudgetUsesOneStrictRepresentation(t *testing.T) {
	budget := Budget{Steps: NewQuota(5), Effects: NewQuota(7), Messages: NewQuota(9)}
	var decoded Budget
	if err := jsonv2.Unmarshal(controlValue(jsonv2.Marshal(budget)), &decoded); err != nil || decoded != budget {
		t.Fatalf("budget round trip=%+v, %v", decoded, err)
	}
	unlimited := `{"maximum":null}`
	for _, data := range []string{
		`{"steps":` + unlimited + `,"effects":` + unlimited + `}`,
		`{"steps":` + unlimited + `,"effects":` + unlimited + `,"messages":` + unlimited + `,"extra":1}`,
	} {
		if err := jsonv2.Unmarshal([]byte(data), &decoded); err == nil {
			t.Fatalf("incomplete or competing budget accepted: %s", data)
		}
	}
}
