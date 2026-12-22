package protocol

import "testing"

func TestNativeDocumentOmitsOnlyInlinePayloads(t *testing.T) {
	const payload = `UE5H`
	for name, sample := range map[string]struct{ holder, document, want string }{
		"inline media": {
			holder:   "inlineData",
			document: `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + payload + `"},"thoughtSignature":"c2ln"},{"text":"done"}]}}],"future":{"data":9007199254740993}}`,
			want:     `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png"},"thoughtSignature":"c2ln"},{"text":"done"}]}}],"future":{"data":9007199254740993}}`,
		},
		"content items": {
			holder:   "content",
			document: `{"steps":[{"type":"model_output","content":[{"type":"text","text":"a"},{"data":"` + payload + `","mime_type":"image/png"}]}],"data":"kept"}`,
			want:     `{"steps":[{"type":"model_output","content":[{"type":"text","text":"a"},{"mime_type":"image/png"}]}],"data":"kept"}`,
		},
		"no payload": {holder: "inlineData", document: `{"future":[1,{"a":null}]}`, want: `{"future":[1,{"a":null}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			native, err := WithoutInlineData([]byte(sample.document), sample.holder)
			if err != nil {
				t.Fatal(err)
			}
			if err := native.Compact(); err != nil || string(native) != sample.want {
				t.Fatalf("native document=%s want=%s error=%v", native, sample.want, err)
			}
		})
	}
}
