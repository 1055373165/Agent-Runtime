package contexteng

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"anvil.dev/anvil/internal/domain"
)

type Budget struct {
	MaxContextTokens        int
	SummarizeThresholdRatio float64
	OffloadBytesThreshold   int
	KeepRecentMessages      int
}

func DefaultBudget() Budget {
	return Budget{
		MaxContextTokens:        128000,
		SummarizeThresholdRatio: 0.75,
		OffloadBytesThreshold:   8192,
		KeepRecentMessages:      8,
	}
}

type OffloadFunc func(name string, content string) (string, error)

func EstimateTokens(text string) int {
	if len(text) == 0 {
		return 0
	}
	return (len(text) + 3) / 4
}

func EstimateMessagesTokens(systemPrompt string, msgs []domain.Message) int {
	total := EstimateTokens(systemPrompt)
	for _, msg := range msgs {
		total += 8
		total += EstimateTokens(msg.Text)
		for _, tc := range msg.ToolCalls {
			total += EstimateTokens(tc.Name) + EstimateTokens(string(tc.Arguments)) + 8
		}
		for _, tr := range msg.ToolResults {
			total += EstimateTokens(tr.ToolName) + EstimateTokens(tr.Content) + 8
		}
	}
	return total
}

func OffloadToolResult(res domain.ToolResult, thresholdBytes int, offload OffloadFunc) domain.ToolResult {
	if thresholdBytes <= 0 || len(res.Content) <= thresholdBytes || offload == nil {
		return res
	}

	name := fmt.Sprintf("%s-%s.txt", sanitizeName(res.ToolName), sanitizeName(res.ToolCallID))
	path, err := offload(name, res.Content)
	if err != nil {
		return res
	}

	headLen := thresholdBytes / 4
	tailLen := thresholdBytes / 4
	if headLen < 256 {
		headLen = 256
	}
	if tailLen < 256 {
		tailLen = 256
	}
	if headLen+tailLen >= len(res.Content) {
		headLen = len(res.Content) / 3
		tailLen = len(res.Content) / 3
	}

	head := slicePrefixUTF8(res.Content, headLen)
	tail := sliceSuffixUTF8(res.Content, tailLen)

	res.Offloaded = path
	res.Content = fmt.Sprintf(
		"%s\n\n... [offloaded %d bytes to %s; inspect slices with read_file if needed] ...\n\n%s",
		head,
		len(res.Content),
		path,
		tail,
	)
	return res
}

func MicroCompact(msgs []domain.Message, keepRecent int) ([]domain.Message, int) {
	if keepRecent < 0 {
		keepRecent = 0
	}
	cutoff := len(msgs) - keepRecent
	if cutoff <= 0 {
		copied := make([]domain.Message, len(msgs))
		copy(copied, msgs)
		return copied, 0
	}

	out := make([]domain.Message, len(msgs))
	compactedCount := 0
	for i, msg := range msgs {
		copied := msg
		if i < cutoff && msg.Role == domain.RoleTool && len(msg.ToolResults) > 0 {
			newResults := make([]domain.ToolResult, len(msg.ToolResults))
			changed := false
			for j, tr := range msg.ToolResults {
				if len(tr.Content) > 512 {
					status := "ok"
					if tr.IsError {
						status = "error"
					}
					placeholder := fmt.Sprintf(
						"[micro-compacted tool=%s status=%s bytes=%d]",
						tr.ToolName,
						status,
						len(tr.Content),
					)
					if tr.Offloaded != "" {
						placeholder = fmt.Sprintf(
							"[micro-compacted tool=%s status=%s bytes=%d offloaded=%s]",
							tr.ToolName,
							status,
							len(tr.Content),
							tr.Offloaded,
						)
					}
					tr.Content = placeholder
					changed = true
					compactedCount++
				}
				newResults[j] = tr
			}
			copied.ToolResults = newResults
			if changed {
				copied.Compacted = true
			}
		}
		out[i] = copied
	}
	return out, compactedCount
}

func NeedsSummarization(systemPrompt string, msgs []domain.Message, budget Budget) bool {
	if budget.MaxContextTokens <= 0 {
		return false
	}
	ratio := budget.SummarizeThresholdRatio
	if ratio <= 0 || ratio > 1 {
		ratio = 0.75
	}
	limit := int(float64(budget.MaxContextTokens) * ratio)
	return EstimateMessagesTokens(systemPrompt, msgs) >= limit
}

func CompactWithSummary(msgs []domain.Message, keepRecent int, existingSummary string, addition string) ([]domain.Message, string) {
	merged := strings.TrimSpace(existingSummary)
	addition = strings.TrimSpace(addition)
	if addition != "" {
		if merged == "" {
			merged = addition
		} else {
			merged = merged + "\n" + addition
		}
	}

	if keepRecent <= 0 || len(msgs) <= keepRecent {
		copied := make([]domain.Message, len(msgs))
		copy(copied, msgs)
		return copied, merged
	}

	start := len(msgs) - keepRecent
	for start > 0 && msgs[start].Role == domain.RoleTool {
		start--
	}

	trimmed := make([]domain.Message, len(msgs)-start)
	copy(trimmed, msgs[start:])
	return trimmed, merged
}

func BuildFallbackSummary(msgs []domain.Message, keepRecent int) string {
	if keepRecent <= 0 || len(msgs) <= keepRecent {
		return ""
	}
	cutoff := len(msgs) - keepRecent
	for cutoff > 0 && msgs[cutoff].Role == domain.RoleTool {
		cutoff--
	}
	if cutoff <= 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("Compacted history digest:\n")
	for i := 0; i < cutoff; i++ {
		msg := msgs[i]
		if msg.Role == domain.RoleAssistant && len(msg.ToolCalls) > 0 {
			var names []string
			for _, tc := range msg.ToolCalls {
				names = append(names, tc.Name)
			}
			fmt.Fprintf(&b, "- Assistant invoked tools: %s\n", strings.Join(names, ", "))
		} else if msg.Role == domain.RoleAssistant && strings.TrimSpace(msg.Text) != "" {
			snippet := strings.TrimSpace(msg.Text)
			if len(snippet) > 160 {
				snippet = slicePrefixUTF8(snippet, 160) + "..."
			}
			fmt.Fprintf(&b, "- Assistant noted: %s\n", snippet)
		} else if msg.Role == domain.RoleTool {
			for _, tr := range msg.ToolResults {
				status := "ok"
				if tr.IsError {
					status = "error"
				}
				fmt.Fprintf(&b, "- Tool %s -> %s (%d bytes)\n", tr.ToolName, status, len(tr.Content))
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func slicePrefixUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func sliceSuffixUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func sanitizeName(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "output"
	}
	return b.String()
}
