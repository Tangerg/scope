// Package catalog exposes the embedded model catalog: model identity, pricing,
// capabilities, modalities, and token limits. Core chat.Usage owns token counts;
// the catalog applies provider reference rates without invoking a model.
//
// The catalog answers questions about a model — what it costs, which modalities
// it accepts, how many tokens it takes — without invoking anything. A caller
// that needs to call a model uses the matching models/<provider> module.
//
//	entry, found := catalog.LookupModel("openai", "gpt-4o")
//	if !found {
//	    return fmt.Errorf("unknown model")
//	}
//
// The data is embedded, so a lookup performs no I/O and cannot fail on a
// network. Updating it is a repository change rather than a runtime fetch.
// The first lookup validates the embedded catalog and panics if it is invalid;
// importing its types alone does not load the data needed by queries.
//
// This module holds no provider SDK and implements no Core Model contract, and
// it never becomes a routing layer: choosing a model is the caller's decision
// and the catalog only supplies the facts.
//
// # Data
//
// catalog.json is one embedded snapshot. Each provider key names its sorted
// array of models. [Models] lists the entries and [LookupModel] reads one.
//
// The key rules a row has to satisfy:
//
//   - provider equals the adapter's Provider constant exactly, the one
//     identity its extensions and attribution also use. An OpenAI-compatible provider delegates to
//     openai.NewChatCompletions but keeps its own Provider, so its rows are keyed by its
//     own name rather than by openai.
//   - pricing is an ascending array of rate bands in USD per million tokens.
//     A band reprices the whole prompt, not the marginal tokens, so a call
//     above a threshold bills entirely at that band. Omitted pricing is unknown;
//     one band with zero rates is free. Cost returns ErrUnknownPricing for an
//     absent schedule and rejects invalid counts, rates, or numerical overflow.
//     Cache rates are optional: nil uses the ordinary input rate, while a
//     present zero rate is free. InputTokens includes cache reads and writes.
//   - reasoning.supported is the authoritative "can reason" bit. levels and
//     default_level are source-backed observations, not request admission rules.
//     Their absence means the catalog has no ladder, including for models whose
//     adapter accepts effort controls. Native adapters own request admission.
//   - modalities list what the model accepts and emits. Only chat models are
//     included: an embedding, speech, or image model is filtered out.
//   - deprecated marks a model the source still lists for historical attribution.
//     Removing a model from the source removes its catalog row.
//
// models.dev owns the catalog. Its stable API supplies the listed model IDs,
// protocol bindings, pricing and token limits. Its v2 capabilities supply
// reasoning support, effort levels and explicit effort defaults for that exact
// provider and model ID. A toggle or token budget is not an effort default.
// The generator admits only model types and
// protocols supported by the named chat binding. Text output alone does not
// establish chat support. Gemini/OpenRouter image conversations and Alibaba
// ASR conversations retain their documented native chat protocols; Google
// Interactions agents require their separate binding and are omitted here.
// Vertex rows must resolve to the Google Gen AI protocol or an independently
// documented GenerateContent model on the Vertex OpenMaaS surface. An OpenAPI
// endpoint or publisher-qualified ID alone cannot establish that contract.
// Regeneration is a repository change, which is why a lookup performs no I/O;
// models/catalog/update-catalog.sh performs it. Providers without a matching
// current upstream catalog are omitted. In particular, Perplexity Agent API
// model IDs come from that binding's ListModels method; the retired Sonar
// catalog is not a description of Agent API models. Metadata from another
// provider is not evidence of the same model's pricing or capabilities here.
// The command under cmd/generate delegates to the tested internal generator;
// all providers are validated before one atomic rename publishes the snapshot.
package catalog
