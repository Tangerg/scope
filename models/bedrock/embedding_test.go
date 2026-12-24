package bedrock

import (
	jsonv2 "encoding/json/v2"
	"testing"
)

func TestDecodeCohereFloatEmbeddings(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"default float response", `[[0.1,0.2],[0.3,0.4]]`},
		{"embeddings by type", `{"float":[[0.1,0.2],[0.3,0.4]],"int8":[[1,2],[3,4]]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var vectors cohereFloatEmbeddings
			if err := jsonv2.Unmarshal([]byte(test.raw), &vectors); err != nil {
				t.Fatal(err)
			}
			if len(vectors) != 2 || len(vectors[0]) != 2 {
				t.Fatalf("vectors = %#v", vectors)
			}
		})
	}
	var vectors cohereFloatEmbeddings
	if err := jsonv2.Unmarshal([]byte(`{"int8":[[1,2]]}`), &vectors); err == nil {
		t.Fatal("accepted a Cohere response without float vectors")
	}
}
