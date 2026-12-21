package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/sandbox"
)

type CheckSpec struct {
	Name    string
	Kind    string
	Command string
	Timeout time.Duration
}

type Factory struct {
	Runner         *sandbox.Runner
	Checks         []CheckSpec
	UIVerifyScript string
	UIVerifyURL    string
	ArtifactsDir   string
}

func DefaultGoChecks() []CheckSpec {
	return []CheckSpec{
		{
			Name:    "go-vet",
			Kind:    "static",
			Command: "go vet ./...",
			Timeout: 60 * time.Second,
		},
		{
			Name:    "go-test-race",
			Kind:    "unit",
			Command: "go test -race -count=1 ./...",
			Timeout: 180 * time.Second,
		},
	}
}

func ParseCheckCommands(commands []string) []CheckSpec {
	out := make([]CheckSpec, 0, len(commands))
	for i, raw := range commands {
		cmd := strings.TrimSpace(raw)
		if cmd == "" {
			continue
		}
		out = append(out, CheckSpec{
			Name:    fmt.Sprintf("custom-check-%d", i+1),
			Kind:    "custom",
			Command: cmd,
			Timeout: 180 * time.Second,
		})
	}
	return out
}

func NewFactory(runner *sandbox.Runner, checks []CheckSpec) *Factory {
	return &Factory{
		Runner: runner,
		Checks: checks,
	}
}

func (f *Factory) Run(ctx context.Context, runID string, featureID string) (domain.VerificationBundle, error) {
	bundle := domain.VerificationBundle{
		RunID:       runID,
		FeatureID:   featureID,
		Passed:      true,
		GeneratedAt: time.Now().UTC(),
		Checks:      make([]domain.VerificationCheck, 0, len(f.Checks)+1),
	}

	for _, spec := range f.Checks {
		timeout := spec.Timeout
		if timeout <= 0 {
			timeout = 90 * time.Second
		}
		res, err := f.Runner.RunShell(ctx, spec.Command, timeout, false)
		check := domain.VerificationCheck{
			Name:       spec.Name,
			Kind:       spec.Kind,
			DurationMS: res.DurationMS,
		}
		if err != nil {
			check.Passed = false
			check.Summary = fmt.Sprintf("execution error: %v", err)
			bundle.Passed = false
		} else if res.ExitCode != 0 || res.TimedOut {
			check.Passed = false
			check.Summary = summarizeFailure(res)
			bundle.Passed = false
		} else {
			check.Passed = true
			check.Summary = summarizeSuccess(res)
		}
		bundle.Checks = append(bundle.Checks, check)
	}

	if strings.TrimSpace(f.UIVerifyURL) != "" && strings.TrimSpace(f.UIVerifyScript) != "" {
		uiCheck := f.runUIVerification(ctx, featureID)
		if !uiCheck.Passed {
			bundle.Passed = false
		}
		bundle.Checks = append(bundle.Checks, uiCheck)
	}

	return bundle, nil
}

func (f *Factory) runUIVerification(ctx context.Context, featureID string) domain.VerificationCheck {
	outDir := f.ArtifactsDir
	if outDir == "" {
		outDir = filepath.Join(f.Runner.WorkspaceRoot, ".anvil", "ui-artifacts", featureID)
	}
	_ = os.MkdirAll(outDir, 0o755)

	res, err := f.Runner.RunCommand(ctx, sandbox.ExecRequest{
		Command:      "node",
		Args:         []string{f.UIVerifyScript, "--url", f.UIVerifyURL, "--out-dir", outDir},
		WorkDir:      f.Runner.WorkspaceRoot,
		Timeout:      120 * time.Second,
		AllowNetwork: true,
	})
	if err != nil {
		return domain.VerificationCheck{
			Name:    "playwright-ui",
			Kind:    "ui",
			Passed:  false,
			Summary: fmt.Sprintf("failed to launch UI verification CLI: %v", err),
		}
	}

	var parsed domain.VerificationCheck
	if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &parsed); jsonErr == nil && parsed.Name != "" {
		if res.ExitCode != 0 {
			parsed.Passed = false
		}
		return parsed
	}

	return domain.VerificationCheck{
		Name:       "playwright-ui",
		Kind:       "ui",
		Passed:     res.ExitCode == 0,
		DurationMS: res.DurationMS,
		Summary:    summarizeFailure(res),
	}
}

func summarizeFailure(res sandbox.ExecResult) string {
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	if combined == "" {
		return fmt.Sprintf("command exited with code %d (timed_out=%v)", res.ExitCode, res.TimedOut)
	}
	if len(combined) > 2000 {
		combined = "...\n" + combined[len(combined)-2000:]
	}
	return fmt.Sprintf("exit_code=%d timed_out=%v\n%s", res.ExitCode, res.TimedOut, combined)
}

func summarizeSuccess(res sandbox.ExecResult) string {
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		return "passed"
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	joined := strings.Join(lines, "\n")
	if len(joined) > 600 {
		joined = joined[len(joined)-600:]
	}
	return joined
}
