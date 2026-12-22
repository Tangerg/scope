# PDF parser provenance

This package is derived from `github.com/ledongthuc/pdf` at commit
`5e46805f718e` (2026-10-20), itself derived from `rsc/pdf`.
The upstream BSD license is preserved in `LICENSE`. Named font Differences use
the bundled Adobe Glyph List directly from `data/adobe-glyphlist.txt`, which
includes Adobe's license. The extraction tests verify every entry and the
source digest.

Scope uses this single internal parser because source byte and page limits
cannot bound cross-reference traversal, decompression, object allocation, or
font-map expansion. The fork adds one per-read resource grant shared by the
lexer, cross-reference loader, stream filters and text interpreter. Resource
exhaustion and cancellation survive parser recovery and discard the entire
extraction. Cross-reference and recursive object cycles are rejected directly.
No timer or abandoned parsing goroutine is used.

Upstream looks every page up from the root of the page tree and resolves an
object again at each reference. The fork walks the tree once in document order
and reads each object, object stream and font decoder once per document, so the
grant measures the document instead of how often its pages share it.

Only the value decoding and plain text extraction surface is retained. Layout,
outline and styled-text APIs are omitted. Scope also validates stream errors,
AES padding and PDF text operand syntax instead of accepting partial decoding.
When updating the parser, retain all resource checks and run the parser-budget and malformed-input tests
alongside extraction and password regressions. `ParseBudget` in the public PDF
package owns default policy; this internal package receives resolved limits.
