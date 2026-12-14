// Package speech defines the text-to-speech protocol and independent synchronous
// [Model] and optional [Streamer] capabilities.
//
// NewRequest captures text; Options carries voice, format, and speed. Streamer is
// separate from Model so consumers require streaming only from implementations
// that support it. [ReadChunks] preserves byte ownership and read-error order for
// adapters streaming raw audio, and [Collect] aggregates a stream under a byte
// budget, discarding partial output on any failure.
package speech
