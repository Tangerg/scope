package openai_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/transcription"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestAudioFormCarriesEveryField(t *testing.T) {
	for _, test := range []struct {
		name      string
		modality  string
		model     string
		language  string
		extension string
		fields    map[string][]string
	}{
		{
			name: "transcription zero temperature and empty prompt", modality: "transcription", model: "gpt-4o-transcribe", language: "en",
			extension: `{"temperature":0,"prompt":"","response_format":"json","include":["logprobs"]}`,
			fields:    map[string][]string{"language": {"en"}, "temperature": {"0"}, "prompt": {""}, "response_format": {"json"}, "include[]": {"logprobs"}},
		},
		{
			name: "transcription timestamp array", modality: "transcription", model: "whisper-1",
			extension: `{"response_format":"verbose_json","timestamp_granularities":["word","segment"]}`,
			fields:    map[string][]string{"response_format": {"verbose_json"}, "timestamp_granularities[]": {"word", "segment"}},
		},
		{
			name: "transcription language and keyword arrays", modality: "transcription", model: "gpt-transcribe",
			extension: `{"keywords":["Scope","OpenAI"],"languages":["en","zh"]}`,
			fields:    map[string][]string{"keywords[]": {"Scope", "OpenAI"}, "languages[]": {"en", "zh"}},
		},
		{
			name: "language of a model that takes a list", modality: "transcription", model: "gpt-transcribe-2027-01-01", language: "fr",
			extension: `{"keywords":["Scope"]}`,
			fields:    map[string][]string{"keywords[]": {"Scope"}, "languages[]": {"fr"}},
		},
		{
			name: "language of a model that takes one", modality: "transcription", model: "whisper-large-v3", language: "fr",
			extension: `{}`,
			fields:    map[string][]string{"language": {"fr"}},
		},
		{
			name: "fields that only a compatible provider has", modality: "transcription", model: "provider-model",
			extension: `{"diarize":true,"rate":0.10,"vad":{"model":"future","window":[{"ms":20},{"ms":40}]}}`,
			fields:    map[string][]string{"diarize": {"true"}, "rate": {"0.10"}, "vad[model]": {"future"}, "vad[window][][ms]": {"20", "40"}},
		},
		{
			name: "transcription automatic chunks", modality: "transcription", model: "gpt-4o-transcribe-diarize",
			extension: `{"chunking_strategy":"auto","response_format":"diarized_json"}`,
			fields:    map[string][]string{"chunking_strategy": {"auto"}, "response_format": {"diarized_json"}},
		},
		{
			name: "transcription explicit chunks", modality: "transcription", model: "gpt-4o-transcribe-diarize",
			extension: `{"chunking_strategy":{"type":"server_vad","prefix_padding_ms":0,"silence_duration_ms":2000,"threshold":0.5},"known_speaker_names":["agent"],"known_speaker_references":["data:audio/wav;base64,YXVkaW8="],"response_format":"diarized_json"}`,
			fields:    map[string][]string{"chunking_strategy[type]": {"server_vad"}, "chunking_strategy[prefix_padding_ms]": {"0"}, "chunking_strategy[silence_duration_ms]": {"2000"}, "chunking_strategy[threshold]": {"0.5"}, "known_speaker_names[]": {"agent"}, "known_speaker_references[]": {"data:audio/wav;base64,YXVkaW8="}, "response_format": {"diarized_json"}},
		},
		{
			name: "translation zero temperature", modality: "translation", model: "whisper-1",
			extension: `{"temperature":0,"prompt":"English names","response_format":"json"}`,
			fields:    map[string][]string{"temperature": {"0"}, "prompt": {"English names"}, "response_format": {"json"}},
		},
		{
			name: "translation fractional temperature", modality: "translation", model: "whisper-1",
			extension: `{"temperature":0.25,"response_format":"verbose_json"}`,
			fields:    map[string][]string{"temperature": {"0.25"}, "response_format": {"verbose_json"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			observations := make(chan map[string][]string, 1)
			server := modeltest.JSONServer(http.StatusOK, `{"text":"transcribed"}`, func(wire *http.Request) {
				if err := wire.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
					return
				}
				defer wire.MultipartForm.RemoveAll()
				select {
				case observations <- wire.MultipartForm.Value:
				default:
					t.Error("unexpected additional audio request")
				}
			})
			t.Cleanup(server.Close)
			model := newAudioRequestModel(t, test.modality, test.model, server.URL)
			request := newAudioExtensionRequest(t, test.modality, json.RawMessage(test.extension))
			request.Options.Language = test.language
			response, err := model.Call(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if response.Output.Text != "transcribed" {
				t.Fatalf("text = %q", response.Output.Text)
			}
			test.fields["model"] = []string{test.model}
			select {
			case observed := <-observations:
				if !reflect.DeepEqual(observed, test.fields) {
					t.Fatalf("multipart fields = %#v; want %#v", observed, test.fields)
				}
			default:
				t.Fatal("no audio request observed")
			}
		})
	}
}

func TestAudioFormRejectsWhatItCannotCarry(t *testing.T) {
	for _, modality := range []string{"transcription", "translation"} {
		for _, raw := range []string{
			`{"response_format":"text"}`, `{"response_format":"srt"}`, `{"response_format":"vtt"}`,
			`{"temperature":null}`, `{"include":[]}`, `{"include":[null]}`, `{"metadata":{}}`,
			`{"chunking_strategy":{"type":"server_vad","threshold":null}}`,
			`null`, `[]`, `"fields"`,
		} {
			t.Run(modality+"/"+raw, func(t *testing.T) {
				assertAudioExtensionRejected(t, modality, transcription.Options{}, raw)
			})
		}
	}
}

func TestAudioFormFieldHasOneSource(t *testing.T) {
	for modality, options := range map[string]transcription.Options{
		"transcription": {Model: "gpt-transcribe", Language: "en"},
		"translation":   {},
	} {
		for _, raw := range []string{
			`{"languages[]":"fr"}`, `{"languages[]":["fr"]}`,
			`{"opts":{"mode":"standard"},"opts[mode]":"extra"}`,
			`{"opts":{"mode":{"kind":"standard"},"mode][kind":"extra"}}`,
			`{"opts":[{"mode][]":1}]}`, `{"opts]":1}`,
			`{"":1}`, `{"opts":{"":1}}`,
		} {
			t.Run(modality+"/"+raw, func(t *testing.T) {
				assertAudioExtensionRejected(t, modality, options, raw)
			})
		}
	}
}

func TestAudioFieldsOfCoreHaveOneOwner(t *testing.T) {
	for _, test := range []struct {
		modality string
		options  transcription.Options
		raw      string
	}{
		{modality: "transcription", raw: `{"model":"other"}`},
		{modality: "transcription", raw: `{"file":null}`},
		{modality: "transcription", raw: `{"stream":false}`},
		{modality: "transcription", raw: `{"language":"en"}`},
		{modality: "transcription", options: transcription.Options{Model: "gpt-transcribe", Language: "en"}, raw: `{"language":"en"}`},
		{modality: "transcription", options: transcription.Options{Model: "gpt-transcribe", Language: "en"}, raw: `{"languages":["fr"]}`},
		{modality: "translation", raw: `{"model":"other"}`},
		{modality: "translation", raw: `{"file":null}`},
		{modality: "translation", raw: `{"stream":"true"}`},
	} {
		t.Run(test.modality+"/"+test.options.Model+test.raw, func(t *testing.T) {
			err := assertAudioExtensionRejected(t, test.modality, test.options, test.raw)
			if !errors.Is(err, metadata.ErrCoreOwnedField) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func assertAudioExtensionRejected(t *testing.T, modality string, options transcription.Options, raw string) error {
	t.Helper()
	var requests atomic.Int32
	server := modeltest.JSONServer(http.StatusOK, `{"text":"unexpected network request"}`, func(*http.Request) { requests.Add(1) })
	t.Cleanup(server.Close)
	model := newAudioRequestModel(t, modality, "whisper-1", server.URL)
	request := newAudioExtensionRequest(t, modality, json.RawMessage(raw))
	request.Options.Model, request.Options.Language = options.Model, options.Language
	response, err := model.Call(t.Context(), request)
	extensionKey := audioExtensionKey(t, modality)
	if response != nil || err == nil || !strings.Contains(err.Error(), extensionKey) || requests.Load() != 0 {
		t.Fatalf("Call() = %v, %v after %d requests, want a refusal of %s without one", response, err, requests.Load(), extensionKey)
	}
	return err
}

func newAudioRequestModel(t *testing.T, modality, modelID, baseURL string) transcription.Model {
	t.Helper()
	defaults := transcription.Options{Model: modelID}
	var model transcription.Model
	var err error
	switch modality {
	case "transcription":
		model, err = openaiprotocol.NewTranscriptionModel(t.Context(), openaiprotocol.TranscriptionModelConfig{Provider: "openai", APIKey: "test-key", DefaultOptions: defaults, BaseURL: baseURL})
	case "translation":
		model, err = openaiprotocol.NewAudioTranslationModel(t.Context(), openaiprotocol.AudioTranslationModelConfig{Provider: "openai", APIKey: "test-key", DefaultOptions: defaults, BaseURL: baseURL})
	default:
		t.Fatalf("unknown audio modality %q", modality)
	}
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func audioExtensionKey(t *testing.T, modality string) string {
	t.Helper()
	switch modality {
	case "transcription":
		return openaiprotocol.TranscriptionRequestExtensionKey
	case "translation":
		return openaiprotocol.TranslationRequestExtensionKey
	default:
		t.Fatalf("unknown audio modality %q", modality)
		return ""
	}
}

func newAudioExtensionRequest(t *testing.T, modality string, extension any) *transcription.Request {
	t.Helper()
	audio, err := media.NewBytes("audio/wav", []byte("offline audio"))
	if err != nil {
		t.Fatal(err)
	}
	request, err := transcription.NewRequest(audio)
	if err != nil {
		t.Fatal(err)
	}
	if err := request.Options.Extensions.Set(audioExtensionKey(t, modality), extension); err != nil {
		t.Fatal(err)
	}
	return request
}
