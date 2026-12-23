// Package hume synthesizes speech with the Octave models of Hume AI. Hume
// retired their API on November 13, 2026.
//
// [NewSpeechModel] returns the audio at once, and [NewStreamingSpeechModel] as
// Hume makes it.
//
// Fields such as the description of how to speak go under
// [SpeechRequestExtensionKey]. include_timestamp_types works only without
// streaming, and instant_mode only with it. Options.Voice is a voice of Hume's
// library unless the extension sets the provider of the voice to CUSTOM_VOICE.
package hume
