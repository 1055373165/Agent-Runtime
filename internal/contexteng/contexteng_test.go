package contexteng

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"anvil.dev/anvil/internal/domain"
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

func TestProgressiveSkillsAndRootBriefingAndBoundedMemory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("Run `make check` before completing tasks.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".anvil", "skills", "release-check"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillDoc := "---\nname: release-check\ndescription: Verify release artifacts and canary probes\n---\n\nHEAVY_PLAYBOOK_BODY_MUST_NOT_BE_IN_L0\n"
	if err := os.WriteFile(filepath.Join(dir, ".anvil", "skills", "release-check", "SKILL.md"), []byte(skillDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	var manyLines strings.Builder
	for i := 1; i <= 250; i++ {
		manyLines.WriteString("memory-entry\n")
	}
	if err := os.WriteFile(filepath.Join(dir, ".anvil", "MEMORY.md"), []byte(manyLines.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	loader := NewLoader(dir)
	prefix, err := loader.BuildSystemPrefix()
	if err != nil {
		t.Fatalf("BuildSystemPrefix: %v", err)
	}
	if !strings.Contains(prefix, "Run `make check`") {
		t.Fatalf("expected root AGENTS.md briefing in L0 prefix")
	}
	if !strings.Contains(prefix, "memory truncated at 200 lines") {
		t.Fatalf("expected MEMORY.md to be bounded at 200 lines")
	}
	if !strings.Contains(prefix, "- release-check: Verify release artifacts") {
		t.Fatalf("expected skill frontmatter in L0 index")
	}
	if strings.Contains(prefix, "HEAVY_PLAYBOOK_BODY_MUST_NOT_BE_IN_L0") {
		t.Fatalf("skill body must NOT be eagerly injected into L0 prefix")
	}

	meta, body, err := LoadSkillBody(dir, "release-check")
	if err != nil || meta.Name != "release-check" || !strings.Contains(body, "HEAVY_PLAYBOOK_BODY_MUST_NOT_BE_IN_L0") {
		t.Fatalf("LoadSkillBody failed: meta=%+v err=%v", meta, err)
	}
}

func TestUTF8BoundarySafeOffloadAndSummary(t *testing.T) {
	payload := strings.Repeat("中文日志🚀测试内容", 400)
	res := OffloadToolResult(domain.ToolResult{
		ToolCallID: "utf8_1",
		ToolName:   "run_shell",
		Content:    payload,
	}, 1025, func(name string, content string) (string, error) {
		return "/tmp/" + name, nil
	})
	if !utf8.ValidString(res.Content) {
		t.Fatalf("offloaded content contains invalid UTF-8 bytes")
	}

	msgs := []domain.Message{
		{Role: domain.RoleAssistant, Text: strings.Repeat("架构分析🔥", 60)},
		{Role: domain.RoleUser, Text: "next"},
		{Role: domain.RoleAssistant, Text: "done"},
	}
	summary := BuildFallbackSummary(msgs, 2)
	if !utf8.ValidString(summary) {
		t.Fatalf("fallback summary contains invalid UTF-8 bytes: %q", summary)
	}
}

func BenchmarkMicroCompactAndOffload(b *testing.B) {
	big := strings.Repeat("log-line-payload\n", 1024)
	msgs := make([]domain.Message, 0, 80)
	for i := 0; i < 40; i++ {
		msgs = append(msgs,
			domain.Message{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c", Name: "read_file"}}},
			domain.Message{Role: domain.RoleTool, ToolResults: []domain.ToolResult{{ToolCallID: "c", ToolName: "read_file", Content: big}}},
		)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = MicroCompact(msgs, 8)
		_ = OffloadToolResult(domain.ToolResult{ToolCallID: "c", ToolName: "read_file", Content: big}, 8192, func(name, _ string) (string, error) {
			return name, nil
		})
	}
}
