package run_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

type portMessage struct {
	Text  string `json:"text"`
	Model string `json:"model"`
}

func BenchmarkPayloadBoundary(b *testing.B) {
	for _, n := range []int{64, 65536} {
		value := portMessage{Text: strings.Repeat("x", n), Model: "one"}
		src := json.RawMessage(` { "text" : "` + value.Text + `", "model": "one" }`)
		payload, err := run.ParsePayload(src)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("size=%d", n), func(b *testing.B) {
			b.Run("parse", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := run.ParsePayload(src); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("encodeTyped", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := run.EncodePayload(value); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("decodeTyped", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := payload.Decode[portMessage](); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("erased", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					in, err := run.EncodePayload(payload)
					if err != nil {
						b.Fatal(err)
					}
					if _, decErr := in.Decode[run.Payload](); decErr != nil {
						b.Fatal(decErr)
					}
				}
			})
		})
	}
}
