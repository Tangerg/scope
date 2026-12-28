// Command citations indexes a file, retrieves passages for a question, and
// answers it with the exact bytes that support the answer.
package main

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/tokenizer"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
	"github.com/Tangerg/scope/etl"
	"github.com/Tangerg/scope/etl/text"
	"github.com/Tangerg/scope/eval/ranking"
	"github.com/Tangerg/scope/rag"
	ragchat "github.com/Tangerg/scope/rag/chat"
	"github.com/Tangerg/scope/rag/index"
	ragvector "github.com/Tangerg/scope/rag/vector"
)

const (
	policySource           = "manual/returns"
	passageSeparator       = "\n\n"
	policy                 = "Return unopened purchases within 30 days."
	question               = "When can I send back an unopened purchase?"
	documentEmbeddingModel = "passages"
	queryEmbeddingModel    = "questions"
	embeddingDimensions    = 2
	searchResultsPerStore  = 2
	contextTokenBudget     = 60
)

var policyFile = policy + "\n\n" + strings.Repeat("Oversized historical return appendix. ", 100)

// originals maps the name of each source to its text.
var originals = map[string]string{
	policySource:       policyFile,
	"support/receipts": "Find your original receipt in order history for a return.\n\nGift cards can be sent by email.",
}

type encoderCalls struct{ documents, queries int }

func (e *encoderCalls) encode(ctx context.Context, r *embedding.Request) (*embedding.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch r.Options.Model {
	case documentEmbeddingModel:
		e.documents++
	case queryEmbeddingModel:
		e.queries++
	default:
		return nil, fmt.Errorf("unexpected encoding purpose %q", r.Options.Model)
	}
	out := make([]*embedding.Output, len(r.Texts))
	for i, s := range r.Texts {
		v := []float64{0, 1}
		if strings.Contains(strings.ToLower(s), "return") {
			v = []float64{1, 0}
		}
		out[i] = &embedding.Output{Embedding: v}
	}
	return embedding.NewResponse(out, nil)
}

type wordCounter struct{}

func (wordCounter) CountText(ctx context.Context, s string) (int, error) {
	return len(strings.Fields(s)), ctx.Err()
}

func ingest(ctx context.Context, encoder *ragvector.Encoder, source, raw string) (*inmemory.Store, error) {
	reader, err := text.NewReader(strings.NewReader(raw), text.ReaderConfig{SourceName: source})
	if err != nil {
		return nil, err
	}
	docs, err := reader.Read(ctx)
	if err != nil {
		return nil, err
	}
	ids := etl.NewSHA256IDGenerator(nil)
	assign, err := etl.NewIDAssigner(etl.IDAssignerConfig{Generator: ids})
	if err != nil {
		return nil, err
	}
	docs, err = assign.Assign(docs)
	if err != nil {
		return nil, err
	}
	passages, err := etl.NewSeparatorSplitter(etl.SeparatorSplitterConfig{Separator: passageSeparator})
	if err != nil {
		return nil, err
	}
	splitter, err := etl.NewSplitter(etl.SplitterConfig{TextSplitter: passages})
	if err != nil {
		return nil, err
	}
	chunks, err := splitter.Split(ctx, docs)
	if err != nil {
		return nil, err
	}
	chunks, err = assign.Assign(chunks)
	if err != nil {
		return nil, err
	}
	store, err := inmemory.NewStore(ctx, inmemory.StoreConfig{Space: encoder.Space(), Dimensions: embeddingDimensions})
	if err != nil {
		return nil, err
	}
	writer, err := index.NewWriter(index.WriterConfig{Encoder: encoder, Destination: store})
	if err != nil {
		return nil, err
	}
	if err = writer.Write(ctx, chunks); err != nil {
		return nil, err
	}
	return store, nil
}

type report struct {
	answer, marker          string
	cited                   *document.Document
	input                   string
	ranked                  int
	citations               rag.Citations
	calls                   encoderCalls
	recall                  float64
	supportsAnswer, correct bool
}

// run indexes the originals, retrieves and admits passages for userQuestion,
// answers it, and checks the citation in the answer against the originals.
func run(ctx context.Context, userQuestion string) (report, error) {
	var result report
	encoder, err := newEncoder(&result.calls)
	if err != nil {
		return result, err
	}
	search, err := indexOriginals(ctx, encoder)
	if err != nil {
		return result, err
	}
	preparer, err := newPreparer(search)
	if err != nil {
		return result, err
	}
	req, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart(userQuestion)))
	if err != nil {
		return result, err
	}
	prepared, err := preparer.Prepare(ctx, req)
	if err != nil {
		return result, err
	}

	retrieval := prepared.Retrieval()
	result.ranked = len(retrieval.Candidates)
	result.citations = retrieval.Citations
	if userQuestion == question {
		result.recall, err = policyRecall(ctx, retrieval.Candidates)
		if err != nil {
			return result, err
		}
	}
	if result.citations.Len() == 0 {
		result.answer = "No supporting passage."
		return result, nil
	}

	response, err := prepared.Call(ctx, chat.ModelFunc(func(_ context.Context, r *chat.Request) (*chat.Response, error) {
		result.input = r.Messages[0].Text()
		answer, answerErr := answerFromEvidence(result.input, userQuestion)
		if answerErr != nil {
			return nil, answerErr
		}
		msg := chat.NewAssistantMessage(chat.NewTextPart(answer))
		return chat.NewResponse(&msg, chat.FinishReasonStop, nil)
	}))
	if err != nil {
		return result, err
	}
	result.answer = response.Text()
	if err = result.checkCitation(userQuestion); err != nil {
		return result, err
	}
	return result, nil
}

func newEncoder(calls *encoderCalls) (*ragvector.Encoder, error) {
	model := embedding.ModelFunc(calls.encode)
	return ragvector.NewEncoder(ragvector.EncoderConfig{
		Space:     "offline/keyword-v1",
		Documents: embeddingclient.Config{Model: model, Options: embedding.Options{Model: documentEmbeddingModel}},
		Queries:   embeddingclient.Config{Model: model, Options: embedding.Options{Model: queryEmbeddingModel}},
	})
}

// indexOriginals gives each source an index of its own. The retriever encodes a
// question once and queries every index with it.
func indexOriginals(ctx context.Context, encoder *ragvector.Encoder) (rag.RetrieverFunc, error) {
	var stores []*inmemory.Store
	for _, source := range slices.Sorted(maps.Keys(originals)) {
		store, err := ingest(ctx, encoder, source, originals[source])
		if err != nil {
			return nil, err
		}
		stores = append(stores, store)
	}
	return func(ctx context.Context, q rag.Query) (rag.Candidates, error) {
		coordinates, err := encoder.EncodeQuery(ctx, q.Text(), vectorstore.SearchOptions{TopK: searchResultsPerStore})
		if err != nil {
			return nil, err
		}
		var candidates rag.Candidates
		for _, store := range stores {
			res, err := store.Query(ctx, coordinates)
			if err != nil {
				return nil, err
			}
			for _, row := range res.Results {
				candidates = append(candidates, rag.Candidate{Document: row.Document, Score: rag.Score(row.Score.Float64())})
			}
		}
		return candidates, nil
	}, nil
}

func newPreparer(search rag.Retriever) (*ragchat.Preparer, error) {
	pipeline, err := returnPolicySearch(search)
	if err != nil {
		return nil, err
	}
	contextTokens, err := tokenizer.NewLimit(contextTokenBudget, wordCounter{})
	if err != nil {
		return nil, err
	}
	augmenter, err := ragchat.NewContextualAugmenter(ragchat.ContextualAugmenterConfig{ContextTokens: contextTokens})
	if err != nil {
		return nil, err
	}
	return ragchat.NewPreparer(ragchat.PreparerConfig{Retriever: pipeline, Augmenter: augmenter})
}

func (r *report) checkCitation(userQuestion string) error {
	_, marker, ok := strings.Cut(r.answer, " [")
	if !ok {
		return errors.New("answer has no citation")
	}
	r.marker = "[" + marker
	cited, err := r.citations.Resolve(r.marker)
	if err != nil {
		return err
	}
	r.cited = cited
	p := cited.Provenance
	raw, available := originals[p.Source]
	if !available || document.NewProvenance(p.Source, []byte(raw)).Revision != p.Revision {
		return errors.New("original revision is unavailable")
	}
	claim := strings.TrimSpace(strings.TrimSuffix(r.answer, r.marker))
	r.supportsAnswer = claim != "" && strings.Contains(cited.Text, claim) && strings.Contains(raw, cited.Text)
	r.correct = userQuestion == question && claim == policy
	return nil
}

func policyRecall(ctx context.Context, candidates rag.Candidates) (float64, error) {
	var rankedIDs []string
	for _, candidate := range candidates {
		p := candidate.Document.Provenance
		rankedIDs = append(rankedIDs, fmt.Sprintf("%s@%s#%d", p.Source, p.Revision, p.Chunks[0].Index))
	}
	expected := document.NewProvenance(policySource, []byte(policyFile))
	judgments := []ranking.Judgment{{Identity: fmt.Sprintf("%s@%s#0", expected.Source, expected.Revision), Relevance: 1}}
	evaluator, err := ranking.NewEvaluator(ranking.Config{Metric: ranking.MetricRecall, Cutoff: searchResultsPerStore})
	if err != nil {
		return 0, err
	}
	recall, err := evaluator.Evaluate(ctx, ranking.Sample{Ranking: rankedIDs, Judgments: judgments})
	if err != nil {
		return 0, err
	}
	return float64(*recall.Score), nil
}

func answerFromEvidence(prompt, userQuestion string) (string, error) {
	_, body, ok := strings.Cut(prompt, "\n\n---------------------\n")
	if !ok {
		return "", errors.New("model input has no evidence block")
	}
	block, tail, ok := strings.Cut(body, "\n---------------------\n\nQuery: ")
	if !ok || !strings.HasPrefix(tail, userQuestion+"\n") {
		return "", errors.New("model input lost its question")
	}
	var rows []struct {
		Citation string `json:"citation"`
		Content  string `json:"content"`
	}
	if err := jsonv2.Unmarshal([]byte(block), &rows); err != nil {
		return "", err
	}
	for _, row := range rows {
		if strings.Contains(row.Content, "purchases within") {
			return row.Content + " " + row.Citation, nil
		}
	}
	return "", errors.New("no admitted passage answers the question")
}

func main() {
	userQuestion := question
	if len(os.Args) > 1 {
		userQuestion = strings.Join(os.Args[1:], " ")
	}
	r, err := run(context.Background(), userQuestion)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(r.answer)
	if r.cited == nil {
		return
	}
	p := r.cited.Provenance
	chunk := p.Chunks[len(p.Chunks)-1]
	fmt.Printf("%s → %s @ %s; chunk %d/%d\n", r.marker, p.Source, p.Revision, chunk.Index+1, chunk.Total)
	fmt.Printf("Embedding calls: %d document batches, %d query for two indexes. Evidence: %d/%d passages admitted.\n", r.calls.documents, r.calls.queries, r.citations.Len(), r.ranked)
	if userQuestion == question {
		fmt.Printf("Recall@%d %.2f. Citation supports answer %t. Answer correct %t.\n", searchResultsPerStore, r.recall, r.supportsAnswer, r.correct)
	}
}
