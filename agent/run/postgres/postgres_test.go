//go:build integration

package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	storageTimeout      = 5 * time.Second
	databaseEnvironment = "SCOPE_RUN_POSTGRES_DSN"
)

type postgresFixture struct {
	pool   *pgxpool.Pool
	schema string
	dsn    string
}

func newPostgresFixture(t *testing.T) *postgresFixture {
	t.Helper()
	dsn := os.Getenv(databaseEnvironment)
	if dsn == "" {
		t.Fatal("SCOPE_RUN_POSTGRES_DSN is required; run scripts/check-postgres.sh")
	}
	admin, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := admin.Close(context.WithoutCancel(t.Context())); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	schema := "scope_run_" + strings.ToLower(rand.Text())
	if _, createErr := admin.Exec(t.Context(), "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); createErr != nil {
		t.Fatal(createErr)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), storageTimeout)
		defer cancel()
		connection, connectErr := pgx.Connect(ctx, dsn)
		if connectErr != nil {
			t.Error(connectErr)
			return
		}
		if _, dropErr := connection.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); dropErr != nil {
			t.Error(dropErr)
		}
		if closeErr := connection.Close(ctx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.MaxConns = 4
	config.ConnConfig.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ddl, err := SchemaSQL(schema)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), ddl+`CREATE TABLE business_records(root text NOT NULL,after_lsn numeric(20,0) NOT NULL,payload text NOT NULL,PRIMARY KEY(root,after_lsn));`); err != nil {
		t.Fatal(err)
	}
	return &postgresFixture{pool: pool, schema: schema, dsn: dsn}
}

func (p *postgresFixture) store(t *testing.T, project func(context.Context, Execer, run.Batch) error) *Store {
	t.Helper()
	store, err := New(t.Context(), Config{Pool: p.pool, Schema: p.schema, Timeout: storageTimeout, Project: project})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	return store
}

func (p *postgresFixture) businessRows(t *testing.T) int {
	t.Helper()
	var count int
	if err := p.pool.QueryRow(t.Context(), "SELECT count(*) FROM business_records").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestPostgresStoreConformance(t *testing.T) {
	runtest.RunStoreConformance(t, func(t *testing.T) run.Store { return newPostgresFixture(t).store(t, nil) })
}

func TestReadOnlyRuntimeFollowsAPostgresTreeThroughCompletion(t *testing.T) {
	fixture := newPostgresFixture(t)
	openRuntime := func() *run.Runtime {
		t.Helper()
		runtime, err := run.New(t.Context(), run.Config{Store: fixture.store(t, nil), Build: "postgres-test", CheckpointInterval: 1})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
				t.Error(err)
			}
		})
		return runtime
	}
	writer, reader := openRuntime(), openRuntime()
	gate, err := coordination.CompileInputGate[string, string](writer.Build(), coordination.InputGateConfig{
		Name: "test.postgres_gate", Description: "Wait for a committed answer.",
	})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := writer.Start(t.Context(), gate, run.StartRequest[string]{ID: run.StartID{Scope: "postgres", Key: t.Name()}, Input: "question"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), storageTimeout)
	defer cancel()
	var waiting, complete run.LSN
	var output string
	for view, err := range reader.Watch(ctx, handle.ID()) {
		if err != nil {
			t.Fatal(err)
		}
		root, ok := view.Process(handle.ID())
		if !ok {
			t.Fatal("committed root missing")
		}
		if value, ok := root.Termination.Output(); ok {
			output, err = value.Decode[string]()
			if err != nil {
				t.Fatal(err)
			}
			complete = view.Head
		}
		if len(root.Waits) == 1 && waiting == 0 {
			prefix, err := reader.History(ctx, handle.ID())
			if err != nil {
				t.Fatal(err)
			}
			waiting = prefix.Head()
			if err := handle.Answer(ctx, root.Waits[0].Key.ID(handle.ID()), "accepted"); err != nil {
				t.Fatal(err)
			}
		}
	}
	history, err := reader.History(ctx, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if waiting == 0 || complete <= waiting || complete != history.Head() || !history.Complete() || output != "accepted" {
		t.Fatalf("waiting=%d terminal=%d history=%d output=%q", waiting, complete, history.Head(), output)
	}
}

func TestHostProjectionCommitsExactlyOnceWithItsAppend(t *testing.T) {
	fixture := newPostgresFixture(t)
	var projected atomic.Int32
	store := fixture.store(t, func(ctx context.Context, tx Execer, batch run.Batch) error {
		projected.Add(1)
		_, err := tx.Exec(ctx, "INSERT INTO business_records(root,after_lsn,payload) VALUES($1,$2,$3)", batch.Root().String(), uint64(batch.After()), "owned")
		return err
	})
	batch := postgresInitialBatch(t)
	if err := store.Append(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	if projected.Load() != 1 || fixture.businessRows(t) != 1 {
		t.Fatalf("project calls=%d rows=%d", projected.Load(), fixture.businessRows(t))
	}
}

func TestFailedHostProjectionRollsBackLog(t *testing.T) {
	fixture := newPostgresFixture(t)
	cause := errors.New("host write rejected")
	store := fixture.store(t, func(ctx context.Context, tx Execer, batch run.Batch) error {
		if _, err := tx.Exec(ctx, "INSERT INTO business_records(root,after_lsn,payload) VALUES($1,$2,$3)", batch.Root().String(), uint64(batch.After()), "rollback"); err != nil {
			return err
		}
		return cause
	})
	batch := postgresInitialBatch(t)
	if err := store.Append(t.Context(), batch); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	if _, found, err := store.Load(t.Context(), batch.Root()); err != nil || found {
		t.Fatalf("rolled back append found=%t error=%v", found, err)
	}
	if fixture.businessRows(t) != 0 {
		t.Fatal("failed append committed the Host projection")
	}
}

func TestCorruptDatabaseRecordsCannotBecomeAcceptedHistory(t *testing.T) {
	for _, corruption := range []struct{ name, sql string }{
		{"kind", "UPDATE log SET kind='unknown' WHERE lsn=1"},
		{"body", "UPDATE log SET body='{}'::bytea WHERE lsn=1"},
		{"position", "UPDATE log SET lsn=lsn+1 WHERE lsn=2"},
		{"epoch", "UPDATE log SET epoch=epoch+1 WHERE lsn=2"},
	} {
		t.Run(corruption.name, func(t *testing.T) {
			fixture := newPostgresFixture(t)
			store := fixture.store(t, nil)
			runtime, err := run.New(t.Context(), run.Config{Store: store, Build: "postgres-test"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
					t.Error(err)
				}
			})
			batch := postgresInitialBatch(t)
			if err := store.Append(t.Context(), batch); err != nil {
				t.Fatal(err)
			}
			read := func() (history, inspection error) {
				_, history = runtime.History(t.Context(), batch.Root())
				_, inspection = runtime.Inspect(t.Context(), batch.Root())
				return history, inspection
			}
			if history, inspection := read(); history != nil || inspection != nil {
				t.Fatalf("intact log refused: history=%v inspection=%v", history, inspection)
			}
			if _, err := fixture.pool.Exec(t.Context(), corruption.sql); err != nil {
				t.Fatal(err)
			}
			if history, inspection := read(); history == nil || inspection == nil {
				t.Fatalf("corrupt log accepted: history=%v inspection=%v", history, inspection)
			}
		})
	}
}

func TestStorageDeadlineInterruptsRootLockWait(t *testing.T) {
	fixture := newPostgresFixture(t)
	store := fixture.store(t, nil)
	store.timeout = 50 * time.Millisecond
	batch := postgresInitialBatch(t)
	tx, err := fixture.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(context.WithoutCancel(t.Context())); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			t.Error(rollbackErr)
		}
	}()
	if _, lockErr := tx.Exec(t.Context(), rootLockSQL, store.log, batch.Root().String(), rootLockSeed); lockErr != nil {
		t.Fatal(lockErr)
	}
	if err := store.Append(t.Context(), batch); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked append: %v", err)
	}
}

func TestRootLocksAreConfinedToTheStoreNamespace(t *testing.T) {
	first := newPostgresFixture(t)
	firstStore := first.store(t, nil)
	second := newPostgresFixture(t)
	secondStore := second.store(t, nil)
	secondStore.timeout = time.Second
	batch := postgresInitialBatch(t)
	tx, err := first.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	}()
	if _, err := tx.Exec(t.Context(), rootLockSQL, firstStore.log, batch.Root().String(), rootLockSeed); err != nil {
		t.Fatal(err)
	}
	if err := secondStore.Append(t.Context(), batch); err != nil {
		t.Fatalf("another namespace blocked an unrelated root: %v", err)
	}
}

func postgresInitialBatch(t *testing.T) run.Batch {
	t.Helper()
	memory := run.NewMemoryStore()
	runtime, err := run.New(t.Context(), run.Config{Store: memory, Build: "postgres.conformance"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := runtime.Close(context.WithoutCancel(t.Context())); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	schema, err := jsonschema.For[string]()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: "postgres.fixture", Description: "Exercise transactional append.", InputSchema: schema, OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	program, err := runtime.Build().Bind[string, string](run.BindingConfig{Definition: &postgresDefinition{descriptor: descriptor}, Revision: "one"})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[string]{ID: run.StartID{Scope: "postgres", Key: "conformance"}, Input: "input"})
	if err != nil {
		t.Fatal(err)
	}
	if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	log, found, err := memory.Load(t.Context(), handle.ID())
	if err != nil || !found {
		t.Fatalf("fixture log found=%t error=%v", found, err)
	}
	batch, err := run.NewBatch(handle.ID(), 0, 0, log.Entries[0].Record, log.Entries[1].Record)
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

type postgresDefinition struct{ descriptor run.Descriptor }

func (p *postgresDefinition) Descriptor() run.Descriptor { return p.descriptor }

func (p *postgresDefinition) Start(input run.Payload) (run.Execution, error) {
	return &postgresExecution{input: input}, nil
}

func (p *postgresDefinition) Restore(_ context.Context, point run.RestorePoint) (run.Execution, error) {
	return p.Start(point.Input)
}

type postgresExecution struct{ input run.Payload }

func (p *postgresExecution) Step(_ context.Context, turn run.Turn) (run.Transition, error) {
	return run.Complete(p.input)
}

func (p *postgresExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState("postgres.fixture", struct{}{})
}

func TestRetryRequiresIdenticalStoredRecordBytes(t *testing.T) {
	fixture := newPostgresFixture(t)
	store := fixture.store(t, nil)
	batch := postgresInitialBatch(t)
	if err := store.Append(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	tag, err := fixture.pool.Exec(t.Context(), "UPDATE log SET body = body || decode('20','hex') WHERE lsn=2")
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("altered wire: %v %v", tag, err)
	}
	if err := store.Append(t.Context(), batch); !errors.Is(err, run.ErrEpochConflict) {
		t.Fatalf("different record bytes acknowledged as identical: %v", err)
	}
}
