package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/gitops"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type PRInput struct {
	BaseBranch   string
	HeadBranch   string
	Title        string
	Summary      string
	PolicyReport *domain.PolicyReport
	Verification *domain.VerificationBundle
	Canary       *domain.CanaryReport
	Fuzz         *domain.FuzzReport
	Draft        bool
}

type PRManager struct {
	WorkspaceRoot string
	Runner        *sandbox.Runner
	GitMgr        *gitops.Manager
	ArtifactsDir  string
	RemoteName    string
	Forge         ForgeAdapter
}

func NewPRManager(workspaceRoot string, runner *sandbox.Runner, artifactsDir string) *PRManager {
	if artifactsDir == "" {
		artifactsDir = filepath.Join(workspaceRoot, ".agentrt", "delivery")
	}
	return &PRManager{
		WorkspaceRoot: workspaceRoot,
		Runner:        runner,
		GitMgr:        gitops.NewManager(runner),
		ArtifactsDir:  artifactsDir,
		RemoteName:    "origin",
		Forge:         &GenericGitAdapter{},
	}
}

func (m *PRManager) DetectRemoteRepoSlug(ctx context.Context) string {
	if m.Runner == nil || m.GitMgr == nil || !m.GitMgr.IsRepo(ctx) {
		return ""
	}
	remote := strings.TrimSpace(m.RemoteName)
	if remote == "" {
		remote = "origin"
	}
	res, err := m.Runner.RunCommand(ctx, sandbox.ExecRequest{
		Command: "git",
		Args:    []string{"remote", "get-url", remote},
		WorkDir: m.WorkspaceRoot,
		Timeout: 10 * time.Second,
	})
	if err != nil || res.ExitCode != 0 {
		return ""
	}
	return ParseRemoteRepoSlug(res.Stdout)
}

func (m *PRManager) BuildSpec(ctx context.Context, in PRInput) (domain.PRSpec, error) {
	base := strings.TrimSpace(in.BaseBranch)
	if base == "" {
		base = "main"
	}
	head := strings.TrimSpace(in.HeadBranch)
	if head == "" && m.GitMgr != nil && m.GitMgr.IsRepo(ctx) {
		if cur, err := m.GitMgr.CurrentBranch(ctx); err == nil {
			head = cur
		}
	}
	if head == "" {
		return domain.PRSpec{}, errors.New("head branch could not be determined")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = fmt.Sprintf("feat: deliver %s", head)
	}

	var body strings.Builder
	body.WriteString("## Summary\n\n")
	if strings.TrimSpace(in.Summary) != "" {
		body.WriteString(strings.TrimSpace(in.Summary))
		body.WriteString("\n\n")
	} else {
		fmt.Fprintf(&body, "Automated delivery for branch `%s` into `%s`.\n\n", head, base)
	}

	body.WriteString("## Verification Proof (Inverted Trust Pyramid)\n\n")
	if in.PolicyReport != nil {
		status := "PASS"
		if !in.PolicyReport.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&body, "- **Policy-as-Code Gate**: `%s` (%d file(s) checked, %d violation(s))\n", status, in.PolicyReport.FilesCount, len(in.PolicyReport.Violations))
	}
	if in.Verification != nil {
		status := "PASS"
		if !in.Verification.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&body, "- **Verification Bundle**: `%s` (%d check(s))\n", status, len(in.Verification.Checks))
		for _, c := range in.Verification.Checks {
			mark := "PASS"
			if !c.Passed {
				mark = "FAIL"
			}
			fmt.Fprintf(&body, "  - `%s` (%s): %s (%dms)\n", c.Name, c.Kind, mark, c.DurationMS)
		}
	}
	if in.Canary != nil {
		status := "PASS"
		if !in.Canary.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&body, "- **Canary Post-Deploy Verification**: `%s` (`%s`, %d round(s), %d probe(s), rolled_back=%v)\n",
			status, in.Canary.BaseURL, in.Canary.Rounds, len(in.Canary.Probes), in.Canary.RolledBack)
	}
	if in.Fuzz != nil {
		status := "PASS"
		if !in.Fuzz.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&body, "- **Release Fuzzing**: `%s` (mode=%s, seed=%d, iterations=%d, findings=%d)\n",
			status, in.Fuzz.Mode, in.Fuzz.Seed, in.Fuzz.Iterations, len(in.Fuzz.Findings))
	}

	if m.Runner != nil && m.GitMgr != nil && m.GitMgr.IsRepo(ctx) {
		statRes, err := m.Runner.RunCommand(ctx, sandbox.ExecRequest{
			Command: "git",
			Args:    []string{"diff", "--stat", base + "..HEAD"},
			WorkDir: m.WorkspaceRoot,
			Timeout: 15 * time.Second,
		})
		if err == nil && statRes.ExitCode == 0 && strings.TrimSpace(statRes.Stdout) != "" {
			body.WriteString("\n## Diff Stat\n\n```text\n")
			body.WriteString(strings.TrimSpace(statRes.Stdout))
			body.WriteString("\n```\n")
		}
	}

	return domain.PRSpec{
		BaseBranch: base,
		HeadBranch: head,
		Title:      title,
		Body:       body.String(),
		Draft:      in.Draft,
	}, nil
}

func (m *PRManager) CreatePR(ctx context.Context, spec domain.PRSpec, dryRun bool) (domain.PRReceipt, error) {
	if err := os.MkdirAll(m.ArtifactsDir, 0o755); err != nil {
		return domain.PRReceipt{}, fmt.Errorf("create delivery artifacts dir: %w", err)
	}

	forge := m.Forge
	if forge == nil {
		forge = &GenericGitAdapter{}
	}

	bodyPath := filepath.Join(m.ArtifactsDir, "pr-body.md")
	if err := os.WriteFile(bodyPath, []byte(spec.Body), 0o644); err != nil {
		return domain.PRReceipt{}, fmt.Errorf("write pr body: %w", err)
	}
	_ = writeJSONFile(filepath.Join(m.ArtifactsDir, "change-request.json"), spec)

	receipt := domain.PRReceipt{
		Forge:       forge.Name(),
		DryRun:      dryRun,
		BaseBranch:  spec.BaseBranch,
		HeadBranch:  spec.HeadBranch,
		Title:       spec.Title,
		BodyPath:    bodyPath,
		GeneratedAt: time.Now().UTC(),
	}

	if dryRun {
		_ = writeJSONFile(filepath.Join(m.ArtifactsDir, "pr-receipt.json"), receipt)
		return receipt, nil
	}

	if m.Runner == nil {
		return receipt, errors.New("sandbox runner required for live change-request delivery")
	}

	remote := strings.TrimSpace(m.RemoteName)
	if remote == "" {
		remote = "origin"
	}

	pushRes, err := m.Runner.RunCommand(ctx, sandbox.ExecRequest{
		Command:      "git",
		Args:         []string{"push", "-u", remote, spec.HeadBranch},
		WorkDir:      m.WorkspaceRoot,
		Timeout:      60 * time.Second,
		AllowNetwork: true,
	})
	if err != nil || pushRes.ExitCode != 0 {
		return receipt, fmt.Errorf("git push to %s failed: %s %v", remote, strings.TrimSpace(pushRes.Stderr), err)
	}

	crURL, err := forge.CreateChangeRequest(ctx, spec, bodyPath)
	if err != nil {
		return receipt, err
	}

	receipt.Created = true
	receipt.URL = crURL
	_ = writeJSONFile(filepath.Join(m.ArtifactsDir, "pr-receipt.json"), receipt)
	return receipt, nil
}

func writeJSONFile(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}
