// Package html reads HTML pages into documents.
//
// A page becomes one document, or one for each element that
// [ReaderConfig].Selector matches. Everything inside a script, style, noscript,
// template, or head element, or inside an element with the hidden attribute, is
// left out. CSS and scripts are not evaluated. An element without text makes no
// document. The title, the description, and the canonical URL of the page are
// metadata.
package html
