package redis

import (
	"context"
	"errors"
	"sync"
	"testing"

	sdkredis "github.com/redis/go-redis/v9"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestCompleteScanCapabilityIsRequired(t *testing.T) {
	fixture := newProtocolFixture(t)
	store, err := NewStore(t.Context(), StoreConfig{Client: fixture.client, Space: fixtureSpace})
	if err == nil || store != nil {
		t.Fatalf("missing traversal accepted: %v, %v", store, err)
	}
}

func TestNodeFailurePreventsPartialDeletion(t *testing.T) {
	fixture := newProtocolFixture(t)
	store := fixture.store(1)
	if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "text"}})); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("second master unavailable")
	store.scanNodes = func(ctx context.Context, visit func(context.Context, *sdkredis.Client) error) error {
		if err := visit(ctx, fixture.client); err != nil {
			return err
		}
		return cause
	}
	if err := store.DeleteMatching(t.Context(), filter.IsNull("absent"), fixtureBudget()); !errors.Is(err, cause) {
		t.Fatalf("incomplete traversal error = %v", err)
	}
	if len(fixture.rows) != 1 || fixture.deleted != 0 {
		t.Fatalf("incomplete traversal deleted records: %d rows, %d deletions", len(fixture.rows), fixture.deleted)
	}
}

type scannedNode struct {
	*protocolFixture
	keys    []any
	scanned *sync.WaitGroup
}

func (s scannedNode) ProcessHook(sdkredis.ProcessHook) sdkredis.ProcessHook {
	return func(ctx context.Context, command sdkredis.Cmder) error {
		if command.Name() != "eval" || command.Args()[1] != scanKeyPage {
			return s.process(ctx, command)
		}
		command.(*sdkredis.Cmd).SetVal([]any{scanCursorStart, s.keys})
		s.scanned.Done()
		s.scanned.Wait()
		return nil
	}
}

func TestConcurrentNodesChargeASharedKeyOnce(t *testing.T) {
	fixture := newProtocolFixture(t)
	store := fixture.store(32)
	docs := []*document.Document{{ID: "first", Text: "text"}, {ID: "second", Text: "text"}, {ID: "shared", Text: "text"}}
	if err := store.Upsert(t.Context(), fixtureBatch(docs)); err != nil {
		t.Fatal(err)
	}
	store.scanNodes = func(ctx context.Context, visit func(context.Context, *sdkredis.Client) error) error {
		var scanned, visited sync.WaitGroup
		scanned.Add(2)
		errs := make([]error, 2)
		for i, own := range []string{"first", "second"} {
			client := sdkredis.NewClient(&sdkredis.Options{Addr: "127.0.0.1:0"})
			defer client.Close()
			client.AddHook(scannedNode{protocolFixture: fixture, keys: []any{fixturePrefix + own, fixturePrefix + "shared"}, scanned: &scanned})
			visited.Go(func() { errs[i] = visit(ctx, client) })
		}
		visited.Wait()
		return errors.Join(errs...)
	}
	budget := fixtureBudget()
	budget.MaxRecords = len(docs)
	if err := store.DeleteMatching(t.Context(), filter.IsNull("absent"), budget); err != nil || fixture.deleted != len(docs) {
		t.Fatalf("deleted = %d, error = %v; want all %d records", fixture.deleted, err, len(docs))
	}
}

type decoratedCluster struct{ *sdkredis.ClusterClient }

func TestDecoratedClusterPreservesCompleteScan(t *testing.T) {
	alpha := newProtocolFixture(t)
	beta := newProtocolFixture(t)
	if err := beta.store(32).Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "beta-document", Text: "near"}})); err != nil {
		t.Fatal(err)
	}
	cluster := sdkredis.NewClusterClient(&sdkredis.ClusterOptions{
		ClusterSlots: func(context.Context) ([]sdkredis.ClusterSlot, error) {
			return []sdkredis.ClusterSlot{
				{Start: 0, End: 8191, Nodes: []sdkredis.ClusterNode{{Addr: "127.0.0.1:17001"}}},
				{Start: 8192, End: 16383, Nodes: []sdkredis.ClusterNode{{Addr: "127.0.0.1:17002"}}},
			}, nil
		},
		NewClient: func(opts *sdkredis.Options) *sdkredis.Client {
			client := sdkredis.NewClient(opts)
			if opts.Addr == "127.0.0.1:17001" {
				client.AddHook(alpha)
			} else {
				client.AddHook(beta)
			}
			return client
		},
	})
	cluster.AddHook(alpha)
	t.Cleanup(func() { _ = cluster.Close() })
	for _, tc := range []struct {
		name   string
		client Client
	}{
		{"native", cluster},
		{"decorated", &decoratedCluster{cluster}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := NewStore(t.Context(), StoreConfig{Client: tc.client, ScanNodes: cluster.ForEachMaster, IndexName: "documents", Space: fixtureSpace})
			if err != nil {
				t.Fatal(err)
			}
			budget := fixtureBudget()
			meter, err := budget.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = meter.End(nil) }()
			grant := scanGrant{meter: meter, grant: budget}
			selected, err := grant.selectRecords(t.Context(), store, filter.IsNull("absent"))
			if err != nil {
				t.Fatal(err)
			}
			if len(selected) != 1 {
				t.Fatalf("complete scan returned %d records, want beta's record; alpha scans=%d beta scans=%d", len(selected), alpha.scans, beta.scans)
			}
		})
	}
}
