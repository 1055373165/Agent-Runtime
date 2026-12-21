package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type MergeResult struct {
	Merged          bool
	CommitSHA       string
	Conflicted      bool
	ConflictedFiles []string
	Output          string
}

func (m *Manager) CreateWorktreeFrom(ctx context.Context, rawBranch string, relPath string, baseRef string) (string, string, error) {
	branch := sanitizeBranchName(rawBranch)
	target, err := sandbox.ResolveSafePath(m.runner.WorkspaceRoot, relPath)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", "", err
	}

	args := []string{"worktree", "add", "-b", branch, target}
	if strings.TrimSpace(baseRef) != "" {
		args = append(args, strings.TrimSpace(baseRef))
	}

	res, err := m.git(ctx, args...)
	if err != nil || res.ExitCode != 0 {
		return "", "", fmt.Errorf("git worktree add failed: %s %v", strings.TrimSpace(res.Stderr), err)
	}
	return branch, target, nil
}

func (m *Manager) MergeNoFF(ctx context.Context, sourceBranch string, message string) (MergeResult, error) {
	branch := strings.TrimSpace(sourceBranch)
	if branch == "" {
		return MergeResult{}, fmt.Errorf("source branch must not be empty")
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = fmt.Sprintf("merge: integrate %s", branch)
	}

	res, err := m.git(ctx, "merge", "--no-ff", "-m", msg, branch)
	if err != nil {
		return MergeResult{}, err
	}
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)

	if res.ExitCode == 0 {
		sha, shaErr := m.HeadSHA(ctx)
		if shaErr != nil {
			return MergeResult{}, shaErr
		}
		return MergeResult{
			Merged:    true,
			CommitSHA: sha,
			Output:    combined,
		}, nil
	}

	conflicts, confErr := m.ConflictedFiles(ctx)
	if confErr == nil && len(conflicts) > 0 {
		return MergeResult{
			Merged:          false,
			Conflicted:      true,
			ConflictedFiles: conflicts,
			Output:          combined,
		}, nil
	}

	return MergeResult{
		Merged: false,
		Output: combined,
	}, fmt.Errorf("git merge %s failed: %s", branch, combined)
}

func (m *Manager) ConflictedFiles(ctx context.Context) ([]string, error) {
	res, err := m.git(ctx, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("git diff conflicted files failed: %s", strings.TrimSpace(res.Stderr))
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func (m *Manager) CompleteMerge(ctx context.Context, resolvedFiles []string, message string) (string, error) {
	if len(resolvedFiles) > 0 {
		args := append([]string{"add", "--"}, resolvedFiles...)
		addRes, err := m.git(ctx, args...)
		if err != nil || addRes.ExitCode != 0 {
			return "", fmt.Errorf("git add resolved files failed: %s %v", strings.TrimSpace(addRes.Stderr), err)
		}
	}

	commitArgs := []string{"commit", "--no-edit"}
	if strings.TrimSpace(message) != "" {
		commitArgs = []string{"commit", "-m", strings.TrimSpace(message)}
	}
	commitRes, err := m.git(ctx, commitArgs...)
	if err != nil || commitRes.ExitCode != 0 {
		return "", fmt.Errorf("git complete merge commit failed: %s %s %v", strings.TrimSpace(commitRes.Stdout), strings.TrimSpace(commitRes.Stderr), err)
	}
	return m.HeadSHA(ctx)
}

func (m *Manager) AbortMerge(ctx context.Context) error {
	res, err := m.git(ctx, "merge", "--abort")
	if err != nil || res.ExitCode != 0 {
		return fmt.Errorf("git merge --abort failed: %s %v", strings.TrimSpace(res.Stderr), err)
	}
	return nil
}

func (m *Manager) DeleteBranch(ctx context.Context, branchName string) error {
	res, err := m.git(ctx, "branch", "-D", strings.TrimSpace(branchName))
	if err != nil || res.ExitCode != 0 {
		return fmt.Errorf("git branch -D %s failed: %s %v", branchName, strings.TrimSpace(res.Stderr), err)
	}
	return nil
}

func (m *Manager) HeadSHA(ctx context.Context) (string, error) {
	res, err := m.git(ctx, "rev-parse", "--short", "HEAD")
	if err != nil || res.ExitCode != 0 {
		return "", fmt.Errorf("git rev-parse HEAD failed: %s %v", strings.TrimSpace(res.Stderr), err)
	}
	return strings.TrimSpace(res.Stdout), nil
}

func (m *Manager) CommitRangeDiff(ctx context.Context, baseRef string, headRef string, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 16 * 1024
	}
	res, err := m.git(ctx, "diff", fmt.Sprintf("%s..%s", strings.TrimSpace(baseRef), strings.TrimSpace(headRef)))
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("git diff range failed: %s", strings.TrimSpace(res.Stderr))
	}
	out := res.Stdout
	if len(out) > maxBytes {
		out = out[:maxBytes] + "\n... [diff truncated]"
	}
	return out, nil
}
