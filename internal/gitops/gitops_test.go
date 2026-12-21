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

func TestWorktreeCleanMergeAndConflictResolutionLifecycle(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	setup := []string{
		"git init -b main",
		"git config user.email test@agent-runtime.local",
		"git config user.name AgentTest",
	}
	for _, c := range setup {
		if res, err := runner.RunShell(context.Background(), c, 10*time.Second, false); err != nil || res.ExitCode != 0 {
			t.Fatalf("setup %q failed: %s %v", c, res.Stderr, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".agentrt/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := runner.RunShell(context.Background(), "git add -A && git commit -m 'base'", 10*time.Second, false); err != nil || res.ExitCode != 0 {
		t.Fatalf("base commit failed: %s %v", res.Stderr, err)
	}

	mgr := NewManager(runner)
	baseHead, err := mgr.HeadSHA(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	b1, wt1, err := mgr.CreateWorktreeFrom(context.Background(), "feat/slice-1", ".agentrt/worktrees/s1", baseHead)
	if err != nil {
		t.Fatalf("CreateWorktreeFrom s1: %v", err)
	}
	b2, wt2, err := mgr.CreateWorktreeFrom(context.Background(), "feat/slice-2", ".agentrt/worktrees/s2", baseHead)
	if err != nil {
		t.Fatalf("CreateWorktreeFrom s2: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wt1, "shared.txt"), []byte("slice-1-change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt1Runner, _ := sandbox.NewRunner(wt1)
	if _, err := NewManager(wt1Runner).AtomicCommit(context.Background(), "feat: s1"); err != nil {
		t.Fatalf("wt1 commit: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wt2, "shared.txt"), []byte("slice-2-change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt2Runner, _ := sandbox.NewRunner(wt2)
	if _, err := NewManager(wt2Runner).AtomicCommit(context.Background(), "feat: s2"); err != nil {
		t.Fatalf("wt2 commit: %v", err)
	}

	res1, err := mgr.MergeNoFF(context.Background(), b1, "merge s1")
	if err != nil || !res1.Merged || res1.Conflicted {
		t.Fatalf("expected clean merge for s1, got %+v err=%v", res1, err)
	}

	res2, err := mgr.MergeNoFF(context.Background(), b2, "merge s2")
	if err != nil {
		t.Fatalf("unexpected hard error on conflict merge: %v", err)
	}
	if !res2.Conflicted || len(res2.ConflictedFiles) != 1 || res2.ConflictedFiles[0] != "shared.txt" {
		t.Fatalf("expected conflict on shared.txt, got %+v", res2)
	}

	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("slice-1-and-2-merged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mergeSHA, err := mgr.CompleteMerge(context.Background(), res2.ConflictedFiles, "merge s2 resolved")
	if err != nil || mergeSHA == "" {
		t.Fatalf("CompleteMerge failed: sha=%q err=%v", mergeSHA, err)
	}

	if err := mgr.RemoveWorktree(context.Background(), ".agentrt/worktrees/s1"); err != nil {
		t.Fatalf("RemoveWorktree s1: %v", err)
	}
	if err := mgr.RemoveWorktree(context.Background(), ".agentrt/worktrees/s2"); err != nil {
		t.Fatalf("RemoveWorktree s2: %v", err)
	}
	if err := mgr.DeleteBranch(context.Background(), b1); err != nil {
		t.Fatalf("DeleteBranch b1: %v", err)
	}
	if err := mgr.DeleteBranch(context.Background(), b2); err != nil {
		t.Fatalf("DeleteBranch b2: %v", err)
	}
}
