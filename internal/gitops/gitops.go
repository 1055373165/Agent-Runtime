package gitops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type Manager struct {
	runner *sandbox.Runner
}

func NewManager(runner *sandbox.Runner) *Manager {
	return &Manager{runner: runner}
}

func (m *Manager) IsRepo(ctx context.Context) bool {
	res, err := m.git(ctx, "rev-parse", "--is-inside-work-tree")
	return err == nil && res.ExitCode == 0 && strings.TrimSpace(res.Stdout) == "true"
}

func (m *Manager) CurrentBranch(ctx context.Context) (string, error) {
	res, err := m.git(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("git current branch failed: %s", strings.TrimSpace(res.Stderr))
	}
	return strings.TrimSpace(res.Stdout), nil
}

func (m *Manager) EnsureFeatureBranch(ctx context.Context, rawName string) (string, error) {
	branch := sanitizeBranchName(rawName)
	current, err := m.CurrentBranch(ctx)
	if err == nil && current == branch {
		return branch, nil
	}

	existsRes, _ := m.git(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	if existsRes.ExitCode == 0 {
		res, err := m.git(ctx, "checkout", branch)
		if err != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git checkout %s failed: %s %v", branch, strings.TrimSpace(res.Stderr), err)
		}
		return branch, nil
	}

	res, err := m.git(ctx, "checkout", "-b", branch)
	if err != nil || res.ExitCode != 0 {
		return "", fmt.Errorf("git checkout -b %s failed: %s %v", branch, strings.TrimSpace(res.Stderr), err)
	}
	return branch, nil
}

func (m *Manager) HasChanges(ctx context.Context) (bool, error) {
	res, err := m.git(ctx, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if res.ExitCode != 0 {
		return false, fmt.Errorf("git status failed: %s", strings.TrimSpace(res.Stderr))
	}
	return strings.TrimSpace(res.Stdout) != "", nil
}

func (m *Manager) ReviewDiff(ctx context.Context, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 32 * 1024
	}
	var b strings.Builder

	statusRes, err := m.git(ctx, "status", "--short")
	if err != nil {
		return "", err
	}
	b.WriteString("=== git status ===\n")
	b.WriteString(strings.TrimSpace(statusRes.Stdout))
	b.WriteString("\n\n=== git diff HEAD ===\n")

	diffRes, err := m.git(ctx, "diff", "HEAD")
	if err == nil && diffRes.ExitCode == 0 {
		b.WriteString(diffRes.Stdout)
	} else {
		fallbackRes, _ := m.git(ctx, "diff")
		b.WriteString(fallbackRes.Stdout)
	}

	untrackedRes, err := m.git(ctx, "ls-files", "--others", "--exclude-standard")
	if err == nil && untrackedRes.ExitCode == 0 {
		files := strings.Split(strings.TrimSpace(untrackedRes.Stdout), "\n")
		for _, rel := range files {
			rel = strings.TrimSpace(rel)
			if rel == "" || strings.HasPrefix(rel, ".agentrt/") {
				continue
			}
			safePath, pathErr := sandbox.ResolveSafePath(m.runner.WorkspaceRoot, rel)
			if pathErr != nil {
				continue
			}
			raw, readErr := os.ReadFile(safePath)
			if readErr != nil {
				continue
			}
			fmt.Fprintf(&b, "\n=== new file: %s ===\n%s\n", rel, string(raw))
			if b.Len() >= maxBytes {
				break
			}
		}
	}

	out := b.String()
	if len(out) > maxBytes {
		out = out[:maxBytes] + "\n... [diff truncated]"
	}
	return out, nil
}

func (m *Manager) AtomicCommit(ctx context.Context, message string) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", fmt.Errorf("commit message must not be empty")
	}

	addRes, err := m.git(ctx, "add", "-A")
	if err != nil || addRes.ExitCode != 0 {
		return "", fmt.Errorf("git add failed: %s %v", strings.TrimSpace(addRes.Stderr), err)
	}

	_, _ = m.git(ctx, "reset", "--", ".agentrt")

	cachedRes, err := m.git(ctx, "diff", "--cached", "--quiet")
	if err != nil {
		return "", err
	}
	if cachedRes.ExitCode == 0 {
		shaRes, shaErr := m.git(ctx, "rev-parse", "--short", "HEAD")
		if shaErr != nil || shaRes.ExitCode != 0 {
			return "", nil
		}
		return strings.TrimSpace(shaRes.Stdout), nil
	}

	commitRes, err := m.git(ctx, "commit", "-m", message)
	if err != nil || commitRes.ExitCode != 0 {
		return "", fmt.Errorf("git commit failed: %s %s %v", strings.TrimSpace(commitRes.Stdout), strings.TrimSpace(commitRes.Stderr), err)
	}

	shaRes, err := m.git(ctx, "rev-parse", "--short", "HEAD")
	if err != nil || shaRes.ExitCode != 0 {
		return "", fmt.Errorf("git rev-parse failed: %s %v", strings.TrimSpace(shaRes.Stderr), err)
	}
	return strings.TrimSpace(shaRes.Stdout), nil
}

func (m *Manager) CreateWorktree(ctx context.Context, branchName string, relPath string) (string, error) {
	branch := sanitizeBranchName(branchName)
	target, err := sandbox.ResolveSafePath(m.runner.WorkspaceRoot, relPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	res, err := m.git(ctx, "worktree", "add", "-b", branch, target)
	if err != nil || res.ExitCode != 0 {
		return "", fmt.Errorf("git worktree add failed: %s %v", strings.TrimSpace(res.Stderr), err)
	}
	return target, nil
}

func (m *Manager) RemoveWorktree(ctx context.Context, relPath string) error {
	target, err := sandbox.ResolveSafePath(m.runner.WorkspaceRoot, relPath)
	if err != nil {
		return err
	}
	res, err := m.git(ctx, "worktree", "remove", "--force", target)
	if err != nil || res.ExitCode != 0 {
		return fmt.Errorf("git worktree remove failed: %s %v", strings.TrimSpace(res.Stderr), err)
	}
	return nil
}

func (m *Manager) git(ctx context.Context, args ...string) (sandbox.ExecResult, error) {
	return m.runner.RunCommand(ctx, sandbox.ExecRequest{
		Command: "git",
		Args:    args,
		WorkDir: m.runner.WorkspaceRoot,
		Timeout: 30 * time.Second,
	})
}

func sanitizeBranchName(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '/' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-/")
	if out == "" {
		return "feat/agent-run"
	}
	return out
}
