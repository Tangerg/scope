// Package pdf reads the text of PDF files into documents.
//
// A file becomes one document, or one for each page with
// [ReaderConfig].PerPage. The text has the order of the content streams and
// includes nested Form XObjects. The layout of tables and columns is not
// reconstructed, and a scanned page has no text. PDF 2.0 is not supported.
//
// Fonts decode through ToUnicode, StandardEncoding, WinAnsi, MacRoman, or
// UniGB-UCS2-H. A page that needs another encoding fails with
// [ErrUnsupportedFontEncoding]. A user password opens a file encrypted with RC4
// or AES-128. Owner passwords and AES-256 are not supported.
package pdf
