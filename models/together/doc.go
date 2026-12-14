// Package together binds Together AI's OpenAI-compatible chat API. echo, min_p,
// repetition_penalty, and safety_model reach the wire through the namespaced
// request extension; top-k sampling belongs to Core Options.TopK, and the
// extension cannot set top_k.
package together
