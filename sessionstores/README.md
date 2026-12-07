# Session store adapters

Each directory contains an independent Go module that implements session
storage for one service. The session module owns the conversation, append
receipt, closure and managed turn contracts and their conformance tests.

Each adapter owns its storage schema and transactions. Applications can
depend on the interfaces their workflow needs. All six adapters implement
direct conversation storage. PostgreSQL also implements indexed range reads,
context compaction and managed turn admission under the same conversation lock.

See each adapter's GoDoc for construction, supported capabilities and resource
ownership.
