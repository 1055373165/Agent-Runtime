package orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/provider"
)

func TestArtifactBusConcurrentPublishReloadAndFiltering(t *testing.T) {
	runDir := t.TempDir()
	bus, err := OpenArtifactBus(runDir, "orch-1")
	if err != nil {
		t.Fatalf("OpenArtifactBus: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sliceID := "S1"
			if idx%2 == 1 {
				sliceID = "S2"
			}
			if _, err := bus.Publish(sliceID, domain.ArtifactContract, "contract summary", map[string]int{"i": idx}); err != nil {
				t.Errorf("Publish failed: %v", err)
			}
		}(i)
	}
	wg.Wait()

	reopened, err := OpenArtifactBus(runDir, "orch-1")
	if err != nil {
		t.Fatalf("reopen ArtifactBus: %v", err)
	}
	if len(reopened.All()) != 6 {
		t.Fatalf("expected 6 persisted artifacts, got %d", len(reopened.All()))
	}
	s1Only := reopened.ForSlices([]string{"S1"})
	if len(s1Only) != 3 {
		t.Fatalf("expected 3 artifacts for S1, got %d", len(s1Only))
	}
	formatted := reopened.FormatUpstreamContext([]string{"S1"})
	if !strings.Contains(formatted, "slice=S1") || strings.Contains(formatted, "slice=S2") {
		t.Fatalf("unexpected formatted upstream context:\n%s", formatted)
	}
}

type explorerMockProvider struct {
	step int
	t    *testing.T
}

func (m *explorerMockProvider) Name() string {
	return "explorer-mock"
}

func (m *explorerMockProvider) Stream(_ context.Context, req provider.Request, _ provider.StreamHandler) (provider.Response, error) {
	for _, tool := range req.Tools {
		if tool.Risk != domain.RiskReadOnly {
			m.t.Fatalf("explorer exposed non-read-only tool %q (%s)", tool.Name, tool.Risk)
		}
	}
	m.step++
	if m.step == 1 {
		return provider.Response{
			Message: domain.Message{
				Role: domain.RoleAssistant,
				ToolCalls: []domain.ToolCall{
					{ID: "e1", Name: "list_dir", Arguments: json.RawMessage(`{"path":"."}`)},
				},
			},
			StopReason: domain.StopReasonToolUse,
			Usage:      domain.TokenUsage{InputTokens: 100, OutputTokens: 30},
		}, nil
	}
	return provider.Response{
		Message: domain.Message{
			Role: domain.RoleAssistant,
			Text: "CodebaseDigest: Go module with pkg/alpha and pkg/beta packages.",
		},
		StopReason: domain.StopReasonEndTurn,
		Usage:      domain.TokenUsage{InputTokens: 140, OutputTokens: 40},
	}, nil
}

func TestExplorerIsolatesReadOnlyReconnaissance(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "alpha", "a.go"), []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	digest, usage, err := RunExplorer(context.Background(), ExplorerConfig{
		WorkspaceRoot: root,
		Model:         "mock-model",
		Provider:      &explorerMockProvider{t: t},
	}, domain.GoalInput{Goal: "Split alpha and beta"})
	if err != nil {
		t.Fatalf("RunExplorer: %v", err)
	}
	if !strings.Contains(digest, "CodebaseDigest") {
		t.Fatalf("unexpected digest: %q", digest)
	}
	if usage.Total() != 310 {
		t.Fatalf("expected 310 total explorer tokens, got %d", usage.Total())
	}
}
