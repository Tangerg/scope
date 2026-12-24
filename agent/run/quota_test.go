package run

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"math"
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
	schema := must(jsonschema.For[Quota]())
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

func TestBudgetCoversEachDimensionOnItsOwn(t *testing.T) {
	finite := Budget{Steps: NewQuota(10), Effects: NewQuota(10), Messages: NewQuota(10)}
	child := Budget{Steps: NewQuota(3), Effects: NewQuota(4), Messages: NewQuota(5)}
	for _, test := range []struct {
		name            string
		budget, granted Budget
		usage           Usage
		reserved        uint64
		want            bool
	}{
		{name: "finite grant", budget: finite, granted: child, want: true},
		{name: "unlimited grant", budget: finite, granted: Budget{}},
		{name: "finite grant of an unlimited Budget", granted: child, want: true},
		{name: "unlimited grant of an unlimited Budget", want: true},
		{name: "finite grant of the only finite dimension", budget: Budget{Effects: NewQuota(10)}, granted: Budget{Effects: NewQuota(4)}, want: true},
		{name: "unlimited grant of the only finite dimension", budget: Budget{Effects: NewQuota(10)}, granted: Budget{}},
		{name: "all that is left", budget: finite, granted: child, usage: Usage{CommittedSteps: 7, PreparedEffects: 6, AcceptedMessages: 2}, reserved: 3, want: true},
		{name: "one Step too many", budget: finite, granted: child, usage: Usage{CommittedSteps: 8}},
		{name: "one Effect too many", budget: finite, granted: child, usage: Usage{PreparedEffects: 7}},
		{name: "one message too many", budget: finite, granted: child, usage: Usage{AcceptedMessages: 2}, reserved: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.budget.covers(test.usage, test.granted, test.reserved); got != test.want {
				t.Fatalf("covers() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestGrantsNeverAddUpToLess(t *testing.T) {
	first := Budget{Steps: NewQuota(math.MaxUint64 - 1), Effects: NewQuota(4), Messages: NewQuota(3)}
	second := Budget{Steps: NewQuota(1), Messages: NewQuota(2)}
	total := Budget{Steps: NewQuota(math.MaxUint64), Messages: NewQuota(5)}
	if first.add(second) != total || second.add(first) != total {
		t.Fatalf("the grants add up to %+v, want %+v", first.add(second), total)
	}
	if overflow := total.add(Budget{Steps: NewQuota(1), Messages: NewQuota(0)}); overflow != (Budget{Messages: NewQuota(5)}) {
		t.Fatalf("a sum beyond the counter is %+v", overflow)
	}
}

func TestBudgetUsesOneStrictRepresentation(t *testing.T) {
	budget := Budget{Steps: NewQuota(5), Effects: NewQuota(7), Messages: NewQuota(9)}
	var decoded Budget
	if err := jsonv2.Unmarshal(must(jsonv2.Marshal(budget)), &decoded); err != nil || decoded != budget {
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
