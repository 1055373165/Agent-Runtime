package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

type ExecRequest struct {
	Command        string
	Args           []string
	WorkDir        string
	Timeout        time.Duration
	MaxOutputBytes int
	AllowNetwork   bool
	Env            []string
}

type ExecResult struct {
	Stdout     string
	Stderr     string
	ExitCode   int
	DurationMS int64
	TimedOut   bool
	Truncated  bool
}

type Runner struct {
	WorkspaceRoot  string
	DefaultTimeout time.Duration
	MaxOutputBytes int
	UseSeatbelt    bool
	ScrubSecrets   bool
}

func NewRunner(workspaceRoot string) (*Runner, error) {
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("eval symlinks for workspace root: %w", err)
	}
	return &Runner{
		WorkspaceRoot:  resolvedRoot,
		DefaultTimeout: 60 * time.Second,
		MaxOutputBytes: 256 * 1024,
		UseSeatbelt:    false,
	}, nil
}

func ResolveSafePath(workspaceRoot string, target string) (string, error) {
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("eval workspace root: %w", err)
	}

	var candidate string
	if target == "" || target == "." {
		candidate = resolvedRoot
	} else if filepath.IsAbs(target) {
		candidate = filepath.Clean(target)
	} else {
		candidate = filepath.Clean(filepath.Join(resolvedRoot, target))
	}

	resolvedCandidate, err := evalPathWithMissingTail(candidate)
	if err != nil {
		return "", err
	}

	rel, err := filepath.Rel(resolvedRoot, resolvedCandidate)
	if err != nil {
		return "", fmt.Errorf("compute relative path: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escape denied: %q resolves outside workspace", target)
	}
	return resolvedCandidate, nil
}

func evalPathWithMissingTail(candidate string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		return resolved, nil
	}

	var tail []string
	cur := candidate
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return candidate, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...), nil
		}
	}
}

func (r *Runner) RunShell(ctx context.Context, script string, timeout time.Duration, allowNetwork bool) (ExecResult, error) {
	return r.RunCommand(ctx, ExecRequest{
		Command:      "/bin/sh",
		Args:         []string{"-c", script},
		WorkDir:      r.WorkspaceRoot,
		Timeout:      timeout,
		AllowNetwork: allowNetwork,
	})
}

func (r *Runner) RunCommand(ctx context.Context, req ExecRequest) (ExecResult, error) {
	if strings.TrimSpace(req.Command) == "" {
		return ExecResult{}, errors.New("command must not be empty")
	}

	workDir := req.WorkDir
	if workDir == "" {
		workDir = r.WorkspaceRoot
	}
	safeDir, err := ResolveSafePath(r.WorkspaceRoot, workDir)
	if err != nil {
		return ExecResult{}, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = r.DefaultTimeout
	}
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = r.MaxOutputBytes
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmdName := req.Command
	cmdArgs := req.Args
	if r.UseSeatbelt && runtime.GOOS == "darwin" {
		if sbPath, lookErr := exec.LookPath("sandbox-exec"); lookErr == nil {
			profile := buildSeatbeltProfile(r.WorkspaceRoot, req.AllowNetwork)
			wrapped := make([]string, 0, len(req.Args)+3)
			wrapped = append(wrapped, "-p", profile, req.Command)
			wrapped = append(wrapped, req.Args...)
			cmdName = sbPath
			cmdArgs = wrapped
		}
	}

	cmd := exec.Command(cmdName, cmdArgs...)
	cmd.Dir = safeDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if r.ScrubSecrets || len(req.Env) > 0 {
		baseEnv := os.Environ()
		if r.ScrubSecrets {
			baseEnv = scrubSecretEnv(baseEnv)
		}
		cmd.Env = append(baseEnv, req.Env...)
	}

	stdoutBuf := newLimitedBuffer(maxBytes)
	stderrBuf := newLimitedBuffer(maxBytes)
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return ExecResult{}, fmt.Errorf("start command: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-done:
	case <-runCtx.Done():
		timedOut = errors.Is(runCtx.Err(), context.DeadlineExceeded)
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		waitErr = <-done
	}

	duration := time.Since(start).Milliseconds()
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if timedOut {
			exitCode = 124
		} else {
			exitCode = 1
		}
	}

	return ExecResult{
		Stdout:     stdoutBuf.String(),
		Stderr:     stderrBuf.String(),
		ExitCode:   exitCode,
		DurationMS: duration,
		TimedOut:   timedOut,
		Truncated:  stdoutBuf.Truncated() || stderrBuf.Truncated(),
	}, nil
}

func scrubSecretEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasSuffix(upper, "_API_KEY") ||
			strings.HasSuffix(upper, "_TOKEN") ||
			strings.HasSuffix(upper, "_SECRET") ||
			strings.HasPrefix(upper, "AWS_SECRET_") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func buildSeatbeltProfile(workspaceRoot string, allowNetwork bool) string {
	escaped := strings.ReplaceAll(workspaceRoot, `"`, `\"`)
	netRule := "(deny network*)"
	if allowNetwork {
		netRule = "(allow network*)"
	}
	return fmt.Sprintf(
		`(version 1) (allow default) %s (deny file-write*) (allow file-write* (subpath "%s") (subpath "/tmp") (subpath "/private/tmp") (subpath "/var/folders") (subpath "/private/var/folders"))`,
		netRule,
		escaped,
	)
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.limit <= 0 {
		return b.buf.Write(p)
	}
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *limitedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
