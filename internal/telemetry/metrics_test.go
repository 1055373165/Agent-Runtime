package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRegistryPrometheusOutputAndEndpoints(t *testing.T) {
	reg := NewRegistry()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				reg.RecordLLMRequest("anthropic", "ok", 120*time.Millisecond)
				reg.RecordTokens(100, 20, 80, 10)
				reg.RecordToolCall("read_file", false)
				reg.RecordPolicyCheck(true)
			}
		}()
	}
	wg.Wait()
	reg.RecordRun("completed")

	handler := reg.Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /metrics, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`anvil_runs_total{status="completed"} 1`,
		`anvil_llm_requests_total{provider="anthropic",status="ok"} 200`,
		`anvil_llm_tokens_total{kind="input"} 20000`,
		`anvil_llm_tokens_total{kind="cache_read"} 16000`,
		`anvil_tool_calls_total{tool="read_file",status="ok"} 200`,
		`anvil_policy_checks_total{status="pass"} 200`,
		`anvil_llm_latency_seconds_count 200`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing metric line %q in:\n%s", want, body)
		}
	}

	hRec := httptest.NewRecorder()
	handler.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", hRec.Code)
	}

	rRec := httptest.NewRecorder()
	handler.ServeHTTP(rRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /readyz, got %d", rRec.Code)
	}

	reg.SetReady(false)
	nrRec := httptest.NewRecorder()
	handler.ServeHTTP(nrRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if nrRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on /readyz when not ready, got %d", nrRec.Code)
	}
}
