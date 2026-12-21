package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type multiSliceMockProvider struct {
	mu               sync.Mutex
	sliceSteps       map[string]int
	sawScopedBlocked bool
	sawS3Contracts   bool
	explorerModel    string
	reviewerModel    string
}

func newMultiSliceMockProvider() *multiSliceMockProvider {
	return &multiSliceMockProvider{
		sliceSteps: make(map[string]int),
	}
}

func (m *multiSliceMockProvider) Name() string {
	return "multi-slice-mock"
}

func (m *multiSliceMockProvider) Stream(_ context.Context, req provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	if strings.Contains(req.SystemPrompt, "Ephemeral Read-Only Explorer Mode") {
		m.mu.Lock()
		m.explorerModel = req.Model
		m.mu.Unlock()
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: "CodebaseDigest: Go 1.23 module ready for internal/domain subpackages."},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 60, OutputTokens: 20},
		}, nil
	}

	if strings.Contains(req.SystemPrompt, "Zero-Bias Code Reviewer") {
		m.mu.Lock()
		m.reviewerModel = req.Model
		m.mu.Unlock()
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: `{"approved":true,"summary":"Clean bounded-context slice.","issues":[]}`},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 90, OutputTokens: 25},
		}, nil
	}

	firstUser := req.Messages[0].Text
	if strings.Contains(firstUser, "BOUNDED-CONTEXT PLANNER") {
		plan := `{
			"architecture_spec": "# Multi-Slice Architecture\nCreate alpha and beta in parallel, then integrate in combined.",
			"slices": [
				{
					"id": "S1",
					"title": "Alpha package",
					"owned_paths": ["internal/domain/alpha"],
					"depends_on": [],
					"acceptance_criteria": ["alpha.Value() returns 10"]
				},
				{
					"id": "S2",
					"title": "Beta package",
					"owned_paths": ["internal/domain/beta"],
					"depends_on": [],
					"acceptance_criteria": ["beta.Value() returns 32"]
				},
				{
					"id": "S3",
					"title": "Combined package",
					"owned_paths": ["internal/domain/combined"],
					"depends_on": ["S1", "S2"],
					"acceptance_criteria": ["combined.Total() returns 42"]
				}
			]
		}`
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: plan},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 150, OutputTokens: 120},
		}, nil
	}

	sliceID := detectSliceID(firstUser)
	if sliceID == "" {
		return provider.Response{}, errors.New("could not determine slice ID from prompt")
	}

	if strings.Contains(firstUser, "INITIALIZER stage") {
		if sliceID == "S3" && strings.Contains(firstUser, "slice=S1") && strings.Contains(firstUser, "slice=S2") {
			m.mu.Lock()
			m.sawS3Contracts = true
			m.mu.Unlock()
		}
		initJSON := `{"architecture_spec":"Slice spec","features":[{"id":"F1","title":"Implement ` + sliceID + `","acceptance_criteria":["Passes tests"]}]}`
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: initJSON},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 80, OutputTokens: 40},
		}, nil
	}

	m.mu.Lock()
	m.sliceSteps[sliceID]++
	step := m.sliceSteps[sliceID]
	m.mu.Unlock()

	switch sliceID {
	case "S1":
		if step == 1 {
			return provider.Response{
				Message: domain.Message{
					Role: domain.RoleAssistant,
					ToolCalls: []domain.ToolCall{
						{
							ID:        "s1_bad_write",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/beta/illegal.go","content":"package beta\n"}`),
						},
					},
				},
				StopReason: domain.StopReasonToolUse,
				Usage:      domain.TokenUsage{InputTokens: 100, OutputTokens: 40},
			}, nil
		}
		if step == 2 {
			last := req.Messages[len(req.Messages)-1]
			if len(last.ToolResults) == 1 && last.ToolResults[0].IsError && strings.Contains(last.ToolResults[0].Content, "bounded-context ownership violation") {
				m.mu.Lock()
				m.sawScopedBlocked = true
				m.mu.Unlock()
			}
			return provider.Response{
				Message: domain.Message{
					Role: domain.RoleAssistant,
					ToolCalls: []domain.ToolCall{
						{
							ID:        "s1_a",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/alpha/alpha.go","content":"package alpha\n\nfunc Value() int {\n\treturn 10\n}\n"}`),
						},
						{
							ID:        "s1_t",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/alpha/alpha_test.go","content":"package alpha\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tif Value() != 10 {\n\t\tt.Fatalf(\"want 10\")\n\t}\n}\n"}`),
						},
					},
				},
				StopReason: domain.StopReasonToolUse,
				Usage:      domain.TokenUsage{InputTokens: 120, OutputTokens: 70},
			}, nil
		}
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: "Alpha complete."},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 110, OutputTokens: 20},
		}, nil

	case "S2":
		if step == 1 {
			return provider.Response{
				Message: domain.Message{
					Role: domain.RoleAssistant,
					ToolCalls: []domain.ToolCall{
						{
							ID:        "s2_b",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/beta/beta.go","content":"package beta\n\nfunc Value() int {\n\treturn 32\n}\n"}`),
						},
						{
							ID:        "s2_t",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/beta/beta_test.go","content":"package beta\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tif Value() != 32 {\n\t\tt.Fatalf(\"want 32\")\n\t}\n}\n"}`),
						},
					},
				},
				StopReason: domain.StopReasonToolUse,
				Usage:      domain.TokenUsage{InputTokens: 120, OutputTokens: 70},
			}, nil
		}
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: "Beta complete."},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 110, OutputTokens: 20},
		}, nil

	case "S3":
		if step == 1 {
			return provider.Response{
				Message: domain.Message{
					Role: domain.RoleAssistant,
					ToolCalls: []domain.ToolCall{
						{
							ID:        "s3_c",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/combined/combined.go","content":"package combined\n\nimport (\n\t\"github.com/1055373165/Agent-Runtime/internal/domain/alpha\"\n\t\"github.com/1055373165/Agent-Runtime/internal/domain/beta\"\n)\n\nfunc Total() int {\n\treturn alpha.Value() + beta.Value()\n}\n"}`),
						},
						{
							ID:        "s3_t",
							Name:      "write_file",
							Arguments: json.RawMessage(`{"path":"internal/domain/combined/combined_test.go","content":"package combined\n\nimport \"testing\"\n\nfunc TestTotal(t *testing.T) {\n\tif Total() != 42 {\n\t\tt.Fatalf(\"want 42\")\n\t}\n}\n"}`),
						},
					},
				},
				StopReason: domain.StopReasonToolUse,
				Usage:      domain.TokenUsage{InputTokens: 140, OutputTokens: 90},
			}, nil
		}
		return provider.Response{
			Message:    domain.Message{Role: domain.RoleAssistant, Text: "Combined integration complete."},
			StopReason: domain.StopReasonEndTurn,
			Usage:      domain.TokenUsage{InputTokens: 120, OutputTokens: 20},
		}, nil
	}

	return provider.Response{}, errors.New("unhandled slice step")
}

func detectSliceID(prompt string) string {
	for _, id := range []string{"S1", "S2", "S3"} {
		if strings.Contains(prompt, "Bounded-Context Slice "+id+":") {
			return id
		}
	}
	return ""
}

func initTempOrchestratorRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/1055373165/Agent-Runtime\n\ngo 1.23.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".agentrt/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "internal", "domain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "domain", "base.go"), []byte("package domain\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"git init -b main",
		"git config user.email test@agent-runtime.local",
		"git config user.name AgentTest",
		"git add -A && git commit -m 'init'",
	} {
		if res, err := runner.RunShell(context.Background(), cmd, 10*time.Second, false); err != nil || res.ExitCode != 0 {
			t.Fatalf("git setup %q failed: %s %v", cmd, res.Stderr, err)
		}
	}
	return root
}

func TestOrchestratorParallelWorktreesScopedGateAndArtifactBusE2E(t *testing.T) {
	root := initTempOrchestratorRepo(t)
	mock := newMultiSliceMockProvider()

	orch, err := New(Config{
		WorkspaceRoot: root,
		Models: domain.ModelProfile{
			Primary:  "primary-model",
			Fast:     "fast-model",
			Reviewer: "reviewer-model",
		},
		Provider:       mock,
		MaxConcurrency: 2,
		EnableExplorer: true,
	})
	if err != nil {
		t.Fatalf("orchestrator.New: %v", err)
	}

	state, err := orch.Run(context.Background(), "orch-e2e-1", domain.GoalInput{
		Goal: "Build alpha, beta in parallel and combine them",
	})
	if err != nil {
		t.Fatalf("Orchestrator.Run failed: %v", err)
	}
	if state.Phase != domain.PhaseCompleted {
		t.Fatalf("expected PhaseCompleted, got %s", state.Phase)
	}
	if !mock.sawScopedBlocked {
		t.Fatalf("expected ScopedGate to block S1 cross-boundary write to beta/")
	}
	if !mock.sawS3Contracts {
		t.Fatalf("expected S3 downstream slice to receive typed Artifact Bus contracts from S1 and S2")
	}
	if mock.explorerModel != "fast-model" {
		t.Fatalf("expected Explorer to route to fast-model, got %q", mock.explorerModel)
	}
	if mock.reviewerModel != "reviewer-model" {
		t.Fatalf("expected Zero-Bias Reviewer to route to reviewer-model, got %q", mock.reviewerModel)
	}

	for _, s := range state.Plan.Slices {
		if s.Status != domain.SliceCompleted || s.MergeCommitSHA == "" {
			t.Fatalf("expected slice %s completed with merge SHA, got %+v", s.ID, s)
		}
	}

	for _, rel := range []string{
		"internal/domain/alpha/alpha.go",
		"internal/domain/beta/beta.go",
		"internal/domain/combined/combined.go",
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("expected integrated file %s to exist: %v", rel, err)
		}
	}

	if _, err := os.Stat(filepath.Join(root, "internal/domain/beta/illegal.go")); !os.IsNotExist(err) {
		t.Fatalf("blocked cross-boundary file must not exist")
	}

	loaded, err := LoadOrchestratorState(root, "orch-e2e-1")
	if err != nil || loaded.Phase != domain.PhaseCompleted {
		t.Fatalf("expected persisted OrchestratorState PhaseCompleted, got %+v err=%v", loaded, err)
	}
}
