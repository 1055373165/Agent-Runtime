package contexteng

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

func TestSystemPrefixIsByteStableAndIncludesFeatureMap(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "internal", "domain"), 0o755); err != nil {
		t.Fatal(err)
	}
	featureMap := `{"project":"demo","features":[{"id":"F1"}]}`
	if err := os.WriteFile(filepath.Join(dir, "docs", "feature-map.json"), []byte(featureMap), 0o644); err != nil {
		t.Fatal(err)
	}

	loader := NewLoader(dir)
	first, err := loader.BuildSystemPrefix()
	if err != nil {
		t.Fatalf("first BuildSystemPrefix failed: %v", err)
	}
	second, err := loader.BuildSystemPrefix()
	if err != nil {
		t.Fatalf("second BuildSystemPrefix failed: %v", err)
	}
	if first != second {
		t.Fatalf("system prefix must be byte-stable across calls")
	}
	if !strings.Contains(first, `"project":"demo"`) {
		t.Fatalf("expected feature-map.json content in L0 prefix")
	}
	if !strings.Contains(first, "- internal/ [domain/]") {
		t.Fatalf("expected top-level topology in L0 prefix, got:\n%s", first)
	}
}

func TestOffloadAndMicroCompactAndSafeSummarySplit(t *testing.T) {
	large := strings.Repeat("line-of-log-output\n", 600)
	res := domain.ToolResult{
		ToolCallID: "call_1",
		ToolName:   "run_shell",
		Content:    large,
	}

	offloaded := OffloadToolResult(res, 1024, func(name string, content string) (string, error) {
		if len(content) != len(large) {
			t.Fatalf("expected full content offloaded")
		}
		return "/tmp/offload/" + name, nil
	})
	if offloaded.Offloaded == "" {
		t.Fatalf("expected Offloaded path to be set")
	}
	if len(offloaded.Content) >= len(large) {
		t.Fatalf("expected offloaded preview to be smaller than original")
	}

	msgs := []domain.Message{
		{Role: domain.RoleUser, Text: "start", Timestamp: time.Now()},
		{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "call_1", Name: "read_file"}}},
		{Role: domain.RoleTool, ToolResults: []domain.ToolResult{{ToolCallID: "call_1", ToolName: "read_file", Content: strings.Repeat("x", 900)}}},
		{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "call_2", Name: "run_shell"}}},
		{Role: domain.RoleTool, ToolResults: []domain.ToolResult{{ToolCallID: "call_2", ToolName: "run_shell", Content: "PASS"}}},
	}

	compacted, count := MicroCompact(msgs, 2)
	if count != 1 {
		t.Fatalf("expected 1 micro-compacted tool result, got %d", count)
	}
	if compacted[2].ToolResults[0].ToolCallID != "call_1" {
		t.Fatalf("expected ToolCallID pairing preserved")
	}
	if !strings.Contains(compacted[2].ToolResults[0].Content, "micro-compacted") {
		t.Fatalf("expected micro-compacted placeholder, got %q", compacted[2].ToolResults[0].Content)
	}

	trimmed, merged := CompactWithSummary(msgs, 1, "prior", BuildFallbackSummary(msgs, 1))
	if trimmed[0].Role == domain.RoleTool {
		t.Fatalf("CompactWithSummary must never start trimmed tail with an orphan RoleTool message")
	}
	if !strings.Contains(merged, "prior") || !strings.Contains(merged, "read_file") {
		t.Fatalf("unexpected merged summary: %q", merged)
	}

	tightBudget := Budget{MaxContextTokens: 50, SummarizeThresholdRatio: 0.5}
	if !NeedsSummarization("system", msgs, tightBudget) {
		t.Fatalf("expected NeedsSummarization to trigger on tight budget")
	}
}
