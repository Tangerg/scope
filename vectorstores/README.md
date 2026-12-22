# Vector-store adapters

Each directory below is an independently versioned leaf module that binds one storage service to Core's provider-neutral vector-store contracts; [`retrievers`](../retrievers/README.md) holds the managed retrieval services. Every adapter keeps these rules, so its `doc.go` states only what differs:

- The Host provisions the native resource and owns the client, credentials, topology, retries, and timeouts. An adapter never alters an existing resource; a positive `CreateDimensions`, where offered, only provisions a missing one.
- A store binds its encoder space, width, and metric once, at construction, from a space marker in the native schema. A resource without the marker is rebuilt, never relabeled; reprovisioning requires a new store.
- Native stores keep typed source identity and location apart from business metadata, which they store as exact Core JSON. Adapters that share one physical JSON field use the [document storage codec](../core/document/stored_metadata.go), and only business metadata feeds search indexes, predicates, and the returned metadata view.
- `Upsert` validates and encodes the complete batch before the first native write and never invokes a model.

## Provider catalog

`go run ./dev/repoarch/cmd/vectorstorematrix -write` regenerates this table from the modules' Go method signatures; `-check` detects drift. A method name cannot establish space binding, supported predicates, confirmation granularity, or consistency: follow the contract owner. No row is backed by a live-service run; offline peers and integration-tag compilation do not prove a live backend.

<!-- vectorstore-catalog:begin -->

| Module | Public boundary | Index, query, or explicit scan operations | Contract owner |
|---|---|---|---|
| `retrievers/bedrockkb` | Managed retrieval | `Retrieve` | [bedrockkb](../retrievers/bedrockkb/doc.go) |
| `retrievers/vectara` | Managed retrieval | `CreateDocument`, `Retrieve` | [vectara](../retrievers/vectara/doc.go) |
| `vectorstores/azureaisearch` | Native vectors | `Query`, `Scan`, `Upsert` | [azureaisearch](azureaisearch/doc.go) |
| `vectorstores/azurecosmos` | Native vectors | `DeleteMatching`, `Query`, `Scan`, `Upsert` | [azurecosmos](azurecosmos/doc.go) |
| `vectorstores/cassandra` | Native vectors (ranked scan only) | `DeleteMatching`, `QueryByScan`, `Upsert` | [cassandra](cassandra/doc.go) |
| `vectorstores/chroma` | Native vectors | `Query`, `Scan`, `Upsert` | [chroma](chroma/doc.go) |
| `vectorstores/clickhouse` | Native vectors | `DeleteMatching`, `Query`, `Scan`, `Upsert` | [clickhouse](clickhouse/doc.go) |
| `vectorstores/couchbase` | Native vectors (ranked scan only) | `DeleteMatching`, `QueryByScan`, `Upsert` | [couchbase](couchbase/doc.go) |
| `vectorstores/elasticsearch` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [elastic](protocol/elastic/doc.go), [elasticsearch](elasticsearch/doc.go) |
| `vectorstores/mariadb` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [mariadb](mariadb/doc.go), [sqlstore](protocol/sqlstore/doc.go) |
| `vectorstores/milvus` | Native vectors | `QueryByScan`, `Query`, `Upsert` | [milvus](milvus/doc.go) |
| `vectorstores/mongodb` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [mongodb](mongodb/doc.go) |
| `vectorstores/neo4j` | Native vectors (ranked scan only) | `DeleteMatching`, `QueryByScan`, `Upsert` | [neo4j](neo4j/doc.go) |
| `vectorstores/opensearch` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [elastic](protocol/elastic/doc.go), [opensearch](opensearch/doc.go) |
| `vectorstores/oracle` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [oracle](oracle/doc.go), [sqlstore](protocol/sqlstore/doc.go) |
| `vectorstores/pinecone` | Native vectors | `Query`, `Upsert` | [pinecone](pinecone/doc.go) |
| `vectorstores/postgres` | Native vectors | `Query`, `Scan`, `Upsert` | [postgres](postgres/doc.go) |
| `vectorstores/qdrant` | Native vectors | `Query`, `Upsert` | [qdrant](qdrant/doc.go) |
| `vectorstores/redis` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [redis](redis/doc.go) |
| `vectorstores/s3vectors` | Native vectors | `Query`, `Scan`, `Upsert` | [s3vectors](s3vectors/doc.go) |
| `vectorstores/tidb` | Native vectors | `DeleteMatching`, `QueryByScan`, `Query`, `Upsert` | [sqlstore](protocol/sqlstore/doc.go), [tidb](tidb/doc.go) |
| `vectorstores/typesense` | Native vectors | `QueryByScan`, `Query`, `Upsert` | [typesense](typesense/doc.go) |
| `vectorstores/vespa` | Native vectors (ranked scan only) | `DeleteMatching`, `QueryByScan`, `Upsert` | [vespa](vespa/doc.go) |
| `vectorstores/weaviate` | Native vectors | `Query`, `Upsert` | [weaviate](weaviate/doc.go) |

<!-- vectorstore-catalog:end -->

## A successful call is not a completed operation

Storage services routinely report an incomplete operation inside a successful response, so each adapter's `doc.go` states what its evidence proves:

- **Did every item apply?** A batch endpoint that answers 200 with per-item results has acknowledged nothing until those results are read. Require one successful result per item sent; a missing, extra, or repeated result is an unaccounted item.
- **Is this result complete?** Timeouts, lost shards, and degraded coverage return partial data with a successful status. A short or empty page proves exhaustion only when the service says so through a continuation token or reported totals.
- **Does the primitive answer the question?** An approximate nearest-neighbor query returns up to *k* candidates, never every match, so it cannot enumerate a filter. A native adapter rejects a predicate it cannot lower exactly. A full source scan needs the Host's explicit finite record, byte, and time limits; [`filter.Match`](../core/vectorstore/filter/match.go) defines membership, and an exhausted budget yields no partial ranking.

Where a service cannot offer atomicity, the adapter states what a failure leaves behind instead of implying a rollback. Each adapter depends on a narrow interface naming the operations it calls, so this accounting is checkable without a live backend.
