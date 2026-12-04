package parser

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

//go:embed data/adobe-glyphlist.txt
var adobeGlyphList string

// Only fonts with named Differences need the Adobe Glyph List. Every decoder
// shares this read-only index, including glyphs that expand to several runes.
var adobeGlyphs = sync.OnceValue(func() map[string]string {
	glyphs := make(map[string]string, strings.Count(adobeGlyphList, "\n"))
	for line := range strings.Lines(adobeGlyphList) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, values, found := strings.Cut(line, ";")
		if !found || name == "" {
			panic("invalid bundled Adobe glyph: " + line)
		}
		var text strings.Builder
		for field := range strings.FieldsSeq(values) {
			scalar, err := strconv.ParseUint(field, 16, 32)
			if err != nil || !utf8.ValidRune(rune(scalar)) {
				panic("invalid Unicode scalar in bundled Adobe Glyph List: " + field)
			}
			text.WriteRune(rune(scalar))
		}
		glyphs[name] = text.String()
	}
	return glyphs
})
