// Package replicate generates images and speech with models on Replicate.
//
// Every model on Replicate has its own input fields, which the API page of the
// model lists, so [ImageModelConfig] and [SpeechModelConfig] take a schema that
// names the field for each option of Core. Fields that Core does not have go in
// the request extension.
//
// A model is named owner/name, owner/name:version, or by its version alone.
// Replicate returns files as URLs and deletes the files later, so the model
// downloads them. A download reaches only the origin of the API, which also
// receives the token, and the hosts under replicate.delivery.
package replicate
