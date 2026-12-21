package gitops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"anvil.dev/anvil/internal/sandbox"
)

func TestGitOpsFeatureBranchDiffAndAtomicCommit(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	initCommands := []string{
		"git init -b main",
		"git config user.email test@anvil.local",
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
		"git config user.email test@anvil.local",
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
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".anvil/\n"), 0o644); err != nil {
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

	b1, wt1, err := mgr.CreateWorktreeFrom(context.Background(), "feat/slice-1", ".anvil/worktrees/s1", baseHead)
	if err != nil {
		t.Fatalf("CreateWorktreeFrom s1: %v", err)
	}
	b2, wt2, err := mgr.CreateWorktreeFrom(context.Background(), "feat/slice-2", ".anvil/worktrees/s2", baseHead)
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

	if err := mgr.RemoveWorktree(context.Background(), ".anvil/worktrees/s1"); err != nil {
		t.Fatalf("RemoveWorktree s1: %v", err)
	}
	if err := mgr.RemoveWorktree(context.Background(), ".anvil/worktrees/s2"); err != nil {
		t.Fatalf("RemoveWorktree s2: %v", err)
	}
	if err := mgr.DeleteBranch(context.Background(), b1); err != nil {
		t.Fatalf("DeleteBranch b1: %v", err)
	}
	if err := mgr.DeleteBranch(context.Background(), b2); err != nil {
		t.Fatalf("DeleteBranch b2: %v", err)
	}
}

func TestRemoteBranchWorktreePushAndLockFreeMergeIntoDev(t *testing.T) {
	bare := t.TempDir()
	bareRunner, err := sandbox.NewRunner(bare)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := bareRunner.RunShell(context.Background(), "git init --bare", 10*time.Second, false); err != nil || res.ExitCode != 0 {
		t.Fatalf("init bare remote: %s %v", res.Stderr, err)
	}

	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"git init -b main",
		"git config user.email test@anvil.local",
		"git config user.name AgentTest",
		"git remote add origin " + bare,
	} {
		if res, err := runner.RunShell(context.Background(), cmd, 10*time.Second, false); err != nil || res.ExitCode != 0 {
			t.Fatalf("setup %q failed: %s %v", cmd, res.Stderr, err)
		}
	}
	_ = os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".anvil/\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "app.txt"), []byte("v1\n"), 0o644)
	for _, cmd := range []string{
		"git add -A && git commit -m 'init'",
		"git push -u origin main",
		"git checkout -b feature/dev && git push -u origin feature/dev",
		"git checkout -b feature/test-ui && git push -u origin feature/test-ui",
		"git checkout feature/dev",
	} {
		if res, err := runner.RunShell(context.Background(), cmd, 10*time.Second, false); err != nil || res.ExitCode != 0 {
			t.Fatalf("seed remote %q failed: %s %v", cmd, res.Stderr, err)
		}
	}

	mgr := NewManager(runner)
	wtPath, err := mgr.CreateWorktreeForBranch(context.Background(), "origin", "feature/test-ui", ".anvil/worktrees/ui-1")
	if err != nil {
		t.Fatalf("CreateWorktreeForBranch: %v", err)
	}

	_ = os.WriteFile(filepath.Join(wtPath, "modal.css"), []byte(".save-as-input { width: 100%; }\n"), 0o644)
	wtRunner, _ := sandbox.NewRunner(wtPath)
	wtMgr := NewManager(wtRunner)
	sha, err := wtMgr.AtomicCommit(context.Background(), "style: stretch save-as input full width")
	if err != nil || sha == "" {
		t.Fatalf("AtomicCommit in worktree: %v", err)
	}
	if err := wtMgr.PushHeadToBranch(context.Background(), "origin", "feature/test-ui"); err != nil {
		t.Fatalf("PushHeadToBranch: %v", err)
	}

	mergeSHA, err := mgr.MergeAndPushIntoBranch(context.Background(), "origin", sha, "feature/dev", "merge feature/test-ui into feature/dev")
	if err != nil || mergeSHA == "" {
		t.Fatalf("MergeAndPushIntoBranch while feature/dev is checked out failed: sha=%q err=%v", mergeSHA, err)
	}

	_ = mgr.RemoveWorktree(context.Background(), ".anvil/worktrees/ui-1")
}
