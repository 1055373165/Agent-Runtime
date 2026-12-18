package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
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
