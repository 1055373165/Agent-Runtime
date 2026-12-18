package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

type GuardrailsConfig struct {
	MaxSteps          int
	MaxTotalTokens    int
	DoomLoopWindow    int
	DoomLoopThreshold int
}

func DefaultGuardrailsConfig() GuardrailsConfig {
	return GuardrailsConfig{
		MaxSteps:          40,
		MaxTotalTokens:    400000,
		DoomLoopWindow:    8,
		DoomLoopThreshold: 3,
	}
}

type Guardrails struct {
	cfg           GuardrailsConfig
	recentHashes  []string
	recentSummary []string
}

func NewGuardrails(cfg GuardrailsConfig) *Guardrails {
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 40
	}
	if cfg.MaxTotalTokens <= 0 {
		cfg.MaxTotalTokens = 400000
	}
	if cfg.DoomLoopWindow <= 0 {
		cfg.DoomLoopWindow = 8
	}
	if cfg.DoomLoopThreshold <= 1 {
		cfg.DoomLoopThreshold = 3
	}
	return &Guardrails{cfg: cfg}
}

func (g *Guardrails) CheckBudget(step int, usage domain.TokenUsage) error {
	if step >= g.cfg.MaxSteps {
		return fmt.Errorf("guardrail exceeded: reached max steps (%d)", g.cfg.MaxSteps)
	}
	if usage.Total() >= g.cfg.MaxTotalTokens {
		return fmt.Errorf("guardrail exceeded: reached max token budget (%d >= %d)", usage.Total(), g.cfg.MaxTotalTokens)
	}
	return nil
}

func (g *Guardrails) RecordToolCalls(calls []domain.ToolCall) (bool, string) {
	for _, call := range calls {
		sig := hashToolCall(call)
		g.recentHashes = append(g.recentHashes, sig)
		g.recentSummary = append(g.recentSummary, call.Name)
		if len(g.recentHashes) > g.cfg.DoomLoopWindow {
			g.recentHashes = g.recentHashes[len(g.recentHashes)-g.cfg.DoomLoopWindow:]
			g.recentSummary = g.recentSummary[len(g.recentSummary)-g.cfg.DoomLoopWindow:]
		}
	}

	counts := make(map[string]int, len(g.recentHashes))
	for i, h := range g.recentHashes {
		counts[h]++
		if counts[h] >= g.cfg.DoomLoopThreshold {
			toolName := g.recentSummary[i]
			g.recentHashes = nil
			g.recentSummary = nil
			return true, fmt.Sprintf(
				"DOOM LOOP DETECTED: You invoked %q with identical arguments %d times recently. Stop repeating the same call, re-read the exact error/file state, and choose a fundamentally different approach.",
				toolName,
				g.cfg.DoomLoopThreshold,
			)
		}
	}
	return false, ""
}

func hashToolCall(call domain.ToolCall) string {
	normalized := strings.TrimSpace(string(call.Arguments))
	var parsed any
	if err := json.Unmarshal(call.Arguments, &parsed); err == nil {
		if canonical, err := json.Marshal(parsed); err == nil {
			normalized = string(canonical)
		}
	}
	sum := sha256.Sum256([]byte(call.Name + "\x00" + normalized))
	return hex.EncodeToString(sum[:])
}
