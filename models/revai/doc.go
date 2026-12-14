// Package revai binds Rev AI's asynchronous transcription jobs through
// [NewTranscriptionModel], which submits, polls, and fetches.
// transcription.Options sets the language and chooses machine or human
// transcription through Model; speaker channels, custom vocabularies, and other
// options use RequestExtensionKey.
package revai
