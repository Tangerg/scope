package pdf_test

import (
	"bytes"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/etl/pdf"
)

func TestConfigMetadataRejectsReaderOwnedKeys(t *testing.T) {
	for _, key := range []string{pdf.MetadataPagesTotal} {
		facts, err := metadata.FromValues(map[string]any{key: "forged"})
		if err != nil {
			t.Fatal(err)
		}
		for _, perPage := range []bool{false, true} {
			reader, err := pdf.NewReader(bytes.NewReader([]byte("%PDF-1.4")), 8, pdf.ReaderConfig{PerPage: perPage, Metadata: facts})
			if err == nil || reader != nil {
				t.Fatalf("metadata key %q supplied a reader-owned fact: %v", key, err)
			}
		}
	}
}
