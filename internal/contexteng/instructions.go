package contexteng

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxBriefingBytes = 32 * 1024
	MaxMemoryLines   = 200
	MaxMemoryBytes   = 25 * 1024
)

func ReadRootBriefing(workspaceRoot string) (string, string) {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		full := filepath.Join(workspaceRoot, name)
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			continue
		}
		if len(text) > MaxBriefingBytes {
			text = text[:MaxBriefingBytes] + "\n... [briefing truncated at 32KB]"
		}
		return name, text
	}
	return "", ""
}

func ReadBoundedMemory(workspaceRoot string) string {
	candidates := []string{
		filepath.Join(workspaceRoot, ".agentrt", "MEMORY.md"),
		filepath.Join(workspaceRoot, "MEMORY.md"),
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			continue
		}
		return boundMemoryText(text)
	}
	return ""
}

func boundMemoryText(text string) string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	truncated := false

	if len(lines) > MaxMemoryLines {
		lines = lines[:MaxMemoryLines]
		truncated = true
	}
	joined := strings.Join(lines, "\n")
	if len(joined) > MaxMemoryBytes {
		joined = joined[:MaxMemoryBytes]
		truncated = true
	}
	if truncated {
		joined += fmt.Sprintf("\n... [memory truncated at %d lines / %dKB limit]", MaxMemoryLines, MaxMemoryBytes/1024)
	}
	return joined
}
