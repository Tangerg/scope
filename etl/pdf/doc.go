// Package pdf extracts text from PDF payloads with a resource-bounded Go parser.
//
// The reader emits one document with the text of every page, or one per page
// with [ReaderConfig.PerPage]. Text follows content stream order, including
// nested Form XObjects; table and column layout is not reconstructed, and scanned
// PDFs need OCR upstream.
//
// Fonts decode through ToUnicode, or StandardEncoding, WinAnsi, MacRoman, and
// UniGB-UCS2-H. A page whose encoding cannot establish Unicode text is omitted
// with [ErrUnsupportedFontEncoding] wrapped in [ErrPartialRead], and the other
// pages remain available. UserPassword opens RC4 and AES-128 documents; owner
// passwords and AES-256 are unsupported.
//
// SourceBudget limits encoded bytes, MaxPages declared pages, and ParseBudget
// lexer work, allocation, and expanded bytes across the whole read. Parsing runs
// on the caller's goroutine and observes cancellation, but cannot interrupt a
// custom ReadAt that blocks.
package pdf
