package evals

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

func TestHTTPReleaseFuzzerPassesResilientServerAndCatches5xxCrash(t *testing.T) {
	safeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer safeSrv.Close()

	passRep, err := RunHTTPFuzz(context.Background(), HTTPFuzzConfig{
		BaseURL:     safeSrv.URL,
		Routes:      []string{"/api/items"},
		Seed:        42,
		Iterations:  25,
		Concurrency: 4,
	})
	if err != nil || !passRep.Passed || len(passRep.Findings) != 0 {
		t.Fatalf("expected resilient server to pass fuzzing, got %+v err=%v", passRep, err)
	}

	buggySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "{") && !json.Valid(raw) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("unhandled parser panic"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer buggySrv.Close()

	failRep, err := RunHTTPFuzz(context.Background(), HTTPFuzzConfig{
		BaseURL:     buggySrv.URL,
		Routes:      []string{"/api/items"},
		Seed:        42,
		Iterations:  30,
		Concurrency: 4,
	})
	if err != nil {
		t.Fatalf("RunHTTPFuzz error: %v", err)
	}
	if failRep.Passed || len(failRep.Findings) == 0 {
		t.Fatalf("expected fuzzer to catch 500 crash on malformed JSON, got %+v", failRep)
	}
	if !strings.Contains(failRep.Findings[0].Repro, "curl ") {
		t.Fatalf("expected reproducible curl command in finding, got %+v", failRep.Findings[0])
	}
}

type blindJudgeMock struct {
	t *testing.T
}

func (m *blindJudgeMock) Name() string { return "blind-judge-mock" }

func (m *blindJudgeMock) Stream(_ context.Context, req provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	if len(req.Messages) != 1 {
		m.t.Fatalf("blind judge must receive strictly 1 isolated message, got %d", len(req.Messages))
	}
	return provider.Response{
		Message:    domain.Message{Role: domain.RoleAssistant, Text: `{"passed":true,"score":95,"summary":"Output satisfies rubric cleanly.","deficiencies":[]}`},
		StopReason: domain.StopReasonEndTurn,
		Usage:      domain.TokenUsage{InputTokens: 80, OutputTokens: 30},
	}, nil
}

func TestBlindEvaluatorCombinesDeterministicAndBlindJudgeChecks(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	report, err := RunBlindEval(context.Background(), BlindEvalConfig{
		SuiteName:     "smoke-blind",
		WorkspaceRoot: root,
		Runner:        runner,
		Provider:      &blindJudgeMock{t: t},
		Model:         "mock-model",
		Scenarios: []domain.EvalScenario{
			{
				ID:              "E1",
				Name:            "CLI Version Output",
				Command:         "echo 'agentrt 0.3.0-phase3'",
				ExpectedSubstrs: []string{"0.3.0-phase3"},
				Rubric:          "Output must report version cleanly with exit code 0.",
			},
			{
				ID:              "E2",
				Name:            "Deterministic Only",
				Command:         "echo 'POLICY PASS'",
				ExpectedSubstrs: []string{"POLICY PASS"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunBlindEval: %v", err)
	}
	if !report.Passed || report.PassCount != 2 || report.MeanScore != 97.5 {
		t.Fatalf("unexpected blind eval report: %+v", report)
	}
}
