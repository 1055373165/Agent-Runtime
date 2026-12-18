package aci

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

func TestBuiltinToolsAndDeterministicSchemasAndBatchExecution(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry(ToolContext{
		WorkspaceRoot: root,
		Runner:        runner,
		Gate:          sandbox.DefaultPolicyGate(true),
	}, nil)
	if err := RegisterBuiltinTools(reg); err != nil {
		t.Fatalf("RegisterBuiltinTools: %v", err)
	}

	schemas := reg.Schemas()
	if len(schemas) != 6 {
		t.Fatalf("expected 6 builtin tools, got %d", len(schemas))
	}
	for i := 1; i < len(schemas); i++ {
		if schemas[i-1].Name >= schemas[i].Name {
			t.Fatalf("schemas must be strictly sorted for prefix cache stability")
		}
	}

	writeRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "c1",
		Name:      "write_file",
		Arguments: json.RawMessage(`{"path":"pkg/calc.go","content":"package pkg\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"}`),
	})
	if writeRes.IsError {
		t.Fatalf("write_file failed: %s", writeRes.Content)
	}

	editRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "c2",
		Name:      "edit_file",
		Arguments: json.RawMessage(`{"path":"pkg/calc.go","target":"return a + b","replacement":"return a + b + 0"}`),
	})
	if editRes.IsError {
		t.Fatalf("edit_file failed: %s", editRes.Content)
	}

	batch := reg.ExecuteBatch(context.Background(), []domain.ToolCall{
		{ID: "r1", Name: "list_dir", Arguments: json.RawMessage(`{"path":"."}`)},
		{ID: "r2", Name: "read_file", Arguments: json.RawMessage(`{"path":"pkg/calc.go","start_line":3,"end_line":5}`)},
		{ID: "r3", Name: "grep_search", Arguments: json.RawMessage(`{"pattern":"func Add"}`)},
	})
	if len(batch) != 3 {
		t.Fatalf("expected 3 batch results, got %d", len(batch))
	}
	if batch[0].IsError || !strings.Contains(batch[0].Content, "pkg/calc.go") {
		t.Fatalf("unexpected list_dir result: %+v", batch[0])
	}
	if batch[1].IsError || !strings.Contains(batch[1].Content, "4: \treturn a + b + 0") {
		t.Fatalf("unexpected read_file result: %+v", batch[1])
	}
	if batch[2].IsError || !strings.Contains(batch[2].Content, "pkg/calc.go:3:") {
		t.Fatalf("unexpected grep_search result: %+v", batch[2])
	}

	escapeRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "c3",
		Name:      "read_file",
		Arguments: json.RawMessage(`{"path":"../../etc/passwd"}`),
	})
	if !escapeRes.IsError || !strings.Contains(escapeRes.Content, "path escape denied") {
		t.Fatalf("expected path escape error observation, got: %+v", escapeRes)
	}

	shellRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "c4",
		Name:      "run_shell",
		Arguments: json.RawMessage(`{"command":"echo ok-shell"}`),
	})
	if shellRes.IsError || !strings.Contains(shellRes.Content, "ok-shell") {
		t.Fatalf("unexpected run_shell result: %+v", shellRes)
	}
}
