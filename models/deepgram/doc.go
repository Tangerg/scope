// Package deepgram binds Deepgram's batch transcription (/v1/listen) through
// [NewTranscriptionModel] and Aura speech synthesis (/v1/speak) through
// [NewSpeechModel]. Live WebSocket streaming does not fit Core's request and
// response contracts and is not exposed.
//
// Provider options such as smart_format, diarize, and redact travel as native
// query extensions, which cannot select callback delivery because an
// asynchronous acknowledgement is not a result. Speech Call aggregates up to
// SpeechModelConfig.MaxResponseBytes, defaulting to speech.DefaultMaxAudioBytes;
// Stream has no aggregate ceiling.
package deepgram
