package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

const HookHardBlockExitCode = 2

type HookInput struct {
	Event    domain.HookEvent
	ToolName string
	Target   string
	ArgsJSON string
	IsError  bool
}

type HookRunner struct {
	runner *Runner
	rules  []domain.HookRule
}

func NewHookRunner(runner *Runner, rules []domain.HookRule) *HookRunner {
	copied := make([]domain.HookRule, len(rules))
	copy(copied, rules)
	return &HookRunner{
		runner: runner,
		rules:  copied,
	}
}

func LoadHookRunner(runner *Runner, workspaceRoot string) (*HookRunner, error) {
	path := filepath.Join(workspaceRoot, ".agentrt", "hooks.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return NewHookRunner(runner, nil), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read hooks config %s: %w", path, err)
	}
	var cfg domain.HookConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse hooks config %s: %w", path, err)
	}
	return NewHookRunner(runner, cfg.Hooks), nil
}

func (h *HookRunner) HasRules() bool {
	return h != nil && len(h.rules) > 0
}

func (h *HookRunner) Fire(ctx context.Context, in HookInput) ([]domain.HookResult, error) {
	if h == nil || len(h.rules) == 0 || h.runner == nil {
		return nil, nil
	}

	var results []domain.HookResult
	for _, rule := range h.rules {
		if rule.Event != in.Event {
			continue
		}
		if !matchesToolMatcher(rule.ToolMatcher, in.ToolName) {
			continue
		}

		timeout := time.Duration(rule.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		if timeout > 60*time.Second {
			timeout = 60 * time.Second
		}

		env := []string{
			"AGENTRT_HOOK_EVENT=" + string(in.Event),
			"AGENTRT_TOOL_NAME=" + in.ToolName,
			"AGENTRT_TOOL_TARGET=" + in.Target,
			"AGENTRT_TOOL_ARGS=" + in.ArgsJSON,
			"AGENTRT_TOOL_IS_ERROR=" + strconv.FormatBool(in.IsError),
		}

		execRes, err := h.runner.RunCommand(ctx, ExecRequest{
			Command: "/bin/sh",
			Args:    []string{"-c", rule.Command},
			WorkDir: h.runner.WorkspaceRoot,
			Timeout: timeout,
			Env:     env,
		})
		if err != nil {
			return results, fmt.Errorf("hook %q execution error: %w", rule.Name, err)
		}

		hr := domain.HookResult{
			RuleName: rule.Name,
			Blocked:  execRes.ExitCode == HookHardBlockExitCode,
			ExitCode: execRes.ExitCode,
			Stdout:   strings.TrimSpace(execRes.Stdout),
			Stderr:   strings.TrimSpace(execRes.Stderr),
		}
		results = append(results, hr)

		if hr.Blocked {
			reason := hr.Stderr
			if reason == "" {
				reason = hr.Stdout
			}
			if reason == "" {
				reason = "blocked by deterministic lifecycle hook (exit code 2)"
			}
			return results, fmt.Errorf("hook %q blocked %s: %s", rule.Name, in.Event, reason)
		}
	}
	return results, nil
}

func matchesToolMatcher(matcher string, toolName string) bool {
	m := strings.TrimSpace(matcher)
	if m == "" || m == "*" {
		return true
	}
	for _, part := range strings.Split(m, ",") {
		if strings.TrimSpace(part) == toolName {
			return true
		}
	}
	return false
}
