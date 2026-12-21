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

	"github.com/1055373165/Agent-Runtime/internal/delivery"
	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/evals"
	"github.com/1055373165/Agent-Runtime/internal/policy"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
	"github.com/1055373165/Agent-Runtime/internal/store"
	"github.com/1055373165/Agent-Runtime/internal/tui"
	"github.com/1055373165/Agent-Runtime/internal/verify"
)

func runDeliverCommand(args []string) error {
	fs := flag.NewFlagSet("deliver", flag.ContinueOnError)
	workspace := fs.String("workspace", ".", "target git workspace directory")
	baseBranch := fs.String("base", "main", "base branch for change request")
	headBranch := fs.String("head", "", "head branch (auto-detected if empty)")
	remoteName := fs.String("remote", "origin", "git remote name for push and repo detection")
	forgeKind := fs.String("forge", "generic", "SCM forge adapter: generic | gitlab | gitea | github | webhook")
	forgeURL := fs.String("forge-url", "", "custom forge API base URL or webhook endpoint")
	forgeRepo := fs.String("forge-repo", "", "repository slug or project path (auto-detected from git remote if empty)")
	forgeTokenEnv := fs.String("forge-token-env", "", "environment variable holding forge API token")
	title := fs.String("title", "", "change request title")
	summary := fs.String("summary", "", "change request summary")
	draft := fs.Bool("draft", false, "create change request as draft")
	dryRun := fs.Bool("dry-run", true, "write delivery artifacts locally without pushing or calling forge API")
	canaryURL := fs.String("canary-url", "", "optional live canary/staging URL for post-deploy probes")
	canaryPath := fs.String("canary-path", "/health", "canary probe path")
	canaryRounds := fs.Int("canary-rounds", 2, "consecutive canary verification rounds")
	rollbackCmd := fs.String("rollback-cmd", "", "optional shell command triggered automatically if canary verification fails")
	noPolicy := fs.Bool("no-policy", false, "skip Policy-as-Code check")
	noVerify := fs.Bool("no-verify", false, "skip automated verification checks")
	asJSON := fs.Bool("json", false, "emit delivery receipt as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	runner, err := sandbox.NewRunner(absWorkspace)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var policyPtr *domain.PolicyReport
	if !*noPolicy {
		if _, statErr := os.Stat(filepath.Join(absWorkspace, "go.mod")); statErr == nil {
			rep, polErr := policy.DefaultEngine().Check(absWorkspace)
			if polErr != nil {
				return polErr
			}
			policyPtr = &rep
			if !rep.Passed {
				return fmt.Errorf("delivery blocked: policy check failed with %d violation(s)", len(rep.Violations))
			}
		}
	}

	var verifyPtr *domain.VerificationBundle
	if !*noVerify {
		if _, statErr := os.Stat(filepath.Join(absWorkspace, "go.mod")); statErr == nil {
			bundle, verErr := verify.NewFactory(runner, verify.DefaultGoChecks()).Run(ctx, "deliver", "pre-pr")
			if verErr != nil {
				return verErr
			}
			verifyPtr = &bundle
			if !bundle.Passed {
				return errors.New("delivery blocked: verification bundle failed")
			}
		}
	}

	var canaryPtr *domain.CanaryReport
	if strings.TrimSpace(*canaryURL) != "" {
		verifier := delivery.NewCanaryVerifier(runner)
		cRep, cErr := verifier.Verify(ctx, delivery.CanaryConfig{
			BaseURL:         *canaryURL,
			Rounds:          *canaryRounds,
			RollbackCommand: *rollbackCmd,
			Probes: []delivery.HTTPProbeSpec{
				{Name: "canary-health", Path: *canaryPath, ExpectedStatus: 200, MaxLatencyMS: 3000},
			},
		})
		if cErr != nil {
			return cErr
		}
		canaryPtr = &cRep
		if !cRep.Passed {
			return fmt.Errorf("canary verification failed against %s (rolled_back=%v)", *canaryURL, cRep.RolledBack)
		}
	}

	prMgr := delivery.NewPRManager(absWorkspace, runner, filepath.Join(absWorkspace, ".agentrt", "delivery"))
	prMgr.RemoteName = *remoteName

	resolvedRepo := strings.TrimSpace(*forgeRepo)
	if resolvedRepo == "" {
		resolvedRepo = prMgr.DetectRemoteRepoSlug(ctx)
	}
	tokenEnv := strings.TrimSpace(*forgeTokenEnv)
	if tokenEnv == "" {
		tokenEnv = defaultForgeTokenEnv(*forgeKind)
	}
	forgeToken := ""
	if tokenEnv != "" {
		forgeToken = os.Getenv(tokenEnv)
	}

	forgeAdapter, err := delivery.NewForgeAdapter(delivery.ForgeConfig{
		Kind:       *forgeKind,
		BaseURL:    *forgeURL,
		Repository: resolvedRepo,
		Token:      forgeToken,
	})
	if err != nil {
		return err
	}
	prMgr.Forge = forgeAdapter

	spec, err := prMgr.BuildSpec(ctx, delivery.PRInput{
		BaseBranch:   *baseBranch,
		HeadBranch:   *headBranch,
		Title:        *title,
		Summary:      *summary,
		PolicyReport: policyPtr,
		Verification: verifyPtr,
		Canary:       canaryPtr,
		Draft:        *draft,
	})
	if err != nil {
		return err
	}

	receipt, err := prMgr.CreatePR(ctx, spec, *dryRun)
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(receipt)
	}

	fmt.Printf("Change Request Delivery Ready: forge=%s base=%s head=%s dry_run=%v created=%v\n",
		receipt.Forge, receipt.BaseBranch, receipt.HeadBranch, receipt.DryRun, receipt.Created)
	fmt.Printf("Body Artifact: %s\n", receipt.BodyPath)
	if receipt.URL != "" {
		fmt.Printf("Change Request URL: %s\n", receipt.URL)
	}
	return nil
}

func defaultForgeTokenEnv(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "gitlab":
		return "GITLAB_TOKEN"
	case "gitea", "forgejo":
		return "GITEA_TOKEN"
	case "github":
		return "GITHUB_TOKEN"
	case "webhook":
		return "FORGE_WEBHOOK_TOKEN"
	default:
		return ""
	}
}

func runFuzzCommand(args []string) error {
	fs := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	mode := fs.String("mode", "http", "fuzzing mode: http | go")
	targetURL := fs.String("url", "", "base URL for HTTP release fuzzing")
	routesRaw := fs.String("routes", "/", "comma-separated routes for HTTP fuzzing")
	seed := fs.Int64("seed", 42, "deterministic PRNG seed")
	iterations := fs.Int("iterations", 40, "number of fuzz mutations")
	concurrency := fs.Int("concurrency", 4, "concurrent HTTP fuzz workers")
	workspace := fs.String("workspace", ".", "workspace directory for go fuzz mode")
	pkgPattern := fs.String("pkg", "./...", "Go package pattern for go fuzz mode")
	fuzzPattern := fs.String("fuzz", "Fuzz", "Go fuzz function regex")
	fuzzTime := fs.Duration("fuzztime", 10*time.Second, "duration for go test -fuzztime")
	asJSON := fs.Bool("json", false, "output fuzz report as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var report domain.FuzzReport
	var err error
	switch strings.ToLower(strings.TrimSpace(*mode)) {
	case "http":
		var routes []string
		for _, r := range strings.Split(*routesRaw, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				routes = append(routes, trimmed)
			}
		}
		report, err = evals.RunHTTPFuzz(ctx, evals.HTTPFuzzConfig{
			BaseURL:     *targetURL,
			Routes:      routes,
			Seed:        *seed,
			Iterations:  *iterations,
			Concurrency: *concurrency,
		})
	case "go":
		absWorkspace, absErr := filepath.Abs(*workspace)
		if absErr != nil {
			return absErr
		}
		runner, runErr := sandbox.NewRunner(absWorkspace)
		if runErr != nil {
			return runErr
		}
		report, err = evals.RunGoFuzz(ctx, runner, *pkgPattern, *fuzzPattern, *fuzzTime)
	default:
		return fmt.Errorf("unsupported fuzz mode %q (supported: http, go)", *mode)
	}
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else if report.Passed {
		fmt.Printf("FUZZ PASS: mode=%s seed=%d iterations=%d duration=%dms findings=0\n", report.Mode, report.Seed, report.Iterations, report.DurationMS)
	} else {
		fmt.Printf("FUZZ FAIL: mode=%s seed=%d findings=%d\n", report.Mode, report.Seed, len(report.Findings))
		for _, f := range report.Findings {
			fmt.Printf("  - iter=%d target=%s failure=%s\n    repro: %s\n", f.Iteration, f.Target, f.Failure, f.Repro)
		}
	}

	if !report.Passed {
		return fmt.Errorf("release fuzzing discovered %d finding(s)", len(report.Findings))
	}
	return nil
}

func runEvalCommand(args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	suitePath := fs.String("suite", "docs/eval-suite.json", "path to JSON eval scenarios file")
	workspace := fs.String("workspace", ".", "workspace directory")
	providerName := fs.String("provider", "", "optional LLM judge provider: anthropic | openai")
	model := fs.String("model", "", "optional LLM judge model")
	baseURL := fs.String("base-url", "", "optional custom API base URL")
	apiKeyEnv := fs.String("api-key-env", "", "optional custom API key environment variable")
	asJSON := fs.Bool("json", false, "output eval report as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	runner, err := sandbox.NewRunner(absWorkspace)
	if err != nil {
		return err
	}

	resolvedSuite := *suitePath
	if !filepath.IsAbs(resolvedSuite) {
		resolvedSuite = filepath.Join(absWorkspace, resolvedSuite)
	}
	scenarios, err := evals.LoadScenariosFromFile(resolvedSuite)
	if err != nil {
		return err
	}

	var judgeClient provider.Client
	var judgeModel string
	if strings.TrimSpace(*providerName) != "" {
		c, m, pErr := buildProviderClient(*providerName, *model, *baseURL, *apiKeyEnv)
		if pErr != nil {
			return pErr
		}
		judgeClient = c
		judgeModel = m
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	report, err := evals.RunBlindEval(ctx, evals.BlindEvalConfig{
		SuiteName:     filepath.Base(resolvedSuite),
		WorkspaceRoot: absWorkspace,
		Runner:        runner,
		Provider:      judgeClient,
		Model:         judgeModel,
		Scenarios:     scenarios,
	})
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		status := "PASS"
		if !report.Passed {
			status = "FAIL"
		}
		fmt.Printf("BLIND EVAL %s: %d/%d passed | mean_score=%.1f\n", status, report.PassCount, report.TotalCount, report.MeanScore)
		for _, o := range report.Outcomes {
			mark := "[FAIL]"
			if o.Passed {
				mark = "[PASS]"
			}
			fmt.Printf("  %s %s (%s): score=%d (%dms) - %s\n", mark, o.ScenarioID, o.ScenarioName, o.Score, o.DurationMS, o.Summary)
		}
	}

	if !report.Passed {
		return fmt.Errorf("blind eval suite failed (%d/%d passed)", report.PassCount, report.TotalCount)
	}
	return nil
}

func runTUICommand(args []string) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	runID := fs.String("run", "", "run ID to monitor")
	workspace := fs.String("workspace", ".", "workspace directory")
	interval := fs.Duration("interval", 1*time.Second, "refresh interval")
	once := fs.Bool("once", false, "render one snapshot and exit")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	maxEvents := fs.Int("max-events", 8, "maximum transcript events to display")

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

	opts := tui.RenderOptions{
		Color:          !*noColor,
		MaxEvents:      *maxEvents,
		StopOnTerminal: true,
	}

	if *once {
		frame, err := tui.RenderSnapshot(absWorkspace, *runID, opts)
		if err != nil {
			return err
		}
		fmt.Print(frame)
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return tui.Watch(ctx, absWorkspace, *runID, *interval, os.Stdout, opts)
}

func runRewindCommand(args []string) error {
	fs := flag.NewFlagSet("rewind", flag.ContinueOnError)
	runID := fs.String("run", "", "run ID to rewind")
	step := fs.Int("step", -1, "checkpoint step number to rewind to")
	listOnly := fs.Bool("list", false, "list available checkpoint step snapshots")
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

	if *listOnly || *step < 0 {
		steps, err := rs.ListStepSnapshots()
		if err != nil {
			return err
		}
		fmt.Printf("Run %s available step snapshots: %v\n", *runID, steps)
		if !*listOnly {
			return errors.New("specify --step <N> to rewind")
		}
		return nil
	}

	cp, err := rs.RewindToStep(*step)
	if err != nil {
		return err
	}
	fmt.Printf("Rewound run %s to step %d (phase=%s, messages=%d). Resume with: agentrt run --resume %s\n",
		cp.RunID, cp.Step, cp.Phase, len(cp.Messages), cp.RunID)
	return nil
}
