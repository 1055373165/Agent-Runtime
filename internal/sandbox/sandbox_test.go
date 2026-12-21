package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"anvil.dev/anvil/internal/domain"
)

func TestResolveSafePathBlocksTraversalAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	validNew, err := ResolveSafePath(root, "sub/newfile.go")
	if err != nil {
		t.Fatalf("expected nested new file to be allowed: %v", err)
	}
	if !strings.HasSuffix(validNew, filepath.Join("sub", "newfile.go")) {
		t.Fatalf("unexpected resolved path: %s", validNew)
	}

	if _, err := ResolveSafePath(root, "../../etc/passwd"); err == nil {
		t.Fatalf("expected relative path traversal to be rejected")
	}

	linkPath := filepath.Join(root, "escape_link")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if _, err := ResolveSafePath(root, "escape_link/secret.txt"); err == nil {
		t.Fatalf("expected symlink escape outside workspace to be rejected")
	}
}

func TestRunnerTimeoutAndOutputTruncation(t *testing.T) {
	root := t.TempDir()
	runner, err := NewRunner(root)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	runner.MaxOutputBytes = 64

	res, err := runner.RunShell(context.Background(), "printf '01234567890123456789012345678901234567890123456789012345678901234567890123456789'", 5*time.Second, false)
	if err != nil {
		t.Fatalf("RunShell: %v", err)
	}
	if res.ExitCode != 0 || !res.Truncated || len(res.Stdout) != 64 {
		t.Fatalf("expected truncated 64-byte stdout, got exit=%d truncated=%v len=%d", res.ExitCode, res.Truncated, len(res.Stdout))
	}

	timeoutRes, err := runner.RunShell(context.Background(), "sleep 5", 150*time.Millisecond, false)
	if err != nil {
		t.Fatalf("RunShell timeout: %v", err)
	}
	if !timeoutRes.TimedOut {
		t.Fatalf("expected command to time out")
	}
}

func TestPolicyGateEnforcesRiskBoundaries(t *testing.T) {
	gate := DefaultPolicyGate(true)

	if err := gate.Authorize(context.Background(), ApprovalRequest{ToolName: "read_file", Risk: domain.RiskReadOnly}); err != nil {
		t.Fatalf("expected read_only to pass: %v", err)
	}
	if err := gate.Authorize(context.Background(), ApprovalRequest{ToolName: "run_shell", Risk: domain.RiskExecuteShell, Target: "go test ./..."}); err != nil {
		t.Fatalf("expected safe shell command to pass: %v", err)
	}
	if err := gate.Authorize(context.Background(), ApprovalRequest{ToolName: "run_shell", Risk: domain.RiskExecuteShell, Target: "rm -rf /"}); err == nil {
		t.Fatalf("expected destructive command to be denied")
	}
	if err := gate.Authorize(context.Background(), ApprovalRequest{ToolName: "fetch", Risk: domain.RiskExternalNet}); err == nil {
		t.Fatalf("expected external network to be denied without approver")
	}

	gate.Approver = func(ctx context.Context, req ApprovalRequest) (bool, error) {
		return true, nil
	}
	if err := gate.Authorize(context.Background(), ApprovalRequest{ToolName: "fetch", Risk: domain.RiskExternalNet}); err != nil {
		t.Fatalf("expected approver to allow external network: %v", err)
	}
}

func TestScopedGateEnforcesOwnedPathsBoundaries(t *testing.T) {
	root := t.TempDir()
	scoped := NewScopedGate(DefaultPolicyGate(true), root, []string{"pkg/alpha", "docs/spec.md"})

	if err := scoped.Authorize(context.Background(), ApprovalRequest{
		ToolName: "write_file",
		Risk:     domain.RiskWriteWorkspace,
		Target:   "pkg/alpha/service.go",
	}); err != nil {
		t.Fatalf("expected write inside owned directory to succeed: %v", err)
	}

	if err := scoped.Authorize(context.Background(), ApprovalRequest{
		ToolName: "edit_file",
		Risk:     domain.RiskWriteWorkspace,
		Target:   "docs/spec.md",
	}); err != nil {
		t.Fatalf("expected write to exact owned file to succeed: %v", err)
	}

	if err := scoped.Authorize(context.Background(), ApprovalRequest{
		ToolName: "write_file",
		Risk:     domain.RiskWriteWorkspace,
		Target:   "pkg/beta/service.go",
	}); err == nil {
		t.Fatalf("expected write outside owned_paths to be rejected")
	}

	if err := scoped.Authorize(context.Background(), ApprovalRequest{
		ToolName: "read_file",
		Risk:     domain.RiskReadOnly,
		Target:   "pkg/beta/service.go",
	}); err != nil {
		t.Fatalf("expected read outside owned_paths to remain allowed: %v", err)
	}
}

func TestLifecycleHookRunnerBlocksOnExitCode2AndFiresPostHook(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".anvil"), 0o755); err != nil {
		t.Fatal(err)
	}
	hooksJSON := `{
		"hooks": [
			{
				"name": "block-dotenv",
				"event": "pre_tool_use",
				"tool_matcher": "read_file,edit_file",
				"command": "case \"$ANVIL_TOOL_TARGET\" in *.env*) echo 'secrets file access forbidden' >&2; exit 2;; esac"
			},
			{
				"name": "post-write-marker",
				"event": "post_tool_use",
				"tool_matcher": "write_file",
				"command": "printf '%s' \"$ANVIL_TOOL_TARGET\" > hook_touched.txt"
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(root, ".anvil", "hooks.json"), []byte(hooksJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	runner, err := NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	hooks, err := LoadHookRunner(runner, root)
	if err != nil {
		t.Fatalf("LoadHookRunner: %v", err)
	}

	_, err = hooks.Fire(context.Background(), HookInput{
		Event:    domain.HookPreToolUse,
		ToolName: "read_file",
		Target:   "config/.env.prod",
	})
	if err == nil || !strings.Contains(err.Error(), "secrets file access forbidden") {
		t.Fatalf("expected exit-2 hard block with stderr feedback, got: %v", err)
	}

	if _, err := hooks.Fire(context.Background(), HookInput{
		Event:    domain.HookPreToolUse,
		ToolName: "read_file",
		Target:   "README.md",
	}); err != nil {
		t.Fatalf("expected normal file read to pass hook: %v", err)
	}

	if _, err := hooks.Fire(context.Background(), HookInput{
		Event:    domain.HookPostToolUse,
		ToolName: "write_file",
		Target:   "pkg/a.go",
	}); err != nil {
		t.Fatalf("expected post_tool_use hook to succeed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(root, "hook_touched.txt"))
	if err != nil || string(raw) != "pkg/a.go" {
		t.Fatalf("expected post hook side effect 'pkg/a.go', got %q err=%v", string(raw), err)
	}
}

func TestPolicyGateNormalizedWhitespaceAndSecretScrubbing(t *testing.T) {
	gate := DefaultPolicyGate(true)
	if err := gate.Authorize(context.Background(), ApprovalRequest{
		ToolName: "run_shell",
		Risk:     domain.RiskExecuteShell,
		Target:   "rm   -fr   /",
	}); err == nil {
		t.Fatalf("expected normalized whitespace destructive command to be blocked")
	}

	t.Setenv("ANTHROPIC_API_KEY", "super-secret-value")
	t.Setenv("PUBLIC_SETTING", "visible-value")
	root := t.TempDir()
	runner, err := NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	runner.ScrubSecrets = true

	res, err := runner.RunShell(context.Background(), "printf '%s|%s' \"$ANTHROPIC_API_KEY\" \"$PUBLIC_SETTING\"", 5*time.Second, false)
	if err != nil {
		t.Fatalf("RunShell: %v", err)
	}
	if strings.Contains(res.Stdout, "super-secret-value") || !strings.Contains(res.Stdout, "visible-value") {
		t.Fatalf("expected secret env var to be scrubbed, got stdout=%q", res.Stdout)
	}
}
