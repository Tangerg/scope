// Package assemblyai binds AssemblyAI's asynchronous transcription through
// [NewTranscriptionModel], which uploads, submits, polls, and fetches.
// [transcription.Options].Model selects the primary model, such as
// "universal-3-5-pro"; fallbacks go in the native speech_models option. Other
// features use official JSON names under [RequestExtensionKey]. A Core language,
// native language_codes, and language_detection are mutually exclusive and fail
// before upload.
package assemblyai
