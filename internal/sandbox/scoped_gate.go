package sandbox

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"anvil.dev/anvil/internal/domain"
)

type ScopedGate struct {
	Base          PermissionGate
	WorkspaceRoot string
	OwnedPaths    []string
}

func NewScopedGate(base PermissionGate, workspaceRoot string, ownedPaths []string) *ScopedGate {
	return &ScopedGate{
		Base:          base,
		WorkspaceRoot: workspaceRoot,
		OwnedPaths:    ownedPaths,
	}
}

func (g *ScopedGate) Authorize(ctx context.Context, req ApprovalRequest) error {
	if req.Risk == domain.RiskWriteWorkspace && req.ToolName != "retain_memory" && len(g.OwnedPaths) > 0 {
		if err := g.checkWriteOwnership(req.Target); err != nil {
			return err
		}
	}
	if g.Base != nil {
		return g.Base.Authorize(ctx, req)
	}
	return nil
}

func (g *ScopedGate) checkWriteOwnership(target string) error {
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("permission denied: write target path is empty")
	}
	resolvedTarget, err := ResolveSafePath(g.WorkspaceRoot, target)
	if err != nil {
		return err
	}

	for _, owned := range g.OwnedPaths {
		trimmed := strings.TrimSpace(owned)
		if trimmed == "" {
			continue
		}
		resolvedOwned, err := ResolveSafePath(g.WorkspaceRoot, trimmed)
		if err != nil {
			continue
		}
		if isPathWithin(resolvedOwned, resolvedTarget) {
			return nil
		}
	}

	return fmt.Errorf(
		"bounded-context ownership violation: write target %q is outside owned_paths %v; only modify files owned by your context slice",
		target,
		g.OwnedPaths,
	)
}

func isPathWithin(base string, target string) bool {
	if base == target {
		return true
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
