package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/gitops"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

func TestValidateSlicePlanDisjointnessAndCycles(t *testing.T) {
	valid := domain.SlicePlan{
		Goal:             "build two packages and wire them",
		ArchitectureSpec: "# Spec",
		Slices: []domain.ContextSlice{
			{ID: "S1", Title: "alpha", OwnedPaths: []string{"pkg/alpha"}},
			{ID: "S2", Title: "beta", OwnedPaths: []string{"pkg/beta"}},
			{ID: "S3", Title: "wire", OwnedPaths: []string{"cmd/app", "pkg/alpha/wire.go"}, DependsOn: []string{"S1", "S2"}},
		},
	}
	if err := ValidateSlicePlan(valid); err != nil {
		t.Fatalf("expected valid DAG with serialized downstream overlap to pass: %v", err)
	}

	waves, err := ComputeWaves(valid.Slices)
	if err != nil {
		t.Fatalf("ComputeWaves: %v", err)
	}
	if len(waves) != 2 || len(waves[0]) != 2 || waves[1][0] != "S3" {
		t.Fatalf("unexpected waves: %+v", waves)
	}

	overlapping := domain.SlicePlan{
		Goal:             "conflict",
		ArchitectureSpec: "# Spec",
		Slices: []domain.ContextSlice{
			{ID: "S1", Title: "a", OwnedPaths: []string{"pkg/core"}},
			{ID: "S2", Title: "b", OwnedPaths: []string{"pkg/core/sub"}},
		},
	}
	if err := ValidateSlicePlan(overlapping); err == nil || !strings.Contains(err.Error(), "concurrent ownership conflict") {
		t.Fatalf("expected concurrent ownership conflict error, got: %v", err)
	}

	cyclic := domain.SlicePlan{
		Goal:             "cycle",
		ArchitectureSpec: "# Spec",
		Slices: []domain.ContextSlice{
			{ID: "S1", Title: "a", OwnedPaths: []string{"pkg/a"}, DependsOn: []string{"S2"}},
			{ID: "S2", Title: "b", OwnedPaths: []string{"pkg/b"}, DependsOn: []string{"S1"}},
		},
	}
	if err := ValidateSlicePlan(cyclic); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle detection error, got: %v", err)
	}
}

type sequenceProvider struct {
	idx       int
	responses []string
}

func (p *sequenceProvider) Name() string { return "seq-mock" }

func (p *sequenceProvider) Stream(_ context.Context, _ provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	text := p.responses[p.idx]
	p.idx++
	return provider.Response{
		Message:    domain.Message{Role: domain.RoleAssistant, Text: text},
		StopReason: domain.StopReasonEndTurn,
		Usage:      domain.TokenUsage{InputTokens: 50, OutputTokens: 30},
	}, nil
}

func TestPlanSlicesSelfCorrectsOverlap(t *testing.T) {
	mock := &sequenceProvider{
		responses: []string{
			`{"architecture_spec":"# Spec","slices":[{"id":"S1","title":"A","owned_paths":["pkg/x"]},{"id":"S2","title":"B","owned_paths":["pkg/x/sub"]}]}`,
			`{"architecture_spec":"# Spec","slices":[{"id":"S1","title":"A","owned_paths":["pkg/x"]},{"id":"S2","title":"B","owned_paths":["pkg/y"]}]}`,
		},
	}
	plan, _, err := PlanSlices(context.Background(), mock, "mock-model", "sys", domain.GoalInput{Goal: "Split cleanly"}, "")
	if err != nil {
		t.Fatalf("expected planner self-correction to succeed, got: %v", err)
	}
	if len(plan.Slices) != 2 || mock.idx != 2 {
		t.Fatalf("expected 2 slices after 2 attempts, got slices=%d attempts=%d", len(plan.Slices), mock.idx)
	}
}

func TestMergeCoordinatorResolvesConflictAndPublishesArtifacts(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	for _, cmd := range []string{
		"git init -b main",
		"git config user.email test@agent-runtime.local",
		"git config user.name AgentTest",
	} {
		if res, err := runner.RunShell(context.Background(), cmd, 10*time.Second, false); err != nil || res.ExitCode != 0 {
			t.Fatalf("setup %q failed: %s %v", cmd, res.Stderr, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".agentrt/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "registry.txt"), []byte("header\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := runner.RunShell(context.Background(), "git add -A && git commit -m 'init'", 10*time.Second, false); err != nil || res.ExitCode != 0 {
		t.Fatalf("init commit: %s %v", res.Stderr, err)
	}

	mgr := gitops.NewManager(runner)
	baseHead, err := mgr.HeadSHA(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	b1, wt1, err := mgr.CreateWorktreeFrom(context.Background(), "feat/s1", ".agentrt/worktrees/s1", baseHead)
	if err != nil {
		t.Fatal(err)
	}
	b2, wt2, err := mgr.CreateWorktreeFrom(context.Background(), "feat/s2", ".agentrt/worktrees/s2", baseHead)
	if err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(filepath.Join(wt1, "registry.txt"), []byte("header\nalpha\n"), 0o644)
	r1, _ := sandbox.NewRunner(wt1)
	if _, err := gitops.NewManager(r1).AtomicCommit(context.Background(), "feat: alpha"); err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(filepath.Join(wt2, "registry.txt"), []byte("header\nbeta\n"), 0o644)
	r2, _ := sandbox.NewRunner(wt2)
	if _, err := gitops.NewManager(r2).AtomicCommit(context.Background(), "feat: beta"); err != nil {
		t.Fatal(err)
	}

	bus, err := OpenArtifactBus(filepath.Join(root, ".agentrt", "runs", "r1"), "r1")
	if err != nil {
		t.Fatal(err)
	}

	resolverMock := &sequenceProvider{
		responses: []string{
			`{"resolved_content":"header\nalpha\nbeta\n"}`,
		},
	}

	coord := &MergeCoordinator{
		RunID:         "r1",
		WorkspaceRoot: root,
		GitMgr:        mgr,
		Provider:      resolverMock,
		Model:         "mock-model",
		DisablePolicy: true,
		Bus:           bus,
	}

	out1, err := coord.IntegrateSlice(context.Background(), domain.ContextSlice{
		ID: "S1", Title: "Alpha", Branch: b1, OwnedPaths: []string{"registry.txt"},
	}, "# Spec")
	if err != nil || out1.HadConflict {
		t.Fatalf("expected clean first merge, got %+v err=%v", out1, err)
	}

	out2, err := coord.IntegrateSlice(context.Background(), domain.ContextSlice{
		ID: "S2", Title: "Beta", Branch: b2, OwnedPaths: []string{"registry.txt"},
	}, "# Spec")
	if err != nil || !out2.HadConflict || out2.MergeCommitSHA == "" {
		t.Fatalf("expected resolved conflict merge for S2, got %+v err=%v", out2, err)
	}

	finalBytes, err := os.ReadFile(filepath.Join(root, "registry.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(finalBytes) != "header\nalpha\nbeta\n" {
		t.Fatalf("unexpected resolved file content: %q", string(finalBytes))
	}

	if len(bus.All()) != 3 {
		t.Fatalf("expected 3 bus envelopes (S1 proof + S2 conflict fix + S2 proof), got %d", len(bus.All()))
	}
}
