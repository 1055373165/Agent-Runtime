package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"anvil.dev/anvil/internal/contexteng"
	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/harness"
	"anvil.dev/anvil/internal/memory"
	"anvil.dev/anvil/internal/orchestrator"
	"anvil.dev/anvil/internal/policy"
	"anvil.dev/anvil/internal/provider"
	"anvil.dev/anvil/internal/sandbox"
	"anvil.dev/anvil/internal/store"
	"anvil.dev/anvil/internal/telemetry"
)

func main() {
	certify := flag.Bool("certify", false, "run all 5 production certification suites")
	root := flag.String("root", ".", "repository root path for AST policy benchmarking")
	flag.Parse()

	if !*certify {
		fmt.Println("Usage: anvil-bench -certify [-root .]")
		os.Exit(2)
	}

	absRoot, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "CERTIFICATION FAILED: %v\n", err)
		os.Exit(1)
	}

	if err := runCertify(absRoot); err != nil {
		fmt.Fprintf(os.Stderr, "\nCERTIFICATION FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("\nALL CERTIFICATION GATES PASSED")
}

func runCertify(repoRoot string) error {
	fmt.Println("=== Anvil Production Benchmark Certification ===")
	fmt.Printf("Host: %s/%s (%d CPUs), Go %s\n\n",
		runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())

	if err := runSuite1Policy(repoRoot); err != nil {
		return fmt.Errorf("suite 1: %w", err)
	}
	if err := runSuite2Providers(); err != nil {
		return fmt.Errorf("suite 2: %w", err)
	}
	if err := runSuite3ContextAndMemory(); err != nil {
		return fmt.Errorf("suite 3: %w", err)
	}
	if err := runSuite4DurableStore(); err != nil {
		return fmt.Errorf("suite 4: %w", err)
	}
	if err := runSuite5EndToEndOrchestration(); err != nil {
		return fmt.Errorf("suite 5: %w", err)
	}
	return nil
}

func runSuite1Policy(repoRoot string) error {
	fmt.Println("## Suite 1: AST Policy-as-Code Gate (200 full scans over repository)")
	const iterations = 200
	engine := policy.DefaultEngine()

	lats := make([]time.Duration, iterations)
	totalFiles := 0
	tStart := time.Now()
	for i := range iterations {
		t0 := time.Now()
		report, err := engine.Check(repoRoot)
		lats[i] = time.Since(t0)
		if err != nil {
			return err
		}
		if !report.Passed {
			return fmt.Errorf("policy check reported %d violation(s)", len(report.Violations))
		}
		totalFiles += report.FilesCount
	}
	elapsed := time.Since(tStart)
	slices.Sort(lats)

	filesPerSec := float64(totalFiles) / elapsed.Seconds()
	fmt.Printf("- Total Files Checked: `%d` (%d files/scan)\n", totalFiles, totalFiles/iterations)
	fmt.Printf("- Throughput: `%.0f files/s` (`%.1f scans/s`)\n", filesPerSec, float64(iterations)/elapsed.Seconds())
	fmt.Printf("- Latency (p50 / p99): `%s` / `%s`\n", percentile(lats, 0.50).Round(time.Microsecond), percentile(lats, 0.99).Round(time.Microsecond))
	fmt.Printf("- Violations: `0`\n")
	if filesPerSec < 2000 {
		return fmt.Errorf("policy throughput %.0f files/s below gate 2000 files/s", filesPerSec)
	}
	return nil
}

func runSuite2Providers() error {
	fmt.Println("\n## Suite 2: Dual SSE Streaming Providers (Loopback TCP, 32 Concurrency, 1,000 Requests)")
	anthStream := strings.Join([]string{
		`data: {"type":"message_start","message":{"usage":{"input_tokens":1200,"cache_read_input_tokens":900,"cache_creation_input_tokens":300}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Inspecting."}}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c1","name":"read_file"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"go.mod\"}"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":32}}`,
		`data: {"type":"message_stop"}`,
	}, "\n") + "\n"

	oaiStream := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Inspecting."}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t1","function":{"name":"read_file","arguments":"{\"path\":\"go.mod\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":32,"prompt_tokens_details":{"cached_tokens":900}}}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	var retryProbe atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/retry/v1/messages" && retryProbe.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limit"}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			_, _ = w.Write([]byte(oaiStream))
			return
		}
		_, _ = w.Write([]byte(anthStream))
	}))
	defer srv.Close()

	retryClient := provider.NewAnthropicClient(provider.AnthropicConfig{
		APIKey:  "bench",
		BaseURL: srv.URL + "/retry",
		Retry:   provider.RetryPolicy{MaxAttempts: 2, BaseDelay: 5 * time.Millisecond, MaxDelay: 20 * time.Millisecond},
	})
	if _, err := retryClient.Stream(context.Background(), provider.Request{
		Model:    "claude-bench",
		Messages: []domain.Message{{Role: domain.RoleUser, Text: "probe"}},
	}, nil); err != nil {
		return fmt.Errorf("retry-after recovery failed: %w", err)
	}

	httpClient := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 64,
		},
	}
	anthClient := provider.NewAnthropicClient(provider.AnthropicConfig{APIKey: "bench", BaseURL: srv.URL, HTTPClient: httpClient})
	oaiClient := provider.NewOpenAIClient(provider.OpenAIConfig{APIKey: "bench", BaseURL: srv.URL, HTTPClient: httpClient})

	const (
		totalReqs   = 1000
		concurrency = 32
	)
	var idx atomic.Int64
	var errs atomic.Int64
	latBuckets := make([][]time.Duration, concurrency)

	tStart := time.Now()
	var wg sync.WaitGroup
	for w := range concurrency {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			local := make([]time.Duration, 0, totalReqs/concurrency+1)
			req := provider.Request{
				Model:        "bench-model",
				SystemPrompt: "stable-prefix",
				Messages:     []domain.Message{{Role: domain.RoleUser, Text: "hi"}},
			}
			for {
				i := idx.Add(1) - 1
				if i >= totalReqs {
					latBuckets[workerID] = local
					return
				}
				t0 := time.Now()
				var err error
				if i%2 == 0 {
					_, err = anthClient.Stream(context.Background(), req, nil)
				} else {
					_, err = oaiClient.Stream(context.Background(), req, nil)
				}
				local = append(local, time.Since(t0))
				if err != nil {
					errs.Add(1)
				}
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(tStart)

	if errs.Load() > 0 {
		return fmt.Errorf("provider stream benchmark had %d errors", errs.Load())
	}
	var allLats []time.Duration
	for _, b := range latBuckets {
		allLats = append(allLats, b...)
	}
	slices.Sort(allLats)

	rps := float64(totalReqs) / elapsed.Seconds()
	fmt.Printf("- Throughput: `%.0f req/s` (%d reqs in `%s`)\n", rps, totalReqs, elapsed.Round(time.Millisecond))
	fmt.Printf("- Latency (p50 / p99): `%s` / `%s`\n", percentile(allLats, 0.50).Round(time.Microsecond), percentile(allLats, 0.99).Round(time.Microsecond))
	fmt.Printf("- Retry-After 429 Recovery: `Verified`\n")
	fmt.Printf("- Errors: `0`\n")
	if rps < 1000 {
		return fmt.Errorf("provider throughput %.0f req/s below gate 1000 req/s", rps)
	}
	return nil
}

func runSuite3ContextAndMemory() error {
	fmt.Println("\n## Suite 3: Context Engineering & Cognitive Memory RRF Recall (1,000 entries, 1,000 queries)")
	bigUTF8 := strings.Repeat("中文日志🚀输出内容", 350)
	msgs := make([]domain.Message, 0, 200)
	for i := range 100 {
		callID := fmt.Sprintf("call_%d", i)
		msgs = append(msgs,
			domain.Message{Role: domain.RoleAssistant, Text: strings.Repeat("分析阶段✨", 40), ToolCalls: []domain.ToolCall{{ID: callID, Name: "read_file"}}},
			domain.Message{Role: domain.RoleTool, ToolResults: []domain.ToolResult{{ToolCallID: callID, ToolName: "read_file", Content: bigUTF8}}},
		)
	}

	offloaded := contexteng.OffloadToolResult(msgs[1].ToolResults[0], 1025, func(name, _ string) (string, error) {
		return "/tmp/offload/" + name, nil
	})
	if !utf8.ValidString(offloaded.Content) {
		return errors.New("offloaded UTF-8 payload became invalid")
	}
	compacted, compactedCount := contexteng.MicroCompact(msgs, 8)
	summary := contexteng.BuildFallbackSummary(compacted, 8)
	trimmed, _ := contexteng.CompactWithSummary(compacted, 8, "", summary)
	if !utf8.ValidString(summary) {
		return errors.New("fallback summary produced invalid UTF-8")
	}
	if len(trimmed) == 0 || trimmed[0].Role == domain.RoleTool {
		return errors.New("context compaction broke ToolCallID pairing")
	}

	tmpDir, err := os.MkdirTemp("", "anvil-bench-mem-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	backend := memory.NewLocalBackend(tmpDir, nil, "")
	memDir := filepath.Join(tmpDir, ".anvil", "memory", "bench")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		return err
	}
	var seed strings.Builder
	now := time.Now().UTC().Format(time.RFC3339)
	for i := range 1000 {
		entry := fmt.Sprintf(`{"id":"mem-%04d","bank_id":"bench","network":"world","content":"service module-%d enforces deterministic retry policy and integer cents","scope_paths":["internal/mod%d"],"entities":["retry","policy"],"confidence":0.85,"hit_count":1,"created_at":"%s","updated_at":"%s"}`, i+1, i, i%25, now, now)
		seed.WriteString(entry)
		seed.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(memDir, "entries.jsonl"), []byte(seed.String()), 0o644); err != nil {
		return err
	}

	const queries = 1000
	lats := make([]time.Duration, queries)
	tStart := time.Now()
	for i := range queries {
		t0 := time.Now()
		res, err := backend.Recall(context.Background(), "bench", domain.MemoryQuery{
			Text:       "deterministic retry cents",
			ScopePaths: []string{fmt.Sprintf("internal/mod%d", i%25)},
			TopK:       8,
		})
		lats[i] = time.Since(t0)
		if err != nil || len(res) == 0 {
			return fmt.Errorf("recall query %d failed: len=%d err=%v", i, len(res), err)
		}
	}
	elapsed := time.Since(tStart)
	slices.Sort(lats)

	qps := float64(queries) / elapsed.Seconds()
	fmt.Printf("- Micro-Compacted Results: `%d` (UTF-8 Valid: `true`, Pairing Preserved: `true`)\n", compactedCount)
	fmt.Printf("- RRF Recall Throughput (1,000 entries): `%.0f queries/s` (`%s` total)\n", qps, elapsed.Round(time.Millisecond))
	fmt.Printf("- RRF Recall Latency (p50 / p99): `%s` / `%s`\n", percentile(lats, 0.50).Round(time.Microsecond), percentile(lats, 0.99).Round(time.Microsecond))
	if qps < 500 {
		return fmt.Errorf("memory recall throughput %.0f queries/s below gate 500 queries/s", qps)
	}
	return nil
}

func runSuite4DurableStore() error {
	fmt.Println("\n## Suite 4: Crash-Safe Durable Store & Monotonic Ledger")
	tmpDir, err := os.MkdirTemp("", "anvil-bench-store-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if _, err := store.Open(tmpDir, "../escape"); err == nil {
		return errors.New("expected path-traversal runID to be rejected")
	}

	rs, err := store.Open(tmpDir, "cert-run")
	if err != nil {
		return err
	}

	const checkpoints = 20
	tStart := time.Now()
	for i := 1; i <= checkpoints; i++ {
		if err := rs.SaveCheckpoint(domain.Checkpoint{
			RunID: "cert-run",
			Phase: domain.PhaseDeveloping,
			Step:  i,
		}); err != nil {
			return err
		}
	}
	cpElapsed := time.Since(tStart)

	if err := rs.AppendEvent("large_artifact", 1, map[string]string{"payload": strings.Repeat("a", 160*1024)}); err != nil {
		return err
	}
	reopened, err := store.Open(tmpDir, "cert-run")
	if err != nil {
		return fmt.Errorf("reopen after >128KB transcript event failed: %w", err)
	}
	if _, err := reopened.RewindToStep(5); err != nil {
		return err
	}
	loaded, err := reopened.LoadCheckpoint()
	if err != nil || loaded.Step != 5 {
		return fmt.Errorf("rewind verification failed: %+v err=%v", loaded, err)
	}

	ledger := domain.FeatureLedger{
		Goal: "cert",
		Features: []domain.FeatureItem{
			{ID: "F1", Title: "Core", Passes: false},
		},
	}
	if err := reopened.SaveLedger(ledger); err != nil {
		return err
	}
	if err := ledger.MarkPassed("F1", "abc123"); err != nil {
		return err
	}
	if err := reopened.SaveLedger(ledger); err != nil {
		return err
	}
	ledger.Features[0].Passes = false
	if err := reopened.SaveLedger(ledger); err == nil {
		return errors.New("monotonic ledger allowed feature regression")
	}

	fmt.Printf("- Atomic fsync Checkpoints: `%d` saved in `%s` (`%.1f ops/s`)\n", checkpoints, cpElapsed.Round(time.Millisecond), float64(checkpoints)/cpElapsed.Seconds())
	fmt.Printf("- Path Traversal Guard: `Verified`\n")
	fmt.Printf("- Large (>128KB) Transcript Reopen: `Verified`\n")
	fmt.Printf("- Step Rewind (step=5) & Regression Block: `Verified`\n")
	return nil
}

type benchOrchestratorMock struct {
	mu    sync.Mutex
	steps map[string]int
}

func (m *benchOrchestratorMock) Name() string { return "bench-mock" }

func (m *benchOrchestratorMock) Stream(_ context.Context, req provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	if strings.Contains(req.SystemPrompt, "Zero-Bias Code Reviewer") {
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: `{"approved":true,"summary":"Clean.","issues":[]}`},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 60, OutputTokens: 15},
		}, nil
	}
	firstUser := req.Messages[0].Text
	if strings.Contains(firstUser, "BOUNDED-CONTEXT PLANNER") {
		plan := `{"architecture_spec":"# Bench","slices":[{"id":"S1","title":"Alpha","owned_paths":["internal/domain/alpha"],"depends_on":[],"acceptance_criteria":["ok"]},{"id":"S2","title":"Beta","owned_paths":["internal/domain/beta"],"depends_on":[],"acceptance_criteria":["ok"]}]}`
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: plan},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 80, OutputTokens: 40},
		}, nil
	}

	sliceID := "single"
	if strings.Contains(firstUser, "Slice S1:") {
		sliceID = "S1"
	} else if strings.Contains(firstUser, "Slice S2:") {
		sliceID = "S2"
	}

	if strings.Contains(firstUser, "INITIALIZER stage") {
		initJSON := `{"architecture_spec":"# Spec","features":[{"id":"F1","title":"Implement ` + sliceID + `","acceptance_criteria":["Passes"]}]}`
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: initJSON},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 60, OutputTokens: 30},
		}, nil
	}

	m.mu.Lock()
	m.steps[sliceID]++
	step := m.steps[sliceID]
	m.mu.Unlock()

	if step == 1 {
		var calls []domain.ToolCall
		switch sliceID {
		case "single":
			calls = []domain.ToolCall{
				{ID: "c1", Name: "write_file", Arguments: json.RawMessage(`{"path":"internal/domain/calc.go","content":"package domain\n\nfunc Add(a, b int) int { return a + b }\n"}`)},
				{ID: "c2", Name: "write_file", Arguments: json.RawMessage(`{"path":"internal/domain/calc_test.go","content":"package domain\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fatal(\"bad\") } }\n"}`)},
			}
		case "S1":
			calls = []domain.ToolCall{
				{ID: "s1c1", Name: "write_file", Arguments: json.RawMessage(`{"path":"internal/domain/alpha/alpha.go","content":"package alpha\n\nfunc Val() int { return 10 }\n"}`)},
			}
		case "S2":
			calls = []domain.ToolCall{
				{ID: "s2c1", Name: "write_file", Arguments: json.RawMessage(`{"path":"internal/domain/beta/beta.go","content":"package beta\n\nfunc Val() int { return 32 }\n"}`)},
			}
		}
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, ToolCalls: calls},
			StopReason: domain.StopReasonToolUse,
			Usage:      domain.TokenUsage{InputTokens: 100, OutputTokens: 50, CacheReadTokens: 80},
		}, nil
	}

	return provider.Response{
		Message:    domain.Message{Role: domain.RoleAssistant, Text: "Implementation complete."},
		StopReason: domain.StopReasonEndTurn,
		Usage:      domain.TokenUsage{InputTokens: 100, OutputTokens: 20, CacheReadTokens: 80},
	}, nil
}

func runSuite5EndToEndOrchestration() error {
	fmt.Println("\n## Suite 5: End-to-End Harness & Parallel Multi-Agent Worktree Orchestration")
	singleRepo, err := createBenchGitRepo()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(singleRepo) }()

	tel := telemetry.NewRegistry()
	mock := &benchOrchestratorMock{steps: make(map[string]int)}
	eng, err := harness.NewEngine(harness.Config{
		WorkspaceRoot: singleRepo,
		Model:         "bench-model",
		Provider:      mock,
		ScrubSecrets:  true,
		Telemetry:     tel,
		AutoReflect:   false,
	})
	if err != nil {
		return err
	}

	t0 := time.Now()
	cp, err := eng.Run(context.Background(), "bench-single", domain.GoalInput{Goal: "add calc"})
	singleElapsed := time.Since(t0)
	if err != nil || cp.Phase != domain.PhaseCompleted {
		return fmt.Errorf("single-agent harness failed: phase=%s err=%v", cp.Phase, err)
	}
	resumed, err := eng.Resume(context.Background(), "bench-single")
	if err != nil || resumed.Phase != domain.PhaseCompleted {
		return fmt.Errorf("resume failed: phase=%s err=%v", resumed.Phase, err)
	}

	orchRepo, err := createBenchGitRepo()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(orchRepo) }()

	orch, err := orchestrator.New(orchestrator.Config{
		WorkspaceRoot:  orchRepo,
		Model:          "bench-model",
		Provider:       mock,
		MaxConcurrency: 2,
		EnableExplorer: false,
		ScrubSecrets:   true,
		Telemetry:      tel,
		AutoReflect:    false,
	})
	if err != nil {
		return err
	}
	t1 := time.Now()
	state, err := orch.Run(context.Background(), "bench-orch", domain.GoalInput{Goal: "add alpha and beta slices"})
	orchElapsed := time.Since(t1)
	if err != nil || state.Phase != domain.PhaseCompleted {
		return fmt.Errorf("multi-agent orchestrator failed: phase=%s err=%v", state.Phase, err)
	}

	var metricsBuf strings.Builder
	tel.WritePrometheus(&metricsBuf)
	if !strings.Contains(metricsBuf.String(), `anvil_runs_total{status="completed"}`) {
		return errors.New("telemetry failed to record completed runs")
	}

	fmt.Printf("- Single-Agent Harness (Init→Tool→Policy→Verify→Review→Commit→Resume): `%s` (`%s`)\n", singleElapsed.Round(time.Millisecond), cp.Phase)
	fmt.Printf("- Multi-Agent 2-Slice Worktree Orchestration (`ScopedGate` + Merge): `%s` (`%s`)\n", orchElapsed.Round(time.Millisecond), state.Phase)
	fmt.Printf("- Zero-Dep Prometheus Telemetry Export: `Verified`\n")
	return nil
}

func createBenchGitRepo() (string, error) {
	root, err := os.MkdirTemp("", "anvil-bench-repo-*")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module anvil.dev/anvil\n\ngo 1.23.3\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".anvil/\n"), 0o644); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(root, "internal", "domain"), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "domain", "base.go"), []byte("package domain\n"), 0o644); err != nil {
		return "", err
	}
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		return "", err
	}
	for _, cmd := range []string{
		"git init -b main",
		"git config user.email bench@anvil.local",
		"git config user.name AnvilBench",
		"git add -A && git commit -m 'init'",
	} {
		res, runErr := runner.RunShell(context.Background(), cmd, 10*time.Second, false)
		if runErr != nil || res.ExitCode != 0 {
			return "", fmt.Errorf("git init %q failed: %s %v", cmd, res.Stderr, runErr)
		}
	}
	return root, nil
}

func percentile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(float64(len(sorted)-1)*q)]
}
