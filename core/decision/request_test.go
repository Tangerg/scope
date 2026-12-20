package decision_test

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

func FuzzRequestKeepsAdmittedQuestions(f *testing.F) {
	f.Add([]byte(`{"input":{"n":9007199254740993},"questions":[{"name":"a","predicate":{"yes":"yes"}}]}`))
	f.Add([]byte(`{"input":"x","questions":[{"name":"a","choice":{"options":{"y":"yes"}}},{"name":"b","score":{"levels":["low","high"]}}],"options":{"model":"custom"}}`))
	f.Add([]byte(`{"input":[],"questions":[{"name":"a","predicate":{"no":"no"}},{"name":"a","predicate":{"yes":"yes"}}]}`))
	f.Add([]byte(`{"input":"0","questions":[{"name":"0","choice":{"options":{"0":"000"}}}]}0`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		// A stream can contain a second value. Only the document boundary
		// owns the trailing input and must discard a partial result.
		document, documentErr := jsoncodec.Unmarshal[decision.Request](raw)
		if documentErr != nil && !reflect.DeepEqual(document, decision.Request{}) {
			t.Fatal("invalid document exposed a partial request")
		}
		request := decisionRequest()
		if err := jsonv2.UnmarshalDecode(jsontext.NewDecoder(bytes.NewReader(raw)), &request); err != nil {
			if documentErr == nil || !reflect.DeepEqual(request, decisionRequest()) {
				t.Fatal("failed decoding replaced the request")
			}
			return
		}
		if (documentErr == nil) != jsontext.Value(raw).IsValid() || documentErr == nil && !reflect.DeepEqual(document, request) {
			t.Fatal("document and first admitted request disagree")
		}
		if err := request.Validate(); err != nil || request.QuestionCount() == 0 {
			t.Fatalf("invalid request admitted: %v", err)
		}
		questions := make([]decision.Question, request.QuestionCount())
		for i := range questions {
			questions[i] = request.Question(i)
		}
		rebuilt, err := decision.NewRequest(request.Input(), questions)
		if err != nil {
			t.Fatalf("decoded input or rubric failed construction: %v", err)
		}
		rebuilt.Options = request.Options
		if !reflect.DeepEqual(request, rebuilt) {
			t.Fatal("input or questions changed in reconstruction")
		}
	})
}

func BenchmarkResponseValidateFor(b *testing.B) {
	for _, n := range []int{32, 64 << 10} {
		input := jsontext.Value(`"` + strings.Repeat("a", n) + `"`)
		request, err := decision.NewRequest(input, decisionQuestions())
		if err != nil {
			b.Fatal(err)
		}
		response := decisionResponse()
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := response.ValidateFor(request); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
