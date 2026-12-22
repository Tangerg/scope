// Package mongodb stores prepared vectors in a Host-owned MongoDB Vector Search
// collection. NewStore and every data operation read the named READY
// vectorSearch index, whose one vector field must be SpaceID.StorageKey() and
// which must index _id as a filter; it supplies the width and similarity.
//
// Upsert submits one ordered BulkWrite. Cosine rejects zero vectors, dotProduct
// requires unit length within one float32 ULP, and vectors are never normalized.
// A replacement matches both _id and the space's vector field, so a record from
// another space is never overwritten.
//
// Metadata is stored exactly in metadata_json with a derived metadata_terms
// projection. Query and DeleteWhere support top-level scalar string equality
// when metadata_terms is indexed; DeleteWhere also requires an ordinary
// ascending metadata_terms index, which it hints so it never scans the
// collection. QueryByScan and DeleteMatching accept any Core predicate under a
// grant that counts the BSON bytes of each ID and its metadata. Selection and
// action share no snapshot; deletion compares observed metadata, which does not
// prove a record revision.
package mongodb
