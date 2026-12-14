// Package hume binds Hume AI's Octave text-to-speech: [NewSpeechModel] for unary
// /v0/tts and [NewStreamingSpeechModel] for the newline-delimited
// /v0/tts/stream/json endpoint. [speech.Options].Model selects the Octave
// version ("1" or "2").
//
// Core owns text, voice ID, speed, and output format. Acting description,
// voice.provider, trailing silence, format details, timestamps (unary only), and
// instant_mode (streaming only) use SpeechRequestExtensionKey. Each streamed
// event must fit httpguard.DefaultMaxJSONResponseBytes; the stream as a whole is
// unbounded.
package hume
