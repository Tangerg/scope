//go:build unix

package main

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
)

func TestMCPProcessBoundary(t *testing.T) {
	binary := buildExpert(t)
	t.Run("authorized result and refusal", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		peer := openExpert(ctx, t, binary)
		prompt, err := fetchSystemPrompt(ctx, peer.session, briefingTopic)
		if err != nil || !strings.Contains(prompt, "Independent research") {
			t.Fatalf("external prompt=%q error=%v", prompt, err)
		}
		for _, permit := range []bool{false, true} {
			runtime := managedRuntime(t, run.NewMemoryStore())
			program := peerProgram(ctx, t, runtime.Build(), peer, permit, briefingQuery)
			brief, err := runBriefing(ctx, runtime, program, prompt, briefingTopic)
			if err != nil {
				t.Fatal(err)
			}
			if permit {
				peer.await(ctx, t, expertStarted)
				if !slices.Equal(brief.Sources, []string{expertSourceURL}) || brief.ToolError != "" || peer.status(ctx, t).Calls != 1 {
					t.Fatalf("authorized brief=%+v", brief)
				}
			} else if len(brief.Sources) != 0 || !strings.Contains(brief.ToolError, "not authorized") || peer.status(ctx, t).Calls != 0 {
				t.Fatalf("refused brief=%+v", brief)
			}
		}
	})
	t.Run("cancellation reaches the peer without closing its session", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		peer := openExpert(ctx, t, binary)
		store := run.NewMemoryStore()
		runtime := managedRuntime(t, store)
		program := peerProgram(ctx, t, runtime.Build(), peer, true, expertWaitQuery)
		root := startManagedBriefing(ctx, t, runtime, program)
		peer.await(ctx, t, expertStarted)
		// The MCP SDK can close the connection if a write is interrupted. The
		// answer to another request shows that the first write has returned.
		if status := peer.status(ctx, t); status.Calls != 1 || status.Canceled != 0 {
			t.Fatalf("status = %+v, want one search that is still running", status)
		}
		if err := root.Cancel(ctx, run.Cancellation{Target: root.ID(), Reason: "stop the external search"}); err != nil {
			t.Fatal(err)
		}
		peer.await(ctx, t, expertCanceled)
		awaitUnknown(ctx, t, runtime, root.ID())
		if _, err := root.Await(ctx); err != nil {
			t.Fatal(err)
		}
		if status := peer.status(ctx, t); status.Calls != 1 || status.Canceled != 1 {
			t.Fatalf("peer cancellation=%+v", status)
		}
		assertCanceledWithUnknown(t, loadLog(ctx, t, store, root.ID()))
	})
	t.Run("reconnection cannot replay or settle an uncertain call", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		peer := openExpert(ctx, t, binary)
		store := run.NewMemoryStore()
		runtime := managedRuntime(t, store)
		program := peerProgram(ctx, t, runtime.Build(), peer, true, expertDisconnectQuery)
		root := startManagedBriefing(ctx, t, runtime, program)
		peer.await(ctx, t, expertStarted)
		awaitUnknown(ctx, t, runtime, root.ID())
		if result, err := peer.command.Wait(); err != nil || result.ExitCode != expertExitCode {
			t.Fatalf("expert exit=%+v error=%v", result, err)
		}
		if err := runtime.Close(ctx); err != nil {
			t.Fatal(err)
		}
		before := loadLog(ctx, t, store, root.ID())
		original := unknownRequest(t, before)
		reconnected := openExpert(ctx, t, binary)
		replacement := managedRuntime(t, store)
		revoked := peerProgram(ctx, t, replacement.Build(), reconnected, false, expertDisconnectQuery)
		if revoked.Ref() != program.Ref() {
			t.Fatal("an Effect-side change altered the Program binding")
		}
		restored, err := replacement.Recover(ctx, revoked, before.Root)
		if err != nil {
			t.Fatal(err)
		}
		if current := unknownRequest(t, loadLog(ctx, t, store, before.Root)); current.ID() != original.ID() {
			t.Fatal("reconnection changed the uncertain Effect identity")
		}
		if status := reconnected.status(ctx, t); status.Calls != 0 {
			t.Fatalf("recovery replayed an uncertain call: %+v", status)
		}
		if cancelErr := restored.Cancel(ctx, run.Cancellation{Target: restored.ID(), Reason: "leave the remote outcome unresolved"}); cancelErr != nil {
			t.Fatal(cancelErr)
		}
		if _, awaitErr := restored.Await(ctx); awaitErr != nil {
			t.Fatal(awaitErr)
		}
		unresolved := loadLog(ctx, t, store, before.Root)
		if assertCanceledWithUnknown(t, unresolved).ID() != original.ID() {
			t.Fatal("cancellation erased uncertainty")
		}
		fresh := peerProgram(ctx, t, replacement.Build(), reconnected, true, briefingQuery)
		brief, err := runBriefing(ctx, replacement, fresh, "Use the external expert.", briefingTopic)
		if err != nil || !slices.Equal(brief.Sources, []string{expertSourceURL}) {
			t.Fatalf("fresh task after reconnect=%+v error=%v", brief, err)
		}
		reconnected.await(ctx, t, expertStarted)
		if status := reconnected.status(ctx, t); status.Calls != 1 {
			t.Fatalf("fresh task calls=%+v", status)
		}
		if loadLog(ctx, t, store, before.Root).Head() != unresolved.Head() {
			t.Fatal("a fresh task advanced the unresolved execution")
		}
	})
}

func peerProgram(ctx context.Context, t *testing.T, build run.Build, peer *stdioPeer, permit bool, query string) run.Program[interaction.Input, interaction.Output] {
	t.Helper()
	program, err := newBriefingProgram(ctx, build, briefingConfig{Session: peer.session, AllowSearch: permit, Query: query})
	if err != nil {
		t.Fatal(err)
	}
	return program
}

func managedRuntime(t *testing.T, store *run.MemoryStore) *run.Runtime {
	t.Helper()
	runtime, err := run.New(t.Context(), run.Config{Store: store, Build: briefingBuild})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := runtime.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return runtime
}

func startManagedBriefing(ctx context.Context, t *testing.T, runtime *run.Runtime, program run.Program[interaction.Input, interaction.Output]) *run.Handle[interaction.Output] {
	t.Helper()
	input, err := briefingInput("Use the external expert.", briefingTopic)
	if err != nil {
		t.Fatal(err)
	}
	root, err := runtime.Start(ctx, program, run.StartRequest[interaction.Input]{ID: run.StartID{Scope: "test", Key: rand.Text()}, Input: input})
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func awaitUnknown(ctx context.Context, t *testing.T, runtime *run.Runtime, root run.ProcessID) {
	t.Helper()
	for entry, err := range runtime.Follow(ctx, root, 0) {
		if err != nil {
			t.Fatal(err)
		}
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.Outcome.Status() == run.SettlementStatusUnknown {
			return
		}
	}
	t.Fatal("interaction exited without preserving its uncertain call")
}

func loadLog(ctx context.Context, t *testing.T, store run.Store, root run.ProcessID) run.Log {
	t.Helper()
	log, found, err := store.Load(ctx, root)
	if err != nil || !found {
		t.Fatalf("load authoritative log: found=%t error=%v", found, err)
	}
	return log
}

func unknownRequest(t *testing.T, log run.Log) run.EffectRequest {
	t.Helper()
	inspection, err := log.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	var requests []run.EffectRequest
	for _, process := range inspection.Processes {
		for _, effect := range process.PendingEffects {
			if effect.Outcome.Status() == run.SettlementStatusUnknown {
				requests = append(requests, effect.Request)
			}
		}
	}
	if len(requests) != 1 {
		t.Fatalf("unknown requests=%d, want 1", len(requests))
	}
	return requests[0]
}

func assertCanceledWithUnknown(t *testing.T, log run.Log) run.EffectRequest {
	t.Helper()
	inspection, err := log.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if root, found := inspection.Process(inspection.Root); !found || root.Status != run.StatusCanceled {
		t.Fatal("cancellation did not end the tree")
	}
	request := unknownRequest(t, log)
	for _, entry := range log.Entries {
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.ID == request.ID() && settled.Outcome.Status() != run.SettlementStatusUnknown {
			t.Fatal("cancellation invented the lost call's outcome")
		}
	}
	return request
}
