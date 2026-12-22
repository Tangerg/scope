package blackforestlabs

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/Tangerg/scope/core/media"
)

func TestImageMetadataPreservesReportedZero(t *testing.T) {
	value, err := media.NewBytes("image/png", []byte("PNG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fields := range []string{"", `,"seed":0,"duration":0`} {
		t.Run(fields, func(t *testing.T) {
			var final pollResult
			if err := jsonv2.Unmarshal([]byte(`{"status":"Ready","result":{"sample":"https://example.com/image.png"`+fields+`}}`), &final); err != nil {
				t.Fatal(err)
			}
			response, err := mapImageResponse(value, &asyncResponse{ID: "task", generationBilling: generationBilling{Cost: new(0.0)}}, &final)
			if err != nil {
				t.Fatal(err)
			}
			native, _, err := response.Metadata.Extra.Decode[struct {
				Cost   *float64                   `json:"cost"`
				Result map[string]json.RawMessage `json:"result"`
			}](ImageResponseExtensionKey)
			if err != nil || native.Cost == nil || *native.Cost != 0 {
				t.Fatalf("native response=%v error=%v", native, err)
			}
			for _, name := range []string{"seed", "duration"} {
				raw, exists := native.Result[name]
				if exists != (fields != "") || exists && string(raw) != "0" {
					t.Fatalf("%s=%s present=%t", name, raw, exists)
				}
			}
		})
	}
}
