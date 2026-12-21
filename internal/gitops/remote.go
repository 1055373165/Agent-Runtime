package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"anvil.dev/anvil/internal/sandbox"
)

func (m *Manager) FetchBranch(ctx context.Context, remote string, branch string) error {
	rem := defaultRemote(remote)
	res, err := m.gitNetwork(ctx, "fetch", rem, strings.TrimSpace(branch))
	if err != nil || res.ExitCode != 0 {
		return fmt.Errorf("git fetch %s %s failed: %s %v", rem, branch, strings.TrimSpace(res.Stderr), err)
	}
	return nil
}

func (m *Manager) CheckoutBranch(ctx context.Context, remote string, branch string) (string, error) {
	name := strings.TrimSpace(branch)
	if name == "" {
		return "", fmt.Errorf("branch name must not be empty")
	}
	rem := defaultRemote(remote)

	if cur, err := m.CurrentBranch(ctx); err == nil && cur == name {
		return name, nil
	}

	if m.refExists(ctx, "refs/heads/"+name) {
		res, err := m.git(ctx, "checkout", name)
		if err != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git checkout %s failed: %s %v", name, strings.TrimSpace(res.Stderr), err)
		}
		return name, nil
	}

	_ = m.FetchBranch(ctx, rem, name)
	if m.refExists(ctx, "refs/remotes/"+rem+"/"+name) {
		res, err := m.git(ctx, "checkout", "-b", name, "--track", rem+"/"+name)
		if err != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git checkout tracking %s/%s failed: %s %v", rem, name, strings.TrimSpace(res.Stderr), err)
		}
		return name, nil
	}

	res, err := m.git(ctx, "checkout", "-b", name)
	if err != nil || res.ExitCode != 0 {
		return "", fmt.Errorf("git checkout -b %s failed: %s %v", name, strings.TrimSpace(res.Stderr), err)
	}
	return name, nil
}

func (m *Manager) CreateWorktreeForBranch(ctx context.Context, remote string, branch string, relPath string) (string, error) {
	name := strings.TrimSpace(branch)
	if name == "" {
		return "", fmt.Errorf("branch name must not be empty")
	}
	rem := defaultRemote(remote)
	target, err := sandbox.ResolveSafePath(m.runner.WorkspaceRoot, relPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}

	_ = m.FetchBranch(ctx, rem, name)

	if m.refExists(ctx, "refs/heads/"+name) {
		res, err := m.git(ctx, "worktree", "add", target, name)
		if err == nil && res.ExitCode == 0 {
			return target, nil
		}
		if m.refExists(ctx, "refs/remotes/"+rem+"/"+name) {
			detRes, detErr := m.git(ctx, "worktree", "add", "--detach", target, rem+"/"+name)
			if detErr != nil || detRes.ExitCode != 0 {
				return "", fmt.Errorf("git worktree add detach %s/%s failed: %s %v", rem, name, strings.TrimSpace(detRes.Stderr), detErr)
			}
			return target, nil
		}
		return "", fmt.Errorf("git worktree add %s failed: %s %v", name, strings.TrimSpace(res.Stderr), err)
	}

	if m.refExists(ctx, "refs/remotes/"+rem+"/"+name) {
		res, err := m.git(ctx, "worktree", "add", "-b", name, target, rem+"/"+name)
		if err != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git worktree add -b %s from %s/%s failed: %s %v", name, rem, name, strings.TrimSpace(res.Stderr), err)
		}
		return target, nil
	}

	res, err := m.git(ctx, "worktree", "add", "-b", name, target)
	if err != nil || res.ExitCode != 0 {
		return "", fmt.Errorf("git worktree add -b %s failed: %s %v", name, strings.TrimSpace(res.Stderr), err)
	}
	return target, nil
}

func (m *Manager) PushHeadToBranch(ctx context.Context, remote string, targetBranch string) error {
	rem := defaultRemote(remote)
	branch := strings.TrimSpace(targetBranch)
	if branch == "" {
		return fmt.Errorf("target branch must not be empty")
	}
	refspec := fmt.Sprintf("HEAD:refs/heads/%s", branch)
	res, err := m.gitNetwork(ctx, "push", rem, refspec)
	if err != nil || res.ExitCode != 0 {
		return fmt.Errorf("git push %s %s failed: %s %v", rem, refspec, strings.TrimSpace(res.Stderr), err)
	}
	return nil
}

func (m *Manager) MergeAndPushIntoBranch(
	ctx context.Context,
	remote string,
	sourceRef string,
	targetBranch string,
	message string,
) (string, error) {
	rem := defaultRemote(remote)
	src := strings.TrimSpace(sourceRef)
	dst := strings.TrimSpace(targetBranch)
	if src == "" || dst == "" {
		return "", fmt.Errorf("source ref and target branch are required")
	}

	_ = m.FetchBranch(ctx, rem, dst)
	baseRef := rem + "/" + dst
	if !m.refExists(ctx, "refs/remotes/"+rem+"/"+dst) {
		if m.refExists(ctx, "refs/heads/"+dst) {
			baseRef = dst
		} else {
			return "", fmt.Errorf("target branch %q not found locally or on remote %q", dst, rem)
		}
	}

	relMergeWT := filepath.Join(".anvil", "worktrees", fmt.Sprintf("merge-%d", time.Now().UnixNano()))
	mergePath, err := sandbox.ResolveSafePath(m.runner.WorkspaceRoot, relMergeWT)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(mergePath), 0o755); err != nil {
		return "", err
	}

	addRes, err := m.git(ctx, "worktree", "add", "--detach", mergePath, baseRef)
	if err != nil || addRes.ExitCode != 0 {
		return "", fmt.Errorf("create merge worktree at %s failed: %s %v", baseRef, strings.TrimSpace(addRes.Stderr), err)
	}
	defer func() {
		_ = m.RemoveWorktree(context.Background(), relMergeWT)
	}()

	wtRunner, err := sandbox.NewRunner(mergePath)
	if err != nil {
		return "", err
	}
	wtMgr := NewManager(wtRunner)

	mergeMsg := strings.TrimSpace(message)
	if mergeMsg == "" {
		mergeMsg = fmt.Sprintf("merge: integrate %s into %s", src, dst)
	}
	mergeRes, err := wtMgr.MergeNoFF(ctx, src, mergeMsg)
	if err != nil {
		return "", err
	}
	if mergeRes.Conflicted {
		_ = wtMgr.AbortMerge(ctx)
		return "", fmt.Errorf("merge conflict integrating %s into %s: conflicted files %v", src, dst, mergeRes.ConflictedFiles)
	}

	if err := wtMgr.PushHeadToBranch(ctx, rem, dst); err != nil {
		return "", err
	}
	return mergeRes.CommitSHA, nil
}

func (m *Manager) refExists(ctx context.Context, ref string) bool {
	res, err := m.git(ctx, "show-ref", "--verify", "--quiet", ref)
	return err == nil && res.ExitCode == 0
}

func (m *Manager) gitNetwork(ctx context.Context, args ...string) (sandbox.ExecResult, error) {
	return m.runner.RunCommand(ctx, sandbox.ExecRequest{
		Command:      "git",
		Args:         args,
		WorkDir:      m.runner.WorkspaceRoot,
		Timeout:      90 * time.Second,
		AllowNetwork: true,
	})
}

func defaultRemote(remote string) string {
	rem := strings.TrimSpace(remote)
	if rem == "" {
		return "origin"
	}
	return rem
}
