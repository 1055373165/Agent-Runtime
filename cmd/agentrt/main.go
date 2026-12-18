package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/harness"
	"github.com/1055373165/Agent-Runtime/internal/policy"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/store"
)

const runtimeVersion = "0.1.0-phase1"

type attachmentFlags []domain.Attachment

func (a *attachmentFlags) String() string {
	return fmt.Sprintf("%d attachment(s)", len(*a))
}

func (a *attachmentFlags) Set(val string) error {
	parts := strings.SplitN(val, ":", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return fmt.Errorf("attachment must be formatted as kind:location (e.g. image:./mock.png or log:./err.log)")
	}
	*a = append(*a, domain.Attachment{
		Kind:     strings.TrimSpace(parts[0]),
		Location: strings.TrimSpace(parts[1]),
	})
	return nil
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "policy":
		err = runPolicyCommand(os.Args[2:])
	case "run":
		err = runAgentCommand(os.Args[2:])
	case "inspect":
		err = runInspectCommand(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("agentrt %s\n", runtimeVersion)
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("Agent-Runtime (agentrt) — Production Autonomous Software Engineering Runtime")
	fmt.Println("")
	fmt.Println("Usage:")
	fmt.Println("  agentrt policy check --root <dir> [--json]")
	fmt.Println("  agentrt run --goal <text> [--workspace .] [--provider anthropic|openai] [--model <id>] [--resume <run-id>]")
	fmt.Println("  agentrt inspect --run <run-id> [--workspace .]")
	fmt.Println("  agentrt version")
}

func runPolicyCommand(args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: agentrt policy check --root <dir> [--json]")
	}

	fs := flag.NewFlagSet("policy check", flag.ContinueOnError)
	root := fs.String("root", ".", "repository root directory")
	asJSON := fs.Bool("json", false, "output policy report as JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	absRoot, err := filepath.Abs(*root)
	if err != nil {
		return err
	}

	report, err := policy.DefaultEngine().Check(absRoot)
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else if report.Passed {
		fmt.Printf("POLICY PASS: checked %d file(s), 0 violations.\n", report.FilesCount)
	} else {
		fmt.Printf("POLICY FAIL: checked %d file(s), %d violation(s):\n", report.FilesCount, len(report.Violations))
		for _, v := range report.Violations {
			fmt.Printf("  - [%s] %s:%d: %s\n    Remediation: %s\n", v.Rule, v.File, v.Line, v.Message, v.Remediation)
		}
	}

	if !report.Passed {
		return fmt.Errorf("policy check failed with %d violation(s)", len(report.Violations))
	}
	return nil
}

func runAgentCommand(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	goalText := fs.String("goal", "", "goal description for autonomous execution")
	workspace := fs.String("workspace", ".", "target workspace directory")
	providerName := fs.String("provider", "anthropic", "LLM protocol adapter: anthropic | openai")
	model := fs.String("model", "", "model identifier (defaults per provider)")
	baseURL := fs.String("base-url", "", "optional custom API base URL")
	apiKeyEnv := fs.String("api-key-env", "", "optional custom environment variable holding API key")
	runID := fs.String("run-id", "", "optional run ID (auto-generated if omitted)")
	resumeID := fs.String("resume", "", "resume an existing run ID from checkpoint")
	uiURL := fs.String("ui-url", "", "optional live URL for Playwright UI verification CLI")
	uiScript := fs.String("ui-script", "tools/verify-ui/verify-ui.mjs", "path to UI verification CLI script")
	maxSteps := fs.Int("max-steps", 40, "maximum builder steps before guardrail stop")
	maxTokens := fs.Int("max-tokens", 400000, "maximum cumulative token budget")
	noPolicy := fs.Bool("no-policy", false, "disable Policy-as-Code gate")
	noGit := fs.Bool("no-git", false, "disable GitOps feature branch and atomic commits")
	noReview := fs.Bool("no-review", false, "disable Zero-Bias Independent Code Review")
	var attachments attachmentFlags
	fs.Var(&attachments, "attach", "multimodal context attachment formatted as kind:location (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *resumeID == "" && strings.TrimSpace(*goalText) == "" {
		return errors.New("either --goal or --resume is required")
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}

	client, resolvedModel, err := buildProviderClient(*providerName, *model, *baseURL, *apiKeyEnv)
	if err != nil {
		return err
	}

	cfg := harness.Config{
		WorkspaceRoot: absWorkspace,
		Model:         resolvedModel,
		Provider:      client,
		DisablePolicy: *noPolicy,
		DisableGitOps: *noGit,
		DisableReview: *noReview,
		Guardrails: harness.GuardrailsConfig{
			MaxSteps:          *maxSteps,
			MaxTotalTokens:    *maxTokens,
			DoomLoopWindow:    8,
			DoomLoopThreshold: 3,
		},
		StreamHandler: func(ev provider.StreamEvent) {
			if ev.TextDelta != "" {
				fmt.Print(ev.TextDelta)
			}
		},
		OnEvent: func(kind string, detail string) {
			fmt.Fprintf(os.Stderr, "\n[agentrt:%s] %s\n", kind, detail)
		},
	}

	if strings.TrimSpace(*uiURL) != "" {
		cfg.UIVerifyURL = strings.TrimSpace(*uiURL)
		cfg.UIVerifyScript = *uiScript
	}

	engine, err := harness.NewEngine(cfg)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var cp domain.Checkpoint
	if *resumeID != "" {
		cp, err = engine.Resume(ctx, *resumeID)
	} else {
		id := *runID
		if id == "" {
			id = time.Now().UTC().Format("20060102-150405")
		}
		cp, err = engine.Run(ctx, id, domain.GoalInput{
			Goal:        *goalText,
			Workspace:   absWorkspace,
			Attachments: attachments,
		})
	}

	fmt.Fprintf(os.Stderr, "\nRun %s finished: phase=%s steps=%d tokens_in=%d tokens_out=%d cache_read=%d\n",
		cp.RunID,
		cp.Phase,
		cp.Step,
		cp.CumulativeUsage.InputTokens,
		cp.CumulativeUsage.OutputTokens,
		cp.CumulativeUsage.CacheReadTokens,
	)
	return err
}

func runInspectCommand(args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	runID := fs.String("run", "", "run ID to inspect")
	workspace := fs.String("workspace", ".", "workspace directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*runID) == "" {
		return errors.New("--run is required")
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	rs, err := store.Open(absWorkspace, *runID)
	if err != nil {
		return err
	}
	cp, err := rs.LoadCheckpoint()
	if err != nil {
		return err
	}
	ledger, ledgerErr := rs.LoadLedger()

	fmt.Printf("Run ID:     %s\n", cp.RunID)
	fmt.Printf("Phase:      %s\n", cp.Phase)
	fmt.Printf("Branch:     %s\n", cp.Branch)
	fmt.Printf("Steps:      %d\n", cp.Step)
	fmt.Printf("Tokens:     in=%d out=%d cache_read=%d cache_write=%d\n",
		cp.CumulativeUsage.InputTokens,
		cp.CumulativeUsage.OutputTokens,
		cp.CumulativeUsage.CacheReadTokens,
		cp.CumulativeUsage.CacheWriteTokens,
	)
	if cp.LastError != "" {
		fmt.Printf("Last Error: %s\n", cp.LastError)
	}
	if ledgerErr == nil {
		fmt.Printf("Features (%d):\n", len(ledger.Features))
		for _, f := range ledger.Features {
			mark := "[ ]"
			if f.Passes {
				mark = "[x]"
			}
			fmt.Printf("  %s %s: %s", mark, f.ID, f.Title)
			if f.CommitSHA != "" {
				fmt.Printf(" (commit %s)", f.CommitSHA)
			}
			fmt.Println("")
		}
	}
	return nil
}

func buildProviderClient(name string, model string, baseURL string, apiKeyEnv string) (provider.Client, string, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "anthropic":
		envVar := apiKeyEnv
		if envVar == "" {
			envVar = "ANTHROPIC_API_KEY"
		}
		key := os.Getenv(envVar)
		if key == "" {
			return nil, "", fmt.Errorf("missing API key in environment variable %s", envVar)
		}
		if model == "" {
			model = "claude-sonnet-4-20250514"
		}
		return provider.NewAnthropicClient(provider.AnthropicConfig{
			APIKey:  key,
			BaseURL: baseURL,
		}), model, nil
	case "openai":
		envVar := apiKeyEnv
		if envVar == "" {
			envVar = "OPENAI_API_KEY"
		}
		key := os.Getenv(envVar)
		if key == "" {
			return nil, "", fmt.Errorf("missing API key in environment variable %s", envVar)
		}
		if model == "" {
			model = "gpt-4.1"
		}
		return provider.NewOpenAIClient(provider.OpenAIConfig{
			APIKey:  key,
			BaseURL: baseURL,
		}), model, nil
	default:
		return nil, "", fmt.Errorf("unsupported provider %q (supported: anthropic, openai)", name)
	}
}
