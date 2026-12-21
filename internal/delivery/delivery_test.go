package delivery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

func TestPRManagerDryRunEmitsProofArtifacts(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewPRManager(root, runner, filepath.Join(root, ".agentrt", "delivery"))

	spec, err := mgr.BuildSpec(context.Background(), PRInput{
		BaseBranch: "main",
		HeadBranch: "feat/phase3",
		Title:      "feat: ship canary verifier",
		Summary:    "Adds post-deploy canary probes and rollback hook.",
		PolicyReport: &domain.PolicyReport{
			Passed:     true,
			FilesCount: 42,
		},
		Verification: &domain.VerificationBundle{
			Passed: true,
			Checks: []domain.VerificationCheck{
				{Name: "go-test-race", Kind: "unit", Passed: true, DurationMS: 1200},
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildSpec: %v", err)
	}
	if !strings.Contains(spec.Body, "go-test-race") || !strings.Contains(spec.Body, "42 file(s)") {
		t.Fatalf("expected verification and policy evidence in PR body, got:\n%s", spec.Body)
	}

	receipt, err := mgr.CreatePR(context.Background(), spec, true)
	if err != nil {
		t.Fatalf("CreatePR dryRun: %v", err)
	}
	if !receipt.DryRun || receipt.Created || receipt.Forge != "generic" {
		t.Fatalf("expected generic dry-run receipt, got %+v", receipt)
	}
	if _, err := os.Stat(receipt.BodyPath); err != nil {
		t.Fatalf("expected persisted pr-body.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".agentrt", "delivery", "change-request.json")); err != nil {
		t.Fatalf("expected persisted change-request.json: %v", err)
	}
}

func TestParseRemoteRepoSlugAndAllForgeAdapters(t *testing.T) {
	cases := map[string]string{
		"https://gitlab.corp.internal/platform/sub/agent.git": "platform/sub/agent",
		"git@gitlab.corp.internal:platform/sub/agent.git":     "platform/sub/agent",
		"ssh://git@gitea.internal:2222/team/runtime.git":      "team/runtime",
		"https://github.com/1055373165/Agent-Runtime.git":     "1055373165/Agent-Runtime",
	}
	for raw, want := range cases {
		if got := ParseRemoteRepoSlug(raw); got != want {
			t.Fatalf("ParseRemoteRepoSlug(%q) = %q, want %q", raw, got, want)
		}
	}

	spec := domain.PRSpec{
		BaseBranch: "main",
		HeadBranch: "feat/vendor-neutral",
		Title:      "feat: decouple forge",
		Body:       "proof",
		Draft:      true,
	}

	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RawPath
		if gotPath == "" {
			gotPath = r.URL.Path
		}
		if tok := r.Header.Get("PRIVATE-TOKEN"); tok != "" {
			gotAuth = "PRIVATE-TOKEN:" + tok
		} else {
			gotAuth = r.Header.Get("Authorization")
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"web_url":"https://gitlab.corp/mr/1","html_url":"https://forge.corp/pr/2","url":"https://hook.corp/cr/3"}`))
	}))
	defer srv.Close()

	gl, err := NewForgeAdapter(ForgeConfig{Kind: "gitlab", BaseURL: srv.URL, Repository: "platform/agent", Token: "gl-tok"})
	if err != nil {
		t.Fatal(err)
	}
	glURL, err := gl.CreateChangeRequest(context.Background(), spec, "")
	if err != nil || glURL != "https://gitlab.corp/mr/1" || gotAuth != "PRIVATE-TOKEN:gl-tok" || !strings.Contains(gotPath, "/api/v4/projects/platform%2Fagent/merge_requests") {
		t.Fatalf("gitlab adapter mismatch: url=%q auth=%q path=%q err=%v", glURL, gotAuth, gotPath, err)
	}

	gt, err := NewForgeAdapter(ForgeConfig{Kind: "gitea", BaseURL: srv.URL, Repository: "team/agent", Token: "gt-tok"})
	if err != nil {
		t.Fatal(err)
	}
	gtURL, err := gt.CreateChangeRequest(context.Background(), spec, "")
	if err != nil || gtURL != "https://forge.corp/pr/2" || gotAuth != "token gt-tok" || gotPath != "/api/v1/repos/team/agent/pulls" {
		t.Fatalf("gitea adapter mismatch: url=%q auth=%q path=%q err=%v", gtURL, gotAuth, gotPath, err)
	}

	gh, err := NewForgeAdapter(ForgeConfig{Kind: "github", BaseURL: srv.URL, Repository: "org/agent", Token: "gh-tok"})
	if err != nil {
		t.Fatal(err)
	}
	ghURL, err := gh.CreateChangeRequest(context.Background(), spec, "")
	if err != nil || ghURL != "https://forge.corp/pr/2" || gotAuth != "Bearer gh-tok" || gotPath != "/repos/org/agent/pulls" {
		t.Fatalf("github adapter mismatch: url=%q auth=%q path=%q err=%v", ghURL, gotAuth, gotPath, err)
	}

	wh, err := NewForgeAdapter(ForgeConfig{Kind: "webhook", BaseURL: srv.URL + "/hooks/cr", Token: "wh-tok"})
	if err != nil {
		t.Fatal(err)
	}
	whURL, err := wh.CreateChangeRequest(context.Background(), spec, "/tmp/body.md")
	if err != nil || whURL != "https://hook.corp/cr/3" || gotAuth != "Bearer wh-tok" || gotPath != "/hooks/cr" {
		t.Fatalf("webhook adapter mismatch: url=%q auth=%q path=%q err=%v", whURL, gotAuth, gotPath, err)
	}

	gen, err := NewForgeAdapter(ForgeConfig{Kind: "generic"})
	if err != nil {
		t.Fatal(err)
	}
	genURL, err := gen.CreateChangeRequest(context.Background(), spec, "/tmp/pr-body.md")
	if err != nil || genURL != "file:///tmp/pr-body.md" {
		t.Fatalf("generic adapter mismatch: url=%q err=%v", genURL, err)
	}
}

func TestCanaryVerifierPassesAndTriggersRollbackOnFailure(t *testing.T) {
	root := t.TempDir()
	runner, err := sandbox.NewRunner(root)
	if err != nil {
		t.Fatal(err)
	}

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","version":"v3"}`))
	}))
	defer healthySrv.Close()

	verifier := NewCanaryVerifier(runner)
	passReport, err := verifier.Verify(context.Background(), CanaryConfig{
		BaseURL:       healthySrv.URL,
		Rounds:        2,
		RoundInterval: 10 * time.Millisecond,
		Probes: []HTTPProbeSpec{
			{Name: "health", Path: "/health", ExpectedStatus: 200, MustContain: []string{`"status":"ok"`}, MaxLatencyMS: 2000},
		},
	})
	if err != nil || !passReport.Passed || len(passReport.Probes) != 2 {
		t.Fatalf("expected passing 2-round canary report, got %+v err=%v", passReport, err)
	}

	brokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("panic: nil pointer"))
	}))
	defer brokenSrv.Close()

	failReport, err := verifier.Verify(context.Background(), CanaryConfig{
		BaseURL:         brokenSrv.URL,
		Rounds:          2,
		RollbackCommand: "echo rolled-back > rollback.marker && echo rollback-done",
		Probes: []HTTPProbeSpec{
			{Name: "health", Path: "/health", ExpectedStatus: 200},
		},
	})
	if err != nil {
		t.Fatalf("unexpected hard error on failed canary: %v", err)
	}
	if failReport.Passed || !failReport.RolledBack {
		t.Fatalf("expected failed canary with automatic rollback, got %+v", failReport)
	}
	if _, err := os.Stat(filepath.Join(root, "rollback.marker")); err != nil {
		t.Fatalf("expected rollback command side-effect marker file: %v", err)
	}
}
