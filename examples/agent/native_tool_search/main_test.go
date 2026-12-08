package main

import (
	"bytes"
	_ "embed"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

//go:embed testdata/discovery.json
var nativeExchanges []byte

func TestNativeDiscoveryContinuesWithTheExecutedToolResult(t *testing.T) {
	const answer = "Room B-12 seats four."
	var exchanges map[string][][]jsontext.Value
	if err := jsonv2.Unmarshal(nativeExchanges, &exchanges); err != nil {
		t.Fatal(err)
	}
	for provider, rounds := range exchanges {
		t.Run(provider, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(requests.Add(1))
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if n > len(rounds) {
					http.Error(w, "unexpected model call", http.StatusBadRequest)
					return
				}
				if n == len(rounds) && !bytes.Contains(body, []byte(answer)) {
					t.Error("continuation did not contain the local tool result")
				}
				if provider == "openai" && n == 2 {
					for _, field := range []string{"tool_search_output", "search_1", "reports", "lookup"} {
						if !bytes.Contains(body, []byte(field)) {
							t.Errorf("client search result missing %q", field)
						}
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, event := range rounds[n-1] {
					var header struct {
						Type string `json:"type"`
					}
					if err := jsonv2.Unmarshal(event, &header); err != nil {
						t.Error(err)
						return
					}
					_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", header.Type, event)
				}
			}))
			defer server.Close()
			got, err := searchReports(t.Context(), provider, "fixture", "fixture", server.URL)
			if err != nil || got != answer || int(requests.Load()) != len(rounds) {
				t.Fatalf("answer %q after %d requests, %v", got, requests.Load(), err)
			}
		})
	}
}
