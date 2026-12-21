package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/aci"
	"github.com/1055373165/Agent-Runtime/internal/contexteng"
	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type ExplorerConfig struct {
	WorkspaceRoot string
	Model         string
	Provider      provider.Client
	MaxSteps      int
}

func RunExplorer(ctx context.Context, cfg ExplorerConfig, goal domain.GoalInput) (string, domain.TokenUsage, error) {
	if cfg.Provider == nil {
		return "", domain.TokenUsage{}, errors.New("explorer provider is required")
	}
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 8
	}

	runner, err := sandbox.NewRunner(cfg.WorkspaceRoot)
	if err != nil {
		return "", domain.TokenUsage{}, err
	}

	readOnlyGate := &readOnlyOnlyGate{}
	reg := aci.NewRegistry(aci.ToolContext{
		WorkspaceRoot: cfg.WorkspaceRoot,
		Runner:        runner,
		Gate:          readOnlyGate,
	}, nil)
	if err := aci.RegisterBuiltinTools(reg); err != nil {
		return "", domain.TokenUsage{}, err
	}

	readOnlySchemas := filterReadOnlySchemas(reg.Schemas())
	loader := contexteng.NewLoader(cfg.WorkspaceRoot)
	prefix, err := loader.BuildSystemPrefix()
	if err != nil {
		return "", domain.TokenUsage{}, err
	}

	explorerSystem := prefix + "\n## Ephemeral Read-Only Explorer Mode\n" +
		"You are a noise-isolating read-only codebase explorer. Inspect only the files needed to map package boundaries, key interfaces, and test setup for the goal.\n" +
		"When ready, return a concise, high-signal markdown CodebaseDigest (under 600 words) with NO tool calls."

	msgs := []domain.Message{
		{
			Role:      domain.RoleUser,
			Text:      fmt.Sprintf("Produce a concise CodebaseDigest for bounded-context planning of this goal:\n%s", goal.Goal),
			Timestamp: time.Now().UTC(),
		},
	}

	var totalUsage domain.TokenUsage
	for step := 0; step < maxSteps; step++ {
		resp, callErr := cfg.Provider.Stream(ctx, provider.Request{
			Model:         cfg.Model,
			SystemPrompt:  explorerSystem,
			Tools:         readOnlySchemas,
			Messages:      msgs,
			MaxTokens:     2048,
			EnableCaching: true,
		}, nil)
		if callErr != nil {
			return "", totalUsage, fmt.Errorf("explorer step %d: %w", step, callErr)
		}
		totalUsage.Add(resp.Usage)
		msgs = append(msgs, resp.Message)

		if len(resp.Message.ToolCalls) == 0 {
			return strings.TrimSpace(resp.Message.Text), totalUsage, nil
		}

		results := reg.ExecuteBatch(ctx, resp.Message.ToolCalls)
		msgs = append(msgs, domain.Message{
			Role:        domain.RoleTool,
			ToolResults: results,
			Timestamp:   time.Now().UTC(),
		})
	}

	lastText := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == domain.RoleAssistant && strings.TrimSpace(msgs[i].Text) != "" {
			lastText = strings.TrimSpace(msgs[i].Text)
			break
		}
	}
	if lastText == "" {
		return "Explorer reached max steps without a final digest.", totalUsage, nil
	}
	return lastText, totalUsage, nil
}

func filterReadOnlySchemas(all []domain.ToolSchema) []domain.ToolSchema {
	out := make([]domain.ToolSchema, 0, len(all))
	for _, s := range all {
		if s.Risk == domain.RiskReadOnly {
			out = append(out, s)
		}
	}
	return out
}

type readOnlyOnlyGate struct{}

func (*readOnlyOnlyGate) Authorize(_ context.Context, req sandbox.ApprovalRequest) error {
	if req.Risk != domain.RiskReadOnly {
		return fmt.Errorf("explorer sandbox denies non-read-only tool %q (%s)", req.ToolName, req.Risk)
	}
	return nil
}
