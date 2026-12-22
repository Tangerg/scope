package speech_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
)

type readStep struct {
	data string
	err  error
}

type audioBody struct {
	steps    []readStep
	closeErr error
	reads    int
	closes   int
}

func (a *audioBody) Read(buffer []byte) (int, error) {
	a.reads++
	if len(a.steps) == 0 {
		return 0, io.EOF
	}
	step := a.steps[0]
	a.steps = a.steps[1:]
	return copy(buffer, step.data), step.err
}

func (a *audioBody) Close() error {
	a.closes++
	return a.closeErr
}

func TestStreamBodyReportsHowTheBodyEnded(t *testing.T) {
	closeErr := errors.New("close failed")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, test := range []struct {
		name     string
		ctx      context.Context
		steps    []readStep
		closeErr error
		audio    []string
		want     error
		unknown  bool
	}{
		{name: "audio with EOF", steps: []readStep{{data: "audio", err: io.EOF}}, audio: []string{"audio"}},
		{name: "audio then EOF", steps: []readStep{{data: "one"}, {data: "two"}}, audio: []string{"one", "two"}},
		{name: "audio with failure", steps: []readStep{{data: "audio", err: io.ErrUnexpectedEOF}}, audio: []string{"audio"}, want: io.ErrUnexpectedEOF, unknown: true},
		{name: "failure", steps: []readStep{{err: io.ErrUnexpectedEOF}}, want: io.ErrUnexpectedEOF, unknown: true},
		{name: "close failure", steps: []readStep{{data: "audio"}}, closeErr: closeErr, audio: []string{"audio"}, want: closeErr, unknown: true},
		{name: "read and close failure", steps: []readStep{{err: io.ErrUnexpectedEOF}}, closeErr: closeErr, want: closeErr, unknown: true},
		{name: "canceled at EOF", ctx: canceled, steps: []readStep{{data: "audio"}}, audio: []string{"audio"}, want: context.Canceled, unknown: true},
		{name: "no audio", want: speech.ErrInvalidResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := test.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			body := &audioBody{steps: test.steps, closeErr: test.closeErr}
			stream := speech.StreamBody(ctx, body, "audio/mpeg", speech.ResponseMetadata{Model: "voice"})
			if body.reads != 0 {
				t.Fatal("StreamBody read before iteration")
			}
			var audio []string
			var failures []error
			for response, err := range stream {
				if err != nil {
					failures = append(failures, err)
					continue
				}
				if len(failures) != 0 || response.Output.MIME != "audio/mpeg" || response.Metadata.Model != "voice" {
					t.Fatalf("response = %+v after %v", response, failures)
				}
				audio = append(audio, string(response.Output.Audio))
			}
			if !slices.Equal(audio, test.audio) || body.closes != 1 {
				t.Fatalf("audio = %q, closes = %d", audio, body.closes)
			}
			if test.want == nil {
				if len(failures) != 0 {
					t.Fatalf("failures = %v", failures)
				}
				return
			}
			if len(failures) != 1 || !errors.Is(failures[0], test.want) {
				t.Fatalf("failures = %v, want one %v", failures, test.want)
			}
			if failure, ok := errors.AsType[*invocation.Failure](failures[0]); ok != test.unknown || ok && failure.Kind != invocation.FailureUnknown {
				t.Fatalf("failure = %#v, want unknown %t", failures[0], test.unknown)
			}
		})
	}
}

func TestStreamBodyClosesWhenTheConsumerStops(t *testing.T) {
	body := &audioBody{steps: []readStep{{data: "first", err: io.ErrUnexpectedEOF}, {data: "second"}}}
	for response, err := range speech.StreamBody(t.Context(), body, "audio/mpeg", speech.ResponseMetadata{}) {
		if err != nil || string(response.Output.Audio) != "first" {
			t.Fatalf("first response = %v, %v", response, err)
		}
		break
	}
	if body.reads != 1 || body.closes != 1 {
		t.Fatalf("reads = %d, closes = %d", body.reads, body.closes)
	}
}

func TestStreamBodyTransfersIndependentResponses(t *testing.T) {
	facts := metadata.NewMap()
	if err := facts.Set("request_id", "one"); err != nil {
		t.Fatal(err)
	}
	body := &audioBody{steps: []readStep{{data: "first"}, {data: "other"}}}
	var responses []*speech.Response
	for response, err := range speech.StreamBody(t.Context(), body, "audio/mpeg", speech.ResponseMetadata{Extra: facts}) {
		if err != nil {
			t.Fatal(err)
		}
		responses = append(responses, response)
	}
	if len(responses) != 2 {
		t.Fatalf("responses = %d", len(responses))
	}
	responses[0].Output.Audio[0] = 'F'
	if err := responses[0].Metadata.Extra.Set("request_id", "changed"); err != nil {
		t.Fatal(err)
	}
	if string(responses[1].Output.Audio) != "other" || !responses[1].Metadata.Extra.Equal(facts) {
		t.Fatalf("a retained response changed another: %+v", responses[1])
	}
}

func TestStreamBodyRejectsAnUnusableBody(t *testing.T) {
	for name, stream := range map[string]func() *audioBody{"nil": func() *audioBody { return nil }, "not audio": func() *audioBody { return &audioBody{steps: []readStep{{data: "<html>"}}} }} {
		t.Run(name, func(t *testing.T) {
			body, events := stream(), 0
			for response, err := range speech.StreamBody(t.Context(), body, "text/html", speech.ResponseMetadata{}) {
				events++
				if response != nil || !errors.Is(err, speech.ErrInvalidResponse) {
					t.Fatalf("event = %v, %v", response, err)
				}
			}
			if events != 1 || body != nil && body.closes != 1 {
				t.Fatalf("events = %d, body = %+v", events, body)
			}
		})
	}
}
