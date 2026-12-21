package telemetry

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var defaultLatencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0}

type latencyHistogram struct {
	buckets []float64
	counts  []atomic.Uint64
	sumBits atomic.Uint64
	count   atomic.Uint64
}

func newLatencyHistogram(buckets []float64) *latencyHistogram {
	cp := make([]float64, len(buckets))
	copy(cp, buckets)
	return &latencyHistogram{
		buckets: cp,
		counts:  make([]atomic.Uint64, len(cp)+1),
	}
}

func (h *latencyHistogram) observe(seconds float64) {
	if seconds < 0 {
		seconds = 0
	}
	placed := len(h.buckets)
	for i, bound := range h.buckets {
		if seconds <= bound {
			placed = i
			break
		}
	}
	h.counts[placed].Add(1)
	h.count.Add(1)
	for {
		old := h.sumBits.Load()
		next := math.Float64bits(math.Float64frombits(old) + seconds)
		if h.sumBits.CompareAndSwap(old, next) {
			break
		}
	}
}

type Registry struct {
	mu           sync.RWMutex
	runs         map[string]*atomic.Uint64
	llmRequests  map[string]*atomic.Uint64
	llmTokens    map[string]*atomic.Uint64
	toolCalls    map[string]*atomic.Uint64
	policyChecks map[string]*atomic.Uint64
	llmLatency   *latencyHistogram
	ready        atomic.Bool
}

func NewRegistry() *Registry {
	r := &Registry{
		runs:         make(map[string]*atomic.Uint64),
		llmRequests:  make(map[string]*atomic.Uint64),
		llmTokens:    make(map[string]*atomic.Uint64),
		toolCalls:    make(map[string]*atomic.Uint64),
		policyChecks: make(map[string]*atomic.Uint64),
		llmLatency:   newLatencyHistogram(defaultLatencyBuckets),
	}
	r.ready.Store(true)
	return r
}

func (r *Registry) SetReady(ready bool) {
	if r == nil {
		return
	}
	r.ready.Store(ready)
}

func (r *Registry) incCounter(m map[string]*atomic.Uint64, key string, delta uint64) {
	if delta == 0 {
		return
	}
	r.mu.RLock()
	c, ok := m[key]
	r.mu.RUnlock()
	if ok {
		c.Add(delta)
		return
	}
	r.mu.Lock()
	c, ok = m[key]
	if !ok {
		c = &atomic.Uint64{}
		m[key] = c
	}
	r.mu.Unlock()
	c.Add(delta)
}

func (r *Registry) RecordRun(status string) {
	if r == nil {
		return
	}
	r.incCounter(r.runs, status, 1)
}

func (r *Registry) RecordLLMRequest(provider string, status string, duration time.Duration) {
	if r == nil {
		return
	}
	key := provider + "\x00" + status
	r.incCounter(r.llmRequests, key, 1)
	r.llmLatency.observe(duration.Seconds())
}

func (r *Registry) RecordTokens(input, output, cacheRead, cacheWrite int) {
	if r == nil {
		return
	}
	if input > 0 {
		r.incCounter(r.llmTokens, "input", uint64(input))
	}
	if output > 0 {
		r.incCounter(r.llmTokens, "output", uint64(output))
	}
	if cacheRead > 0 {
		r.incCounter(r.llmTokens, "cache_read", uint64(cacheRead))
	}
	if cacheWrite > 0 {
		r.incCounter(r.llmTokens, "cache_write", uint64(cacheWrite))
	}
}

func (r *Registry) RecordToolCall(tool string, isError bool) {
	if r == nil {
		return
	}
	status := "ok"
	if isError {
		status = "error"
	}
	r.incCounter(r.toolCalls, tool+"\x00"+status, 1)
}

func (r *Registry) RecordPolicyCheck(passed bool) {
	if r == nil {
		return
	}
	status := "pass"
	if !passed {
		status = "fail"
	}
	r.incCounter(r.policyChecks, status, 1)
}

func (r *Registry) WritePrometheus(w io.Writer) {
	if r == nil {
		return
	}
	r.mu.RLock()
	runs := snapshotCounters(r.runs)
	llmReqs := snapshotCounters(r.llmRequests)
	tokens := snapshotCounters(r.llmTokens)
	tools := snapshotCounters(r.toolCalls)
	policies := snapshotCounters(r.policyChecks)
	r.mu.RUnlock()

	writeCounterBlock(w, "anvil_runs_total", "Total autonomous runs by terminal status.", runs, func(k string) string {
		return fmt.Sprintf(`status=%q`, k)
	})
	writeCounterBlock(w, "anvil_llm_requests_total", "Total streaming LLM requests by provider and outcome.", llmReqs, func(k string) string {
		p, s, _ := strings.Cut(k, "\x00")
		return fmt.Sprintf(`provider=%q,status=%q`, p, s)
	})
	writeCounterBlock(w, "anvil_llm_tokens_total", "Cumulative LLM token usage by kind.", tokens, func(k string) string {
		return fmt.Sprintf(`kind=%q`, k)
	})
	writeCounterBlock(w, "anvil_tool_calls_total", "Total ACI tool executions by tool name and outcome.", tools, func(k string) string {
		t, s, _ := strings.Cut(k, "\x00")
		return fmt.Sprintf(`tool=%q,status=%q`, t, s)
	})
	writeCounterBlock(w, "anvil_policy_checks_total", "Total Policy-as-Code evaluations by result.", policies, func(k string) string {
		return fmt.Sprintf(`status=%q`, k)
	})

	fmt.Fprintln(w, "# HELP anvil_llm_latency_seconds Streaming LLM call latency distribution in seconds.")
	fmt.Fprintln(w, "# TYPE anvil_llm_latency_seconds histogram")
	var cumulative uint64
	for i, bound := range r.llmLatency.buckets {
		cumulative += r.llmLatency.counts[i].Load()
		fmt.Fprintf(w, "anvil_llm_latency_seconds_bucket{le=\"%g\"} %d\n", bound, cumulative)
	}
	cumulative += r.llmLatency.counts[len(r.llmLatency.buckets)].Load()
	fmt.Fprintf(w, "anvil_llm_latency_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	fmt.Fprintf(w, "anvil_llm_latency_seconds_sum %g\n", math.Float64frombits(r.llmLatency.sumBits.Load()))
	fmt.Fprintf(w, "anvil_llm_latency_seconds_count %d\n", r.llmLatency.count.Load())
}

func (r *Registry) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		r.WritePrometheus(w)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r == nil || !r.ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "not_ready"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	})
	return mux
}

func snapshotCounters(m map[string]*atomic.Uint64) map[string]uint64 {
	out := make(map[string]uint64, len(m))
	for k, v := range m {
		out[k] = v.Load()
	}
	return out
}

func writeCounterBlock(w io.Writer, name string, help string, vals map[string]uint64, formatLabels func(string) string) {
	fmt.Fprintf(w, "# HELP %s %s\n", name, help)
	fmt.Fprintf(w, "# TYPE %s counter\n", name)
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "%s{%s} %d\n", name, formatLabels(k), vals[k])
	}
}
