package sandbox

import (
	"context"
	"fmt"
	"strings"

	"anvil.dev/anvil/internal/domain"
)

type ApprovalRequest struct {
	ToolName string
	Risk     domain.RiskLevel
	Summary  string
	Target   string
}

type Approver func(ctx context.Context, req ApprovalRequest) (bool, error)

type PermissionGate interface {
	Authorize(ctx context.Context, req ApprovalRequest) error
}

type PolicyGate struct {
	AllowShell           bool
	AllowNetwork         bool
	BlockedShellPatterns []string
	Approver             Approver
}

func DefaultPolicyGate(allowShell bool) *PolicyGate {
	return &PolicyGate{
		AllowShell:   allowShell,
		AllowNetwork: false,
		BlockedShellPatterns: []string{
			"rm -rf /",
			"rm -fr /",
			"rm -rf ~",
			"rm -fr ~",
			"rm -rf /*",
			"chmod -r 777 /",
			"mkfs.",
			"dd if=",
			":(){",
			"shutdown",
			"reboot",
			"curl ",
			"wget ",
		},
	}
}

func (g *PolicyGate) Authorize(ctx context.Context, req ApprovalRequest) error {
	switch req.Risk {
	case domain.RiskReadOnly, domain.RiskWriteWorkspace:
		return nil
	case domain.RiskExecuteShell:
		normalized := normalizeShellSpaces(req.Target)
		for _, pattern := range g.BlockedShellPatterns {
			if strings.Contains(normalized, normalizeShellSpaces(pattern)) {
				return fmt.Errorf("permission denied: shell command matches blocked pattern %q", pattern)
			}
		}
		if g.AllowShell {
			return nil
		}
		return g.askApprover(ctx, req)
	case domain.RiskExternalNet:
		if g.AllowNetwork {
			return nil
		}
		return g.askApprover(ctx, req)
	default:
		return fmt.Errorf("permission denied: unknown risk level %q", req.Risk)
	}
}

func (g *PolicyGate) askApprover(ctx context.Context, req ApprovalRequest) error {
	if g.Approver == nil {
		return fmt.Errorf("permission denied: tool %q (%s) requires explicit approval", req.ToolName, req.Risk)
	}
	approved, err := g.Approver(ctx, req)
	if err != nil {
		return fmt.Errorf("approval error for %s: %w", req.ToolName, err)
	}
	if !approved {
		return fmt.Errorf("permission denied by approver for tool %q", req.ToolName)
	}
	return nil
}

func normalizeShellSpaces(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}
