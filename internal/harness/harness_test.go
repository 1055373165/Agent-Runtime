package harness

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
	"github.com/1055373165/Agent-Runtime/internal/store"
)

type scriptedProvider struct {
	mu       sync.Mutex
	calls    int
	requests []provider.Request
	handlers []func(req provider.Request) (provider.Response, error)
}

func (p *scriptedProvider) Name() string {
	return "scripted-mock"
}

func (p *scriptedProvider) Stream(_ context.Context, req provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	p.mu.Lock()
	idx := p.calls
	p.calls++
	p.requests = append(p.requests, req)
	p.mu.Unlock()

	if idx >= len(p.handlers) {
		return provider.Response{}, errors.New("unexpected extra provider call")
	}
	return p.handlers[idx](req)
}

func initTempGoGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	goMod := "module github.com/1055373165/Agent-Runtime\n\ngo 1.23.3\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o644); err != nil {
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
	cmds := []string{
		"git init -b main",
		"git config user.email test@agent-runtime.local",
		"git config user.name AgentTest",
		"git add -A && git commit -m 'init'",
	}
	for _, c := range cmds {
		res, runErr := runner.RunShell(context.Background(), c, 10*time.Second, false)
		if runErr != nil || res.ExitCode != 0 {
			t.Fatalf("git init step %q failed: %s %v", c, res.Stderr, runErr)
		}
	}
	return root
}

func TestEndToEndInnerLoopWithPolicySelfRepairAndZeroBiasReview(t *testing.T) {
	root := initTempGoGitRepo(t)

	mock := &scriptedProvider{
		handlers: []func(req provider.Request) (provider.Response, error){
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						Text: `{"architecture_spec":"# Spec\nAdd Multiply in internal/domain","features":[{"id":"F1","title":"Add Multiply function","acceptance_criteria":["Multiply(a,b) returns a*b","Unit tests pass with -race"]}]}`,
					},
					StopReason: domain.StopReasonEndTurn,
					Usage:      domain.TokenUsage{InputTokens: 120, OutputTokens: 80},
				}, nil
			},
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						ToolCalls: []domain.ToolCall{
							{
								ID:        "tc_1",
								Name:      "write_file",
								Arguments: json.RawMessage(`{"path":"internal/domain/math.go","content":"package domain\n\n// slop comment that must fail policy\nfunc Multiply(a, b int) int {\n\treturn a * b\n}\n"}`),
							},
							{
								ID:        "tc_2",
								Name:      "write_file",
								Arguments: json.RawMessage(`{"path":"internal/domain/math_test.go","content":"package domain\n\nimport \"testing\"\n\nfunc TestMultiply(t *testing.T) {\n\tif Multiply(6, 7) != 42 {\n\t\tt.Fatalf(\"expected 42\")\n\t}\n}\n"}`),
							},
						},
					},
					StopReason: domain.StopReasonToolUse,
					Usage:      domain.TokenUsage{InputTokens: 200, OutputTokens: 100, CacheReadTokens: 150},
				}, nil
			},
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						Text: "Implemented Multiply and its unit test.",
					},
					StopReason: domain.StopReasonEndTurn,
					Usage:      domain.TokenUsage{InputTokens: 250, OutputTokens: 30, CacheReadTokens: 200},
				}, nil
			},
			func(req provider.Request) (provider.Response, error) {
				lastMsg := req.Messages[len(req.Messages)-1]
				if !strings.Contains(lastMsg.Text, "style/no-slop-comments") {
					t.Fatalf("expected policy gate rejection feedback in builder prompt, got: %s", lastMsg.Text)
				}
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						ToolCalls: []domain.ToolCall{
							{
								ID:        "tc_3",
								Name:      "edit_file",
								Arguments: json.RawMessage(`{"path":"internal/domain/math.go","target":"// slop comment that must fail policy\n","replacement":""}`),
							},
						},
					},
					StopReason: domain.StopReasonToolUse,
					Usage:      domain.TokenUsage{InputTokens: 300, OutputTokens: 60},
				}, nil
			},
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						Text: "Removed the forbidden comment; ready for verification and review.",
					},
					StopReason: domain.StopReasonEndTurn,
					Usage:      domain.TokenUsage{InputTokens: 320, OutputTokens: 25},
				}, nil
			},
			func(req provider.Request) (provider.Response, error) {
				if len(req.Messages) != 1 {
					t.Fatalf("zero-bias reviewer must receive isolated 1-message context, got %d", len(req.Messages))
				}
				if !strings.Contains(req.Messages[0].Text, "func Multiply(a, b int) int") {
					t.Fatalf("expected code diff in zero-bias reviewer prompt")
				}
				if !strings.Contains(req.Messages[0].Text, "go-test-race") {
					t.Fatalf("expected verification bundle in zero-bias reviewer prompt")
				}
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						Text: `{"approved":true,"summary":"Clean minimal implementation passing policy and race tests.","issues":[]}`,
					},
					StopReason: domain.StopReasonEndTurn,
					Usage:      domain.TokenUsage{InputTokens: 400, OutputTokens: 40},
				}, nil
			},
		},
	}

	engine, err := NewEngine(Config{
		WorkspaceRoot: root,
		Model:         "mock-model",
		Provider:      mock,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	cp, err := engine.Run(context.Background(), "e2e-run-1", domain.GoalInput{
		Goal: "Add Multiply(a, b int) int with unit tests",
	})
	if err != nil {
		t.Fatalf("Engine.Run failed: %v", err)
	}
	if cp.Phase != domain.PhaseCompleted {
		t.Fatalf("expected PhaseCompleted, got %s", cp.Phase)
	}
	if cp.Branch != "feat/agentrt-e2e-run-1" {
		t.Fatalf("unexpected git branch: %s", cp.Branch)
	}
	if cp.CumulativeUsage.CacheReadTokens != 350 {
		t.Fatalf("expected accumulated cache read tokens 350, got %d", cp.CumulativeUsage.CacheReadTokens)
	}

	rs, err := store.Open(root, "e2e-run-1")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := rs.LoadLedger()
	if err != nil {
		t.Fatal(err)
	}
	if !ledger.AllPassed() || ledger.Features[0].CommitSHA == "" {
		t.Fatalf("expected ledger feature passed with commit SHA, got %+v", ledger.Features)
	}
}

func TestCrashAndResumeSkipsInitializerAndCompletes(t *testing.T) {
	root := initTempGoGitRepo(t)

	failingMock := &scriptedProvider{
		handlers: []func(req provider.Request) (provider.Response, error){
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						Text: `{"architecture_spec":"# Spec","features":[{"id":"F1","title":"No-op check","acceptance_criteria":["Passes tests"]}]}`,
					},
					StopReason: domain.StopReasonEndTurn,
				}, nil
			},
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{}, errors.New("simulated network crash")
			},
		},
	}

	engine1, err := NewEngine(Config{
		WorkspaceRoot: root,
		Model:         "mock-model",
		Provider:      failingMock,
		DisableReview: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	failedCP, runErr := engine1.Run(context.Background(), "resume-run-1", domain.GoalInput{Goal: "Resume test"})
	if runErr == nil || failedCP.Phase != domain.PhaseFailed {
		t.Fatalf("expected simulated failure checkpoint, got phase=%s err=%v", failedCP.Phase, runErr)
	}

	resumedMock := &scriptedProvider{
		handlers: []func(req provider.Request) (provider.Response, error){
			func(req provider.Request) (provider.Response, error) {
				return provider.Response{
					Message: domain.Message{
						Role: domain.RoleAssistant,
						Text: "Ready after resume.",
					},
					StopReason: domain.StopReasonEndTurn,
				}, nil
			},
		},
	}

	engine2, err := NewEngine(Config{
		WorkspaceRoot: root,
		Model:         "mock-model",
		Provider:      resumedMock,
		DisableReview: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	doneCP, err := engine2.Resume(context.Background(), "resume-run-1")
	if err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if doneCP.Phase != domain.PhaseCompleted {
		t.Fatalf("expected PhaseCompleted after resume, got %s", doneCP.Phase)
	}
	if resumedMock.calls != 1 {
		t.Fatalf("expected exactly 1 resumed builder call without re-running initializer, got %d", resumedMock.calls)
	}
}
