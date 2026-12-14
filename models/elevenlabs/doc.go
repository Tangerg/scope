// Package elevenlabs binds ElevenLabs text-to-speech through [NewSpeechModel],
// which requires a voice ID in [speech.Options].Voice, and speech-to-text with
// diarization and timestamps through [NewTranscriptionModel]; [ModelScribeV1]
// rejects keyterms.
//
// Speech Call aggregates the stream up to SpeechModelConfig.MaxResponseBytes and
// discards partial audio on failure; Stream stays incremental and releases its
// body when the consumer stops.
package elevenlabs
