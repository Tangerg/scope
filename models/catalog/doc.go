// Package catalog exposes the embedded model catalog: identity, pricing,
// capabilities, modalities, and token limits for chat models. It answers what a
// model costs and accepts without invoking it, holds no provider SDK, and never
// chooses a model for the caller.
//
//	entry, found := catalog.LookupModel("openai", "gpt-4o")
//	if !found {
//	    return fmt.Errorf("unknown model")
//	}
//
// [Models] lists the entries and [LookupModel] reads one. Lookups perform no I/O;
// the first one validates the embedded snapshot and panics if it is invalid.
//
// A row's provider equals the adapter's Provider constant, so an
// OpenAI-compatible provider keeps its own key. Pricing is an ascending array of
// rate bands in USD per million tokens, and a band reprices the whole prompt
// once it applies. Omitted pricing is unknown and Cost returns
// ErrUnknownPricing; a zero band is free. A nil cache rate uses the input rate,
// and InputTokens includes cache reads and writes. reasoning.supported is the
// authoritative reasoning bit; levels and default_level are observations, not
// admission rules, which native adapters own. Deprecated rows remain for cost
// attribution.
//
// models.dev is the source. models/catalog/update-catalog.sh regenerates the
// snapshot as a repository change, admitting only model types and protocols
// that the named chat binding supports and publishing all providers with one
// atomic rename. A provider without a matching upstream catalog is omitted.
package catalog
