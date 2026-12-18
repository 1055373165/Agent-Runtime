package verify

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

func TestFactoryProducesPassingAndFailingBundles(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	passFactory := NewFactory(runner, []CheckSpec{
		{Name: "smoke-ok", Kind: "unit", Command: "echo all-good", Timeout: 5 * time.Second},
	})
	passBundle, err := passFactory.Run(context.Background(), "run-1", "F1")
	if err != nil {
		t.Fatalf("passFactory.Run: %v", err)
	}
	if !passBundle.Passed || len(passBundle.Checks) != 1 || !passBundle.Checks[0].Passed {
		t.Fatalf("expected passing bundle, got %+v", passBundle)
	}

	failFactory := NewFactory(runner, []CheckSpec{
		{Name: "smoke-ok", Kind: "static", Command: "echo ok", Timeout: 5 * time.Second},
		{Name: "smoke-fail", Kind: "unit", Command: "echo assertion failed >&2 && exit 1", Timeout: 5 * time.Second},
	})
	failBundle, err := failFactory.Run(context.Background(), "run-1", "F1")
	if err != nil {
		t.Fatalf("failFactory.Run: %v", err)
	}
	if failBundle.Passed {
		t.Fatalf("expected failing bundle")
	}
	if !strings.Contains(failBundle.Checks[1].Summary, "assertion failed") {
		t.Fatalf("expected stderr detail in summary, got: %s", failBundle.Checks[1].Summary)
	}
}
