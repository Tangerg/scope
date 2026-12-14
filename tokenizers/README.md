# Tokenizer adapters

Each directory below is an independently versioned leaf module that implements Core's tokenizer contracts with one concrete vocabulary. The caller chooses the vocabulary explicitly; no adapter guesses an encoding on its behalf. Budget and context-window policy stay with the consumer. Each module's `doc.go` owns its construction and usage.
