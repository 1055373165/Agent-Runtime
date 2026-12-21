package policy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnginePassesOnCleanRepository(t *testing.T) {
	tmp := t.TempDir()
	mustWrite(t, filepath.Join(tmp, "go.mod"), "module example.com/testrt\n\ngo 1.23\n")
	mustWrite(t, filepath.Join(tmp, "internal/domain/model.go"), "package domain\n\ntype ID string\n")
	mustWrite(t, filepath.Join(tmp, "internal/store/repo.go"), "package store\n\nimport \"example.com/testrt/internal/domain\"\n\ntype Repo struct{ ID domain.ID }\n")

	report, err := DefaultEngine().Check(tmp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected clean repo to pass, got violations: %+v", report.Violations)
	}
}

func TestEngineRejectsDAGViolationAndSlopComment(t *testing.T) {
	tmp := t.TempDir()
	mustWrite(t, filepath.Join(tmp, "go.mod"), "module example.com/testrt\n\ngo 1.23\n")
	mustWrite(t, filepath.Join(tmp, "internal/domain/model.go"), "package domain\n\nimport \"example.com/testrt/internal/store\"\n\nvar _ = store.Version\n")
	mustWrite(t, filepath.Join(tmp, "internal/store/repo.go"), "package store\n\n// quick hack workaround\nconst Version = 1\n")

	report, err := DefaultEngine().Check(tmp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatal("expected policy violations, got passed")
	}

	seenArch := false
	seenComment := false
	for _, v := range report.Violations {
		if v.Rule == "arch/dependency-dag" {
			seenArch = true
		}
		if v.Rule == "style/no-slop-comments" {
			seenComment = true
		}
	}
	if !seenArch || !seenComment {
		t.Fatalf("expected both arch and comment violations, got: %+v", report.Violations)
	}
}

func TestSelfRepositoryPassesPolicyEngine(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	report, err := DefaultEngine().Check(root)
	if err != nil {
		t.Fatalf("self policy check error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("Anvil violated its own policy gates: %+v", report.Violations)
	}
}

func BenchmarkPolicyCheckSelf(b *testing.B) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		b.Fatal(err)
	}
	engine := DefaultEngine()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		report, err := engine.Check(root)
		if err != nil || !report.Passed {
			b.Fatalf("policy check failed: passed=%v err=%v", report.Passed, err)
		}
	}
}

func mustWrite(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
