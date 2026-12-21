package aci

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/memory"
	"anvil.dev/anvil/internal/sandbox"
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
	if len(schemas) != 9 {
		t.Fatalf("expected 9 builtin tools, got %d", len(schemas))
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

func TestHooksLoadSkillAndSubdirectoryScopedDisclosure(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg", "billing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "billing", "AGENTS.md"), []byte("Always use integer cents for currency."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "billing", "ledger.go"), []byte("package billing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".anvil", "skills", "db-migrate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".anvil", "skills", "db-migrate", "SKILL.md"), []byte("---\nname: db-migrate\ndescription: Safe migration steps\n---\nRun dry-run first.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	hooks := sandbox.NewHookRunner(runner, []domain.HookRule{
		{
			Name:        "deny-env",
			Event:       domain.HookPreToolUse,
			ToolMatcher: "read_file",
			Command:     `case "$ANVIL_TOOL_TARGET" in *.env) echo "no secrets" >&2; exit 2;; esac`,
		},
	})

	reg := NewRegistry(ToolContext{
		WorkspaceRoot: root,
		Runner:        runner,
		Gate:          sandbox.DefaultPolicyGate(true),
		Hooks:         hooks,
	}, nil)
	if err := RegisterBuiltinTools(reg); err != nil {
		t.Fatal(err)
	}

	blocked := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "h1",
		Name:      "read_file",
		Arguments: json.RawMessage(`{"path":".env"}`),
	})
	if !blocked.IsError || !strings.Contains(blocked.Content, "hook_blocked") || !strings.Contains(blocked.Content, "no secrets") {
		t.Fatalf("expected hook_blocked observation, got: %+v", blocked)
	}

	firstRead := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "s1",
		Name:      "read_file",
		Arguments: json.RawMessage(`{"path":"pkg/billing/ledger.go"}`),
	})
	if firstRead.IsError || !strings.Contains(firstRead.Content, "Always use integer cents") {
		t.Fatalf("expected scoped subdirectory AGENTS.md disclosure on first visit, got: %+v", firstRead)
	}

	secondRead := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "s2",
		Name:      "read_file",
		Arguments: json.RawMessage(`{"path":"pkg/billing/ledger.go"}`),
	})
	if secondRead.IsError || strings.Contains(secondRead.Content, "Always use integer cents") {
		t.Fatalf("scoped subdirectory AGENTS.md should only be disclosed once, got: %+v", secondRead)
	}

	skillRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "sk1",
		Name:      "load_skill",
		Arguments: json.RawMessage(`{"name":"db-migrate"}`),
	})
	if skillRes.IsError || !strings.Contains(skillRes.Content, "Run dry-run first.") {
		t.Fatalf("expected load_skill to return full body, got: %+v", skillRes)
	}

	memReg := NewRegistry(ToolContext{
		WorkspaceRoot: root,
		Runner:        runner,
		Gate:          sandbox.NewScopedGate(sandbox.DefaultPolicyGate(true), root, []string{"pkg/billing"}),
		Memory:        memory.NewLocalBackend(root, nil, ""),
		MemoryBank:    "billing-bank",
	}, nil)
	if err := RegisterBuiltinTools(memReg); err != nil {
		t.Fatal(err)
	}
	retRes := memReg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "m1",
		Name:      "retain_memory",
		Arguments: json.RawMessage(`{"network":"world","content":"All invoices use UTC timestamps","scope_paths":["pkg/billing"],"confidence":0.9}`),
	})
	if retRes.IsError || !strings.Contains(retRes.Content, "Retained memory") {
		t.Fatalf("retain_memory failed: %+v", retRes)
	}
	recRes := memReg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "m2",
		Name:      "recall_memory",
		Arguments: json.RawMessage(`{"query":"UTC invoices","scope_paths":["pkg/billing"]}`),
	})
	if recRes.IsError || !strings.Contains(recRes.Content, "UTC timestamps") {
		t.Fatalf("recall_memory failed: %+v", recRes)
	}
}

func TestAtomicEditPreservesPermissionsAndReadRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	scriptPath := filepath.Join(root, "run.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(root, "big.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(17 * 1024 * 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(ToolContext{WorkspaceRoot: root, Runner: runner, Gate: sandbox.DefaultPolicyGate(true)}, nil)
	if err := RegisterBuiltinTools(reg); err != nil {
		t.Fatal(err)
	}

	editRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "e1",
		Name:      "edit_file",
		Arguments: json.RawMessage(`{"path":"run.sh","target":"echo old","replacement":"echo new"}`),
	})
	if editRes.IsError {
		t.Fatalf("edit_file failed: %s", editRes.Content)
	}
	info, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("expected file perm 0755 preserved, got %o", info.Mode().Perm())
	}

	readRes := reg.ExecuteOne(context.Background(), domain.ToolCall{
		ID:        "r1",
		Name:      "read_file",
		Arguments: json.RawMessage(`{"path":"big.bin"}`),
	})
	if !readRes.IsError || !strings.Contains(readRes.Content, "limit") {
		t.Fatalf("expected oversized read_file error, got: %+v", readRes)
	}
}

func BenchmarkExecuteBatchReadOnly(b *testing.B) {
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte("package sample\n\nfunc Hello() string { return \"world\" }\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		b.Fatal(err)
	}
	reg := NewRegistry(ToolContext{WorkspaceRoot: root, Runner: runner, Gate: sandbox.DefaultPolicyGate(true)}, nil)
	if err := RegisterBuiltinTools(reg); err != nil {
		b.Fatal(err)
	}
	calls := []domain.ToolCall{
		{ID: "1", Name: "read_file", Arguments: json.RawMessage(`{"path":"sample.go"}`)},
		{ID: "2", Name: "list_dir", Arguments: json.RawMessage(`{"path":"."}`)},
		{ID: "3", Name: "grep_search", Arguments: json.RawMessage(`{"pattern":"Hello"}`)},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = reg.ExecuteBatch(context.Background(), calls)
	}
}
