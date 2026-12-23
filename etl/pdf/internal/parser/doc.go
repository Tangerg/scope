// Package parser extracts plain text from PDF documents under one resource
// grant.
//
// It is derived from github.com/ledongthuc/pdf at commit 5e46805f718e
// (2026-10-20), itself derived from rsc/pdf, under the BSD license in LICENSE.
// The bundled Adobe Glyph List carries Adobe's license in its own header.
//
// It is a fork because limits on source bytes and pages cannot bound what
// upstream spends on cross-reference traversal, decompression, object
// allocation, and font-map expansion.
package parser
