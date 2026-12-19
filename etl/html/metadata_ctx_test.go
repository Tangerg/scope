package html_test

import (
	"strings"
	"testing"

	coremetadata "github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/etl/html"
)

func TestConfigMetadataAppliedToEveryDocument(t *testing.T) {
	metadata := modeltest.Metadata(t, map[string]any{"source": "page.html", "tenant": "acme"})
	r, err := html.NewReader(strings.NewReader(samplePage),
		html.ReaderConfig{Metadata: metadata},
	)
	if err != nil {
		t.Fatal(err)
	}
	metadata.Delete("source")
	docs, err := r.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) == 0 {
		t.Fatal("expected a document")
	}
	for i, d := range docs {
		if metadataValue[string](t, d.Metadata, "source") != "page.html" || metadataValue[string](t, d.Metadata, "tenant") != "acme" {
			t.Fatalf("doc %d missing extra metadata: %v", i, d.Metadata)
		}
	}
}

func TestReaderPreservesExplicitlyEmptyMetadata(t *testing.T) {
	for _, facts := range []coremetadata.Map{{}, coremetadata.NewMap()} {
		reader, err := html.NewReader(strings.NewReader("<p>Content</p>"), html.ReaderConfig{Metadata: facts})
		if err != nil {
			t.Fatal(err)
		}
		docs, err := reader.Read(t.Context())
		if err != nil || len(docs) != 1 {
			t.Fatalf("documents=%v error=%v", docs, err)
		}
		if docs[0].Metadata.IsZero() != facts.IsZero() {
			t.Fatalf("metadata=%#v want presence of %#v", docs[0].Metadata, facts)
		}
	}
}

func TestConfigMetadataRejectsReaderOwnedKeys(t *testing.T) {
	for _, key := range []string{html.MetadataTitle, html.MetadataDescription, html.MetadataCanonical, html.MetadataSelector} {
		reader, err := html.NewReader(strings.NewReader("<p>Content without page information</p>"), html.ReaderConfig{
			Metadata: modeltest.Metadata(t, map[string]any{key: "forged"}),
		})
		if err == nil || reader != nil {
			t.Fatalf("metadata key %q supplied a reader-owned fact: %v", key, err)
		}
	}
}
