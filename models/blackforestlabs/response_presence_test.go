package blackforestlabs

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"strconv"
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

func TestImageMetadataReportsTheSettledCost(t *testing.T) {
	value, err := media.NewBytes("image/png", []byte("PNG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		settled string
		want    float64
	}{
		{settled: "", want: 4},
		{settled: `,"cost":6`, want: 6},
		{settled: `,"cost":0`, want: 0},
	} {
		t.Run(test.settled, func(t *testing.T) {
			var final pollResult
			if err := jsonv2.Unmarshal([]byte(`{"status":"Ready","result":{"sample":"https://example.com/image.png"}`+test.settled+`}`), &final); err != nil {
				t.Fatal(err)
			}
			response, err := mapImageResponse(value, &asyncResponse{ID: "task", generationBilling: generationBilling{Cost: new(4.0), OutputMP: new(1.0)}}, &final)
			if err != nil {
				t.Fatal(err)
			}
			billing, _, err := response.Metadata.Extra.Decode[map[string]json.RawMessage](ImageResponseExtensionKey)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(billing["cost"]); got != strconv.FormatFloat(test.want, 'f', -1, 64) {
				t.Errorf("cost = %s, want %v", got, test.want)
			}
			if got := string(billing["output_mp"]); got != "1" {
				t.Errorf("output_mp = %s, want the value of the submission", got)
			}
		})
	}
}
