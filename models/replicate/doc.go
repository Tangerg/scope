// Package replicate implements Replicate's prediction-job protocol and
// schema-bound image and speech adapters.
//
// Every Replicate model version publishes its own input and output schema, so
// ImageModel and SpeechModel require an explicit schema binding at construction
// and reject model overrides. Core fields map only through that binding, and
// provider fields stay in the input object under ImageRequestExtensionKey or
// SpeechRequestExtensionKey; a field named "seed" on one model is never guessed
// for another.
//
// A model reference is owner/name, owner/name:version, or a bare 64-character
// version, always sent to POST /v1/predictions. The adapters submit, poll while
// the status is "starting" or "processing", validate the output against the
// schema, and copy output files before Replicate deletes them. Any other status,
// including "aborted", ends the call with the provider's verdict. Downloads
// accept only the endpoint origin and HTTPS replicate.delivery hosts, and only the
// endpoint origin, which serves its own files, receives the API token.
package replicate
