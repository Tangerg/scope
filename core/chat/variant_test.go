package chat_test

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/jsonschema"
)

func TestPublishedPayloadsRespectTheSelectedKind(t *testing.T) {
	checkSchema[content.Block](t,
		[]string{`{"kind":"text","text":"answer","metadata":{"id":1}}`, `{"kind":"media","media":{"source":{"kind":"uri","uri":"file:///image"}}}`},
		[]string{`{"kind":"text"}`, `{"kind":"text","text":""}`, `{"kind":"media","media":{"source":{"kind":"bytes","bytes":"AQ=="}},"text":"other"}`})
	checkSchema[media.Media](t,
		[]string{`{"source":{"kind":"bytes","bytes":"AQ=="}}`, `{"source":{"kind":"reference","ref":"handle"}}`},
		[]string{`{"source":{"kind":"bytes","bytes":""}}`, `{"source":{"kind":"uri","ref":"wrong"}}`, `{"source":{"kind":"reference","ref":"handle","uri":"file:///a"}}`})
	checkSchema[chat.Part](t,
		[]string{`{"kind":"reasoning","text":"thinking","reasoning_state":"AQ=="}`, `{"kind":"tool_call","tool_call":{"id":"a","name":"read"}}`},
		[]string{`{"kind":"reasoning"}`, `{"kind":"refusal","reasoning_state":"AQ=="}`, `{"kind":"tool_result"}`, `{"kind":"tool_call","tool_call":{"id":"","name":"read"}}`})
	checkSchema[chat.PartDelta](t,
		[]string{`{"kind":"reasoning","reasoning_state":"AQ=="}`, `{"kind":"citation","citation":{"source":{"kind":"reference","value":"a"}}}`},
		[]string{`{"kind":"text","text":"x","index":-1}`, `{"kind":"citation","text":"x"}`, `{"kind":"media","text":"x"}`})
	checkSchema[chat.OutputFormat](t,
		[]string{`{"type":"text"}`, `{"type":"json_schema","name":"answer","schema":{}}`},
		[]string{`{"type":"json","schema":{}}`, `{"type":"json_schema","name":"answer"}`})
	checkSchema[chat.ToolChoice](t,
		[]string{`{"mode":"auto","parallelism":"single"}`, `{"mode":"named","name":"read"}`},
		[]string{`{"mode":"named"}`, `{"mode":"none","parallelism":"allow"}`, `{"mode":"auto","name":"read"}`})
}

func checkSchema[T any](t *testing.T, valid, invalid []string) {
	t.Helper()
	schema, err := jsonschema.For[T]()
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range valid {
		if err := schema.Validate([]byte(input)); err != nil {
			t.Errorf("rejected %s: %v", input, err)
		}
	}
	for _, input := range invalid {
		if err := schema.Validate([]byte(input)); err == nil {
			t.Errorf("admitted %s", input)
		}
	}
}
