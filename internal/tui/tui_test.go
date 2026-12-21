package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/orchestrator"
	"github.com/1055373165/Agent-Runtime/internal/store"
)

func TestRenderSnapshotSingleRunAndOrchestratorDashboard(t *testing.T) {
	root := t.TempDir()

	rs, err := store.Open(root, "single-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.SaveCheckpoint(domain.Checkpoint{
		RunID:           "single-1",
		Phase:           domain.PhaseDeveloping,
		Branch:          "feat/agentrt-single-1",
		Step:            4,
		ActiveFeatureID: "F1",
		CumulativeUsage: domain.TokenUsage{
			InputTokens:     1000,
			OutputTokens:    250,
			CacheReadTokens: 3000,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := rs.SaveLedger(domain.FeatureLedger{
		Goal: "demo",
		Features: []domain.FeatureItem{
			{ID: "F1", Title: "Add cache", Passes: true, CommitSHA: "abc1234"},
			{ID: "F2", Title: "Add metrics", Passes: false},
		},
	}); err != nil {
		t.Fatal(err)
	}
	_ = rs.AppendEvent("llm_turn", 4, map[string]int{"tokens": 100})

	singleFrame, err := RenderSnapshot(root, "single-1", RenderOptions{Color: false, MaxEvents: 5})
	if err != nil {
		t.Fatalf("RenderSnapshot single: %v", err)
	}
	if !strings.Contains(singleFrame, "75.0%") || !strings.Contains(singleFrame, "[PASS] F1") || !strings.Contains(singleFrame, "llm_turn") {
		t.Fatalf("unexpected single dashboard output:\n%s", singleFrame)
	}

	orchDir := filepath.Join(root, ".agentrt", "runs", "orch-1")
	if err := os.MkdirAll(orchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bus, err := orchestrator.OpenArtifactBus(orchDir, "orch-1")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = bus.Publish("S1", domain.ArtifactCommitProof, "S1 merged cleanly", nil)

	st := domain.OrchestratorState{
		RunID:             "orch-1",
		IntegrationBranch: "feat/agentrt-orch-orch-1",
		Phase:             domain.PhaseCompleted,
		UpdatedAt:         time.Now().UTC(),
		CumulativeUsage:   domain.TokenUsage{InputTokens: 500, OutputTokens: 200, CacheReadTokens: 1500},
		Plan: domain.SlicePlan{
			Slices: []domain.ContextSlice{
				{ID: "S1", Title: "Alpha", OwnedPaths: []string{"pkg/a"}, Status: domain.SliceCompleted, MergeCommitSHA: "def5678"},
			},
		},
	}
	raw, _ := json.Marshal(st)
	if err := os.WriteFile(filepath.Join(orchDir, "orchestrator-state.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	orchFrame, err := RenderSnapshot(root, "orch-1", RenderOptions{Color: false})
	if err != nil {
		t.Fatalf("RenderSnapshot orchestrator: %v", err)
	}
	if !strings.Contains(orchFrame, "BOUNDED-CONTEXT MULTI-AGENT") || !strings.Contains(orchFrame, "[DONE] S1") || !strings.Contains(orchFrame, "TYPED ARTIFACT BUS") {
		t.Fatalf("unexpected orchestrator dashboard output:\n%s", orchFrame)
	}
}
