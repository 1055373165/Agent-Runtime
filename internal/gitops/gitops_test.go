package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

func TestGitOpsFeatureBranchDiffAndAtomicCommit(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	initCommands := []string{
		"git init -b main",
		"git config user.email test@agent-runtime.local",
		"git config user.name AgentTest",
	}
	for _, c := range initCommands {
		res, runErr := runner.RunShell(context.Background(), c, 10*time.Second, false)
		if runErr != nil || res.ExitCode != 0 {
			t.Fatalf("setup %q failed: %s %v", c, res.Stderr, runErr)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := runner.RunShell(context.Background(), "git add README.md && git commit -m 'init'", 10*time.Second, false); err != nil || res.ExitCode != 0 {
		t.Fatalf("initial commit failed: %s %v", res.Stderr, err)
	}

	mgr := NewManager(runner)
	if !mgr.IsRepo(context.Background()) {
		t.Fatalf("expected IsRepo to return true")
	}

	branch, err := mgr.EnsureFeatureBranch(context.Background(), "feat/Add Cache Layer")
	if err != nil {
		t.Fatalf("EnsureFeatureBranch: %v", err)
	}
	if branch != "feat/add-cache-layer" {
		t.Fatalf("unexpected branch name: %s", branch)
	}

	if err := os.WriteFile(filepath.Join(root, "cache.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff, err := mgr.ReviewDiff(context.Background(), 8192)
	if err != nil {
		t.Fatalf("ReviewDiff: %v", err)
	}
	if !strings.Contains(diff, "new file: cache.go") {
		t.Fatalf("expected untracked file content in ReviewDiff, got:\n%s", diff)
	}

	sha, err := mgr.AtomicCommit(context.Background(), "feat: add cache")
	if err != nil {
		t.Fatalf("AtomicCommit: %v", err)
	}
	if sha == "" {
		t.Fatalf("expected non-empty commit SHA")
	}

	hasChanges, err := mgr.HasChanges(context.Background())
	if err != nil {
		t.Fatalf("HasChanges: %v", err)
	}
	if hasChanges {
		t.Fatalf("expected clean working tree after AtomicCommit")
	}
}
