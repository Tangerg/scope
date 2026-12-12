package jsonschema_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/jsonschema"
)

type concurrentModel struct{}

var projections atomic.Int32

func (concurrentModel) JSONSchemaModel() any {
	projections.Add(1)
	return searchArguments{}
}

func TestForSharesOneDerivationWithConcurrentCallers(t *testing.T) {
	start := make(chan struct{})
	var callers sync.WaitGroup
	for range 24 {
		callers.Go(func() {
			<-start
			schema, err := jsonschema.For[concurrentModel]()
			if err != nil {
				t.Error(err)
				return
			}
			raw := append([]byte(" \n"), schema.JSON()...)
			restored, err := jsonschema.Parse(raw)
			if err != nil || !schema.Equal(restored) {
				t.Errorf("formatted contract changed: %v", err)
				return
			}
			raw[2] = '['
			if err := restored.Validate([]byte(`{"query":"q","limit":1}`)); err != nil {
				t.Errorf("input changed the shared contract: %v", err)
			}
			if err := restored.Validate([]byte(`{"query":"q","limit":1.25}`)); !errors.Is(err, jsonschema.ErrValidation) {
				t.Errorf("accepted fractional limit: %v", err)
			}
		})
	}
	close(start)
	callers.Wait()
	if got := projections.Load(); got != 1 {
		t.Fatalf("projected the same model %d times", got)
	}
}
