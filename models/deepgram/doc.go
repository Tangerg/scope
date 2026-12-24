// Package deepgram transcribes recorded audio with Deepgram and synthesizes
// speech with its Aura models. A Flux voice also works, but it needs the
// BaseURL https://api.deepgram.com/v2. Live transcription is not supported.
//
// A request extension holds query parameters of Deepgram, such as smart_format
// and diarize. A callback is an error, because Deepgram then answers without a
// result. The voice is part of the name of a speech model, so Options.Voice is
// an error.
package deepgram
