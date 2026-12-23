// Package blackforestlabs generates images with the FLUX models of Black Forest
// Labs.
//
// BFL returns an image as a URL that expires, so the model downloads it. A
// download carries no credentials or cookies and reaches only the hosts of BFL
// and OutputOrigins in [ImageModelConfig]. Fields such as steps and guidance go
// under [ImageRequestExtensionKey].
package blackforestlabs
