package memory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/provider"
)

type reflectMockProvider struct{}

func (*reflectMockProvider) Name() string { return "reflect-mock" }

func (*reflectMockProvider) Stream(_ context.Context, _ provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	return provider.Response{
		Message: domain.Message{
			Role: domain.RoleAssistant,
			Text: `{"lessons":[{"content":"Never write inline comments in internal/ Go files; rely on self-documenting names and tests.","scope_paths":["internal/"],"entities":["commentlint","policy"],"confidence":0.95}]}`,
		},
		StopReason: domain.StopReasonEndTurn,
		Usage:      domain.TokenUsage{InputTokens: 90, OutputTokens: 45},
	}, nil
}

func TestLocalMemoryFourNetworksRRFRecallReflectAndPrune(t *testing.T) {
	root := t.TempDir()
	backend := NewLocalBackend(root, &reflectMockProvider{}, "fast-model")

	e1, err := backend.Retain(context.Background(), "anvil", domain.MemoryEntry{
		Network:    domain.MemoryWorld,
		Content:    "Billing package stores all currency amounts in integer cents.",
		ScopePaths: []string{"internal/billing"},
		Entities:   []string{"billing", "currency"},
		Confidence: 0.9,
	})
	if err != nil || e1.ID == "" {
		t.Fatalf("Retain e1: %v", err)
	}

	e1Dup, err := backend.Retain(context.Background(), "anvil", domain.MemoryEntry{
		Network:    domain.MemoryWorld,
		Content:    "billing package stores all currency amounts in integer cents.",
		ScopePaths: []string{"internal/billing/ledger.go"},
		Confidence: 0.9,
	})
	if err != nil || e1Dup.ID != e1.ID || e1Dup.HitCount != 2 {
		t.Fatalf("expected deduplication reinforcement, got %+v err=%v", e1Dup, err)
	}

	_, err = backend.Retain(context.Background(), "anvil", domain.MemoryEntry{
		Network:    domain.MemoryExperience,
		Content:    "Policy check rejected slop comment in internal/domain/math.go during run-1.",
		ScopePaths: []string{"internal/domain"},
		Entities:   []string{"commentlint", "policy"},
		Confidence: 0.8,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = backend.Retain(context.Background(), "anvil", domain.MemoryEntry{
		Network:    domain.MemoryExperience,
		Content:    "Temporary flaky test note",
		Confidence: 0.25,
	})
	if err != nil {
		t.Fatal(err)
	}

	recalled, err := backend.Recall(context.Background(), "anvil", domain.MemoryQuery{
		Text:       "currency ledger",
		ScopePaths: []string{"internal/billing/service.go"},
		TopK:       3,
	})
	if err != nil || len(recalled) == 0 || !strings.Contains(recalled[0].Content, "integer cents") {
		t.Fatalf("expected RRF recall to rank billing memory first, got %+v err=%v", recalled, err)
	}

	refRes, err := backend.Reflect(context.Background(), "anvil", "policy pitfalls")
	if err != nil {
		t.Fatalf("Reflect: %v", err)
	}
	if len(refRes.Synthesized) != 1 || refRes.Synthesized[0].Network != domain.MemoryMentalModel {
		t.Fatalf("expected synthesized mental_model lesson, got %+v", refRes)
	}
	if refRes.CompiledPath == "" {
		t.Fatalf("expected compiled .anvil/MEMORY.md path")
	}

	compiledBytes, err := os.ReadFile(filepath.Join(root, ".anvil", "MEMORY.md"))
	if err != nil || !strings.Contains(string(compiledBytes), "Never write inline comments") {
		t.Fatalf("expected compiled MEMORY.md to contain mental_model lesson, got %q err=%v", string(compiledBytes), err)
	}

	pruned, err := backend.Prune(context.Background(), "anvil", 0.5, 0)
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 low-confidence entry pruned, got pruned=%d err=%v", pruned, err)
	}
}

func TestHindsightHTTPAdapterEndpointsAndAuth(t *testing.T) {
	var paths []string
	var authHeader string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		authHeader = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		switch {
		case strings.HasSuffix(r.URL.Path, "/memories/recall"):
			_, _ = w.Write([]byte(`{"results":[{"id":"h1","text":"Always run go test -race","type":"mental_model","confidence":0.92}]}`))
		case strings.HasSuffix(r.URL.Path, "/reflect"):
			_, _ = w.Write([]byte(`{"text":"Enforce race tests before every merge."}`))
		default:
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	}))
	defer srv.Close()

	adapter, err := NewBackend(Config{
		Kind:    "hindsight",
		BaseURL: srv.URL,
		Token:   "hs-secret",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := adapter.Retain(context.Background(), "team-core", domain.MemoryEntry{
		Network: domain.MemoryExperience,
		Content: "Race detector caught map write",
	}); err != nil {
		t.Fatalf("hindsight Retain: %v", err)
	}

	recalled, err := adapter.Recall(context.Background(), "team-core", domain.MemoryQuery{Text: "race", TopK: 5})
	if err != nil || len(recalled) != 1 || recalled[0].Content != "Always run go test -race" {
		t.Fatalf("hindsight Recall mismatch: %+v err=%v", recalled, err)
	}

	ref, err := adapter.Reflect(context.Background(), "team-core", "concurrency")
	if err != nil || len(ref.Synthesized) != 1 {
		t.Fatalf("hindsight Reflect mismatch: %+v err=%v", ref, err)
	}

	if authHeader != "Bearer hs-secret" || len(paths) != 3 {
		t.Fatalf("unexpected hindsight HTTP calls: auth=%q paths=%v", authHeader, paths)
	}
}
