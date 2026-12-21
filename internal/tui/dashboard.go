package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/orchestrator"
	"github.com/1055373165/Agent-Runtime/internal/store"
)

type RenderOptions struct {
	Color          bool
	MaxEvents      int
	StopOnTerminal bool
}

func RenderSnapshot(workspaceRoot string, runID string, opts RenderOptions) (string, error) {
	if opts.MaxEvents <= 0 {
		opts.MaxEvents = 8
	}

	if orchState, err := orchestrator.LoadOrchestratorState(workspaceRoot, runID); err == nil {
		return renderOrchestratorDashboard(workspaceRoot, orchState, opts), nil
	}

	rs, err := store.Open(workspaceRoot, runID)
	if err != nil {
		return "", err
	}
	cp, err := rs.LoadCheckpoint()
	if err != nil {
		return "", fmt.Errorf("load run %q state: %w", runID, err)
	}
	ledger, ledgerErr := rs.LoadLedger()
	var ledgerPtr *domain.FeatureLedger
	if ledgerErr == nil {
		ledgerPtr = &ledger
	}
	return renderSingleRunDashboard(workspaceRoot, cp, ledgerPtr, opts), nil
}

func Watch(
	ctx context.Context,
	workspaceRoot string,
	runID string,
	interval time.Duration,
	out io.Writer,
	opts RenderOptions,
) error {
	if interval <= 0 {
		interval = 1 * time.Second
	}

	renderOnce := func() (bool, error) {
		frame, err := RenderSnapshot(workspaceRoot, runID, opts)
		if err != nil {
			return false, err
		}
		if opts.Color {
			_, _ = io.WriteString(out, "\x1b[H\x1b[2J")
		}
		_, _ = io.WriteString(out, frame)
		if opts.StopOnTerminal {
			if strings.Contains(frame, "PHASE: completed") || strings.Contains(frame, "PHASE: failed") {
				return true, nil
			}
		}
		return false, nil
	}

	if done, err := renderOnce(); err != nil || done {
		return err
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			done, err := renderOnce()
			if err != nil || done {
				return err
			}
		}
	}
}

func renderOrchestratorDashboard(workspaceRoot string, st domain.OrchestratorState, opts RenderOptions) string {
	var b strings.Builder
	writeHeader(&b, st.RunID, "BOUNDED-CONTEXT MULTI-AGENT", st.Phase, st.IntegrationBranch, st.UpdatedAt, opts.Color)
	writeTelemetry(&b, st.CumulativeUsage, opts.Color)

	completed := 0
	for _, s := range st.Plan.Slices {
		if s.Status == domain.SliceCompleted {
			completed++
		}
	}
	fmt.Fprintf(&b, "\n%s (%d/%d integrated) %s\n",
		style("CONTEXT SLICE MATRIX", "1;36", opts.Color),
		completed,
		len(st.Plan.Slices),
		renderProgressBar(completed, len(st.Plan.Slices), 24),
	)
	for _, s := range st.Plan.Slices {
		badge := sliceBadge(s.Status, opts.Color)
		fmt.Fprintf(&b, "  %s %-4s %-24s owned=%v", badge, s.ID, truncateText(s.Title, 24), s.OwnedPaths)
		if len(s.DependsOn) > 0 {
			fmt.Fprintf(&b, " deps=%v", s.DependsOn)
		}
		if s.MergeCommitSHA != "" {
			fmt.Fprintf(&b, " merged=%s", s.MergeCommitSHA)
		}
		b.WriteString("\n")
	}

	runDir := filepath.Join(workspaceRoot, ".agentrt", "runs", st.RunID)
	if bus, err := orchestrator.OpenArtifactBus(runDir, st.RunID); err == nil {
		envs := bus.All()
		if len(envs) > 0 {
			fmt.Fprintf(&b, "\n%s (%d total)\n", style("TYPED ARTIFACT BUS", "1;35", opts.Color), len(envs))
			start := 0
			if len(envs) > 6 {
				start = len(envs) - 6
			}
			for _, env := range envs[start:] {
				fmt.Fprintf(&b, "  - [%s] slice=%-8s kind=%-19s %s\n", env.ID, env.SliceID, env.Kind, truncateText(env.Summary, 64))
			}
		}
	}

	writeTranscriptTail(&b, filepath.Join(runDir, "transcript.jsonl"), opts.MaxEvents, opts.Color)
	if st.LastError != "" {
		fmt.Fprintf(&b, "\n%s %s\n", style("LAST ERROR:", "1;31", opts.Color), st.LastError)
	}
	return b.String()
}

func renderSingleRunDashboard(workspaceRoot string, cp domain.Checkpoint, ledger *domain.FeatureLedger, opts RenderOptions) string {
	var b strings.Builder
	writeHeader(&b, cp.RunID, "SINGLE-CONTEXT INNER LOOP", cp.Phase, cp.Branch, cp.UpdatedAt, opts.Color)
	writeTelemetry(&b, cp.CumulativeUsage, opts.Color)
	fmt.Fprintf(&b, "Steps: %d | Active Feature: %s\n", cp.Step, emptyFallback(cp.ActiveFeatureID, "-"))

	if ledger != nil {
		passed := 0
		for _, f := range ledger.Features {
			if f.Passes {
				passed++
			}
		}
		fmt.Fprintf(&b, "\n%s (%d/%d passed) %s\n",
			style("IMMUTABLE FEATURE LEDGER", "1;36", opts.Color),
			passed,
			len(ledger.Features),
			renderProgressBar(passed, len(ledger.Features), 24),
		)
		for _, f := range ledger.Features {
			mark := style("[PEND]", "33", opts.Color)
			if f.Passes {
				mark = style("[PASS]", "32", opts.Color)
			}
			fmt.Fprintf(&b, "  %s %-4s %s", mark, f.ID, f.Title)
			if f.CommitSHA != "" {
				fmt.Fprintf(&b, " (%s)", f.CommitSHA)
			}
			b.WriteString("\n")
		}
	}

	transcriptPath := filepath.Join(workspaceRoot, ".agentrt", "runs", cp.RunID, "transcript.jsonl")
	writeTranscriptTail(&b, transcriptPath, opts.MaxEvents, opts.Color)
	if cp.LastError != "" {
		fmt.Fprintf(&b, "\n%s %s\n", style("LAST ERROR:", "1;31", opts.Color), cp.LastError)
	}
	return b.String()
}

func writeHeader(b *strings.Builder, runID string, mode string, phase domain.RunPhase, branch string, updated time.Time, color bool) {
	line := strings.Repeat("=", 76)
	fmt.Fprintf(b, "%s\n", style(line, "36", color))
	fmt.Fprintf(b, "  AGENT-RUNTIME OBSERVABILITY TUI  |  %s\n", style(mode, "1;37", color))
	fmt.Fprintf(b, "%s\n", style(line, "36", color))
	fmt.Fprintf(b, "RUN: %-22s  PHASE: %-12s  BRANCH: %s\n", runID, string(phase), emptyFallback(branch, "-"))
	if !updated.IsZero() {
		fmt.Fprintf(b, "UPDATED: %s\n", updated.UTC().Format(time.RFC3339))
	}
}

func writeTelemetry(b *strings.Builder, usage domain.TokenUsage, color bool) {
	hitRate := CacheHitRatePercent(usage)
	fmt.Fprintf(b, "%s in=%d out=%d cache_read=%d cache_write=%d | %s %.1f%%\n",
		style("TOKENS:", "1;34", color),
		usage.InputTokens,
		usage.OutputTokens,
		usage.CacheReadTokens,
		usage.CacheWriteTokens,
		style("PREFIX CACHE HIT:", "1;32", color),
		hitRate,
	)
}

func CacheHitRatePercent(usage domain.TokenUsage) float64 {
	denom := usage.InputTokens + usage.CacheReadTokens
	if denom <= 0 {
		return 0
	}
	return (float64(usage.CacheReadTokens) / float64(denom)) * 100.0
}

func writeTranscriptTail(b *strings.Builder, path string, maxEvents int, color bool) {
	events := readRecentTranscriptEvents(path, maxEvents)
	if len(events) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (latest %d)\n", style("TRANSCRIPT STREAM", "1;33", color), len(events))
	for _, ev := range events {
		fmt.Fprintf(b, "  #%03d [%s] step=%-2d %s\n",
			ev.Sequence,
			ev.Timestamp.UTC().Format("15:04:05"),
			ev.Step,
			ev.Kind,
		)
	}
}

func readRecentTranscriptEvents(path string, maxEvents int) []domain.TranscriptEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var all []domain.TranscriptEvent
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var ev domain.TranscriptEvent
		if json.Unmarshal(scanner.Bytes(), &ev) == nil {
			all = append(all, ev)
		}
	}
	if len(all) > maxEvents {
		return all[len(all)-maxEvents:]
	}
	return all
}

func sliceBadge(status domain.SliceStatus, color bool) string {
	switch status {
	case domain.SliceCompleted:
		return style("[DONE]", "32", color)
	case domain.SliceRunning:
		return style("[RUN ]", "36", color)
	case domain.SliceFailed:
		return style("[FAIL]", "31", color)
	default:
		return style("[WAIT]", "33", color)
	}
}

func renderProgressBar(done int, total int, width int) string {
	if total <= 0 || width <= 0 {
		return "[]"
	}
	filled := (done * width) / total
	if filled > width {
		filled = width
	}
	return "[" + strings.Repeat("#", filled) + strings.Repeat("-", width-filled) + "]"
}

func style(text string, code string, enabled bool) string {
	if !enabled {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func truncateText(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

func emptyFallback(s string, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return s
}
