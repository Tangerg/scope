// Package assemblyai transcribes audio with AssemblyAI.
//
// Fields of AssemblyAI go under [RequestExtensionKey]. Its speech_models are
// the fallbacks for [transcription.Options].Model. Options.Language,
// language_codes, and language_detection exclude each other.
package assemblyai
