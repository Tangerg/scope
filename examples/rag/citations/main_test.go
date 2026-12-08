package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/rag"
)

func TestAnswerResolvesToTheAdmittedRevision(t *testing.T) {
	r, err := run(t.Context(), question)
	if err != nil {
		t.Fatal(err)
	}
	if r.calls.documents != 2 || r.calls.queries != 1 {
		t.Fatalf("encodings: %+v", r.calls)
	}
	if r.ranked != 3 || r.citations.Len() != 2 || strings.Contains(r.input, "Oversized historical") || !strings.Contains(r.input, "Find your original receipt") {
		t.Fatalf("budget: %d fetched, %d admitted; model input=%q", r.ranked, r.citations.Len(), r.input)
	}
	if r.answer != policy+" [1]" || r.cited.Text != policy || r.cited.ID == "" {
		t.Fatalf("answer=%q cited=%+v", r.answer, r.cited)
	}
	if r.recall != 1 || !r.supportsAnswer || !r.correct {
		t.Fatalf("recall=%g support=%t correctness=%t", r.recall, r.supportsAnswer, r.correct)
	}
	p := r.cited.Provenance
	if p == nil || p.Source != policySource || p.Revision != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(policyFile))) || p.Bytes != nil || p.Page != 0 || len(p.Chunks) != 1 || p.Chunks[0].Parent == "" || p.Chunks[0].Index != 0 || p.Chunks[0].Total != 2 {
		t.Fatalf("wrong revision or invented position: %+v", p)
	}
	if d, resolveErr := r.citations.Resolve("[3]"); d != nil || !errors.Is(resolveErr, rag.ErrUnknownCitation) {
		t.Fatalf("omitted passage became citable: %+v, %v", d, resolveErr)
	}
	unrelated, err := r.citations.Resolve("[2]")
	if err != nil {
		t.Fatal(err)
	}
	recall, err := policyRecall(t.Context(), rag.Candidates{{Document: unrelated}})
	if err != nil || recall != 0 {
		t.Fatalf("retrieval missed the labeled passage: recall=%g, err=%v", recall, err)
	}
}

func TestNoRelevantEvidenceSkipsGeneration(t *testing.T) {
	r, err := run(t.Context(), "How should I prune an apple tree?")
	if err != nil || r.ranked != 0 || r.citations.Len() != 0 || r.cited != nil || r.answer != "No supporting passage." || r.input != "" {
		t.Fatalf("unsupported question: %+v, %v", r, err)
	}
}
