# Model adapters

Each directory below is an independently versioned leaf module that binds one model service to Core's provider-neutral modality contracts. Its `doc.go`, GoDoc, and checked examples own its construction and capabilities.

Every adapter keeps these rules:

- A portable option has one Core representation; adapters add no provider-specific synonym for it.
- A portable semantic is translated exactly or rejected before provider I/O, never silently weakened.
- Complete outputs and stream events map to the corresponding Core values without manufacturing partial stable content.
- One function owns the adapter's option rules. Construction applies it to `DefaultOptions` and every call to the resolved options, so a default that no request could send fails when it is configured. A value a request may supply instead, such as the model or a voice, is required only of the resolved options.
- Construction requires `DefaultOptions.Model` only when the model selects part of the binding or wire contract, such as a Replicate schema, a Bedrock embedding family, or a Google speech family.
