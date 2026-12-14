// Package vertexai binds Google Gen AI chat, embedding, image, speech, and
// transcription through Vertex AI.
//
// Chat, embedding, speech, and transcription share package google's native
// protocol and its request ownership, replay, and failure contracts, with
// genai.BackendVertexAI and an explicit project and location. Image generation
// uses GenerateContent with Gemini image models; person controls use
// [ImagePersonGeneration], while aspect ratio and size remain model-defined
// strings.
//
// Vertex AI uses no API key. Authenticate with Application Default Credentials
// or an authenticated HTTP client; constructors take a context because resolving
// those credentials reaches the metadata server. Model availability varies by
// region, so choose an explicit model ID and location from the Vertex AI model
// documentation at https://cloud.google.com/vertex-ai/generative-ai/docs.
package vertexai
