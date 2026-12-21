package store

import (
	"strings"
	"testing"

	"anvil.dev/anvil/internal/domain"
)

func TestRunStoreCheckpointAndMonotonicLedger(t *testing.T) {
	tmp := t.TempDir()
	rs, err := Open(tmp, "run-001")
	if err != nil {
		t.Fatalf("open run store: %v", err)
	}

	cp := domain.Checkpoint{
		RunID: "run-001",
		Goal:  domain.GoalInput{Goal: "add health endpoint", Workspace: tmp},
		Phase: domain.PhaseDeveloping,
		Step:  3,
	}
	if err := rs.SaveCheckpoint(cp); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}
	loaded, err := rs.LoadCheckpoint()
	if err != nil {
		t.Fatalf("load checkpoint: %v", err)
	}
	if loaded.Step != 3 || loaded.Phase != domain.PhaseDeveloping {
		t.Fatalf("unexpected checkpoint: %+v", loaded)
	}

	ledger := domain.FeatureLedger{
		Goal: "add health endpoint",
		Features: []domain.FeatureItem{
			{ID: "f1", Title: "HTTP handler", Passes: false},
			{ID: "f2", Title: "Unit test", Passes: false},
		},
	}
	if err := rs.SaveLedger(ledger); err != nil {
		t.Fatalf("save initial ledger: %v", err)
	}

	if err := ledger.MarkPassed("f1", "abc123"); err != nil {
		t.Fatalf("mark passed: %v", err)
	}
	if err := rs.SaveLedger(ledger); err != nil {
		t.Fatalf("save progressed ledger: %v", err)
	}

	broken := domain.FeatureLedger{
		Goal: "add health endpoint",
		Features: []domain.FeatureItem{
			{ID: "f1", Title: "HTTP handler", Passes: true},
		},
	}
	if err := rs.SaveLedger(broken); err == nil {
		t.Fatal("expected error when removing a feature from immutable ledger")
	}

	if err := rs.AppendEvent("step_started", 1, map[string]any{"ok": true}); err != nil {
		t.Fatalf("append event: %v", err)
	}
}

func TestRunStoreStepSnapshotsAndRewind(t *testing.T) {
	dir := t.TempDir()
	rs, err := Open(dir, "rewind-1")
	if err != nil {
		t.Fatal(err)
	}

	if err := rs.SaveCheckpoint(domain.Checkpoint{
		RunID: "rewind-1",
		Phase: domain.PhaseDeveloping,
		Step:  1,
		Messages: []domain.Message{
			{Role: domain.RoleUser, Text: "step-1-state"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := rs.SaveCheckpoint(domain.Checkpoint{
		RunID:     "rewind-1",
		Phase:     domain.PhaseFailed,
		Step:      3,
		LastError: "bad detour",
	}); err != nil {
		t.Fatal(err)
	}

	steps, err := rs.ListStepSnapshots()
	if err != nil || len(steps) != 2 || steps[0] != 1 || steps[1] != 3 {
		t.Fatalf("unexpected step snapshots: %v err=%v", steps, err)
	}

	rewound, err := rs.RewindToStep(1)
	if err != nil {
		t.Fatalf("RewindToStep(1): %v", err)
	}
	if rewound.Step != 1 || rewound.Phase != domain.PhaseDeveloping || len(rewound.Messages) != 1 {
		t.Fatalf("unexpected rewound checkpoint: %+v", rewound)
	}

	loaded, err := rs.LoadCheckpoint()
	if err != nil || loaded.Step != 1 {
		t.Fatalf("expected active checkpoint to be rewound to step 1, got %+v err=%v", loaded, err)
	}
}

func TestRunStoreRejectsPathTraversalAndHandlesLargeTranscript(t *testing.T) {
	dir := t.TempDir()
	for _, badID := range []string{"", "../escape", "a/b", `a\b`} {
		if _, err := Open(dir, badID); err == nil {
			t.Fatalf("expected invalid runID %q to be rejected", badID)
		}
	}

	rs, err := Open(dir, "large-transcript")
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.AppendEvent("big_payload", 1, map[string]any{"data": strings.Repeat("x", 160*1024)}); err != nil {
		t.Fatalf("AppendEvent large: %v", err)
	}

	reopened, err := Open(dir, "large-transcript")
	if err != nil {
		t.Fatalf("reopen large transcript failed: %v", err)
	}
	if err := reopened.AppendEvent("follow_up", 2, map[string]any{"ok": true}); err != nil {
		t.Fatalf("follow up append failed: %v", err)
	}
}

func BenchmarkRunStoreCheckpointAndAppend(b *testing.B) {
	rs, err := Open(b.TempDir(), "bench-run")
	if err != nil {
		b.Fatal(err)
	}
	cp := domain.Checkpoint{RunID: "bench-run", Phase: domain.PhaseDeveloping}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cp.Step = i
		if err := rs.SaveCheckpoint(cp); err != nil {
			b.Fatal(err)
		}
		if err := rs.AppendEvent("step", i, map[string]int{"i": i}); err != nil {
			b.Fatal(err)
		}
	}
}
