package domain

import "strings"

type ModelProfile struct {
	Primary  string `json:"primary"`
	Fast     string `json:"fast,omitempty"`
	Reviewer string `json:"reviewer,omitempty"`
}

func (p ModelProfile) FastModel() string {
	if strings.TrimSpace(p.Fast) != "" {
		return strings.TrimSpace(p.Fast)
	}
	return strings.TrimSpace(p.Primary)
}

func (p ModelProfile) ReviewerModel() string {
	if strings.TrimSpace(p.Reviewer) != "" {
		return strings.TrimSpace(p.Reviewer)
	}
	return strings.TrimSpace(p.Primary)
}

type HookEvent string

const (
	HookPreToolUse  HookEvent = "pre_tool_use"
	HookPostToolUse HookEvent = "post_tool_use"
	HookStop        HookEvent = "stop"
)

type HookRule struct {
	Name           string    `json:"name"`
	Event          HookEvent `json:"event"`
	ToolMatcher    string    `json:"tool_matcher,omitempty"`
	Command        string    `json:"command"`
	TimeoutSeconds int       `json:"timeout_seconds,omitempty"`
}

type HookConfig struct {
	Hooks []HookRule `json:"hooks"`
}

type HookResult struct {
	RuleName string `json:"rule_name"`
	Blocked  bool   `json:"blocked"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

type SkillMeta struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}
