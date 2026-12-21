package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/aci"
	"github.com/1055373165/Agent-Runtime/internal/contexteng"
	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/gitops"
	"github.com/1055373165/Agent-Runtime/internal/policy"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
	"github.com/1055373165/Agent-Runtime/internal/store"
	"github.com/1055373165/Agent-Runtime/internal/verify"
)

type Config struct {
	WorkspaceRoot  string
	Model          string
	Models         domain.ModelProfile
	Provider       provider.Client
	PolicyEngine   *policy.Engine
	DisablePolicy  bool
	VerifyChecks   []verify.CheckSpec
	UIVerifyScript string
	UIVerifyURL    string
	Gate           sandbox.PermissionGate
	Hooks          *sandbox.HookRunner
	Budget         contexteng.Budget
	Guardrails     GuardrailsConfig
	DisableGitOps  bool
	DisableReview  bool
	StreamHandler  provider.StreamHandler
	OnEvent        func(kind string, detail string)
}

type Engine struct {
	cfg Config
}

func NewEngine(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.WorkspaceRoot) == "" {
		return nil, errors.New("workspace root is required")
	}
	if cfg.Provider == nil {
		return nil, errors.New("provider client is required")
	}
	if cfg.Models.Primary == "" {
		cfg.Models.Primary = strings.TrimSpace(cfg.Model)
	}
	if cfg.Models.Primary == "" {
		return nil, errors.New("model is required")
	}
	cfg.Model = cfg.Models.Primary
	if cfg.Gate == nil {
		cfg.Gate = sandbox.DefaultPolicyGate(true)
	}
	if cfg.Budget.MaxContextTokens <= 0 {
		cfg.Budget = contexteng.DefaultBudget()
	}
	if cfg.Guardrails.MaxSteps <= 0 {
		cfg.Guardrails = DefaultGuardrailsConfig()
	}
	if !cfg.DisablePolicy && cfg.PolicyEngine == nil {
		if _, err := os.Stat(filepath.Join(cfg.WorkspaceRoot, "go.mod")); err == nil {
			cfg.PolicyEngine = policy.DefaultEngine()
		}
	}
	if cfg.VerifyChecks == nil {
		if _, err := os.Stat(filepath.Join(cfg.WorkspaceRoot, "go.mod")); err == nil {
			cfg.VerifyChecks = verify.DefaultGoChecks()
		}
	}
	return &Engine{cfg: cfg}, nil
}

func (e *Engine) Run(ctx context.Context, runID string, goal domain.GoalInput) (domain.Checkpoint, error) {
	if strings.TrimSpace(goal.Goal) == "" {
		return domain.Checkpoint{}, errors.New("goal is required")
	}
	goal.Workspace = e.cfg.WorkspaceRoot

	runStore, err := store.Open(e.cfg.WorkspaceRoot, runID)
	if err != nil {
		return domain.Checkpoint{}, err
	}

	cp := domain.Checkpoint{
		RunID: runID,
		Goal:  goal,
		Phase: domain.PhaseIntake,
	}
	if err := runStore.SaveCheckpoint(cp); err != nil {
		return cp, err
	}
	_ = runStore.AppendEvent("run_started", cp.Step, goal)

	return e.execute(ctx, runStore, cp)
}

func (e *Engine) Resume(ctx context.Context, runID string) (domain.Checkpoint, error) {
	runStore, err := store.Open(e.cfg.WorkspaceRoot, runID)
	if err != nil {
		return domain.Checkpoint{}, err
	}
	cp, err := runStore.LoadCheckpoint()
	if err != nil {
		return domain.Checkpoint{}, fmt.Errorf("load checkpoint for resume: %w", err)
	}
	if cp.Phase == domain.PhaseCompleted {
		return cp, nil
	}
	_ = runStore.AppendEvent("run_resumed", cp.Step, map[string]any{"phase": cp.Phase})
	return e.execute(ctx, runStore, cp)
}

func (e *Engine) execute(ctx context.Context, runStore *store.RunStore, cp domain.Checkpoint) (domain.Checkpoint, error) {
	runner, err := sandbox.NewRunner(e.cfg.WorkspaceRoot)
	if err != nil {
		return e.failRun(runStore, cp, err)
	}

	loader := contexteng.NewLoader(e.cfg.WorkspaceRoot)
	systemPrefix, err := loader.BuildSystemPrefix()
	if err != nil {
		return e.failRun(runStore, cp, err)
	}

	hooks := e.cfg.Hooks
	if hooks == nil {
		loadedHooks, hookErr := sandbox.LoadHookRunner(runner, e.cfg.WorkspaceRoot)
		if hookErr != nil {
			return e.failRun(runStore, cp, hookErr)
		}
		hooks = loadedHooks
	}

	offloadHook := func(res domain.ToolResult) domain.ToolResult {
		return contexteng.OffloadToolResult(res, e.cfg.Budget.OffloadBytesThreshold, runStore.WriteOffload)
	}
	registry := aci.NewRegistry(aci.ToolContext{
		WorkspaceRoot: e.cfg.WorkspaceRoot,
		Runner:        runner,
		Gate:          e.cfg.Gate,
		Hooks:         hooks,
	}, offloadHook)
	if err := aci.RegisterBuiltinTools(registry); err != nil {
		return e.failRun(runStore, cp, err)
	}

	gitMgr := gitops.NewManager(runner)
	useGit := !e.cfg.DisableGitOps && gitMgr.IsRepo(ctx)
	if useGit && cp.Branch == "" {
		branchName := "feat/agentrt-" + cp.RunID
		branch, branchErr := gitMgr.EnsureFeatureBranch(ctx, branchName)
		if branchErr != nil {
			return e.failRun(runStore, cp, branchErr)
		}
		cp.Branch = branch
		_ = runStore.SaveCheckpoint(cp)
		e.emit("git_branch", branch)
	}

	var ledger domain.FeatureLedger
	if cp.Phase == domain.PhaseIntake || cp.Phase == domain.PhaseInitializing {
		cp.Phase = domain.PhaseInitializing
		_ = runStore.SaveCheckpoint(cp)
		e.emit("phase", string(cp.Phase))

		initLedger, usage, initErr := RunInitializer(
			ctx,
			e.cfg.Provider,
			e.cfg.Model,
			systemPrefix,
			cp.Goal,
			runStore,
			e.cfg.StreamHandler,
		)
		cp.CumulativeUsage.Add(usage)
		if initErr != nil {
			return e.failRun(runStore, cp, initErr)
		}
		ledger = initLedger
		cp.Phase = domain.PhaseDeveloping
		_ = runStore.AppendEvent("initialized", cp.Step, ledger)
		if err := runStore.SaveCheckpoint(cp); err != nil {
			return e.failRun(runStore, cp, err)
		}
	} else {
		loaded, loadErr := runStore.LoadLedger()
		if loadErr != nil {
			return e.failRun(runStore, cp, fmt.Errorf("load feature ledger: %w", loadErr))
		}
		ledger = loaded
	}

	verifyFactory := verify.NewFactory(runner, e.cfg.VerifyChecks)
	verifyFactory.UIVerifyScript = e.cfg.UIVerifyScript
	verifyFactory.UIVerifyURL = e.cfg.UIVerifyURL
	verifyFactory.ArtifactsDir = filepath.Join(runStore.RunDir(), "artifacts")

	guard := NewGuardrails(e.cfg.Guardrails)

	for {
		active := ledger.NextPending()
		if active == nil {
			break
		}

		cp.ActiveFeatureID = active.ID
		cp.Phase = domain.PhaseDeveloping
		e.emit("feature_start", fmt.Sprintf("%s: %s", active.ID, active.Title))

		if len(cp.Messages) == 0 {
			l1Text := loader.BuildL1StateBlock(cp.Goal, ledger.ArchitectureSpec, active, cp.CompactionSummary)
			l1Text += "\nImplement this feature cleanly using the available tools. When implementation and local verification are complete, reply with a concise summary without tool calls to trigger Policy, Verification, and Zero-Bias Code Review."
			cp.Messages = []domain.Message{
				{
					Role:      domain.RoleUser,
					Text:      l1Text,
					Timestamp: time.Now().UTC(),
				},
			}
			if err := runStore.SaveCheckpoint(cp); err != nil {
				return e.failRun(runStore, cp, err)
			}
		}

		for {
			if err := guard.CheckBudget(cp.Step, cp.CumulativeUsage); err != nil {
				return e.failRun(runStore, cp, err)
			}

			workingMsgs, compactedCount := contexteng.MicroCompact(cp.Messages, e.cfg.Budget.KeepRecentMessages)
			if compactedCount > 0 {
				_ = runStore.AppendEvent("micro_compacted", cp.Step, map[string]any{"count": compactedCount})
			}
			if contexteng.NeedsSummarization(systemPrefix, workingMsgs, e.cfg.Budget) {
				digest := contexteng.BuildFallbackSummary(workingMsgs, e.cfg.Budget.KeepRecentMessages)
				trimmed, mergedSummary := contexteng.CompactWithSummary(workingMsgs, e.cfg.Budget.KeepRecentMessages, cp.CompactionSummary, digest)
				cp.CompactionSummary = mergedSummary
				l1Refreshed := loader.BuildL1StateBlock(cp.Goal, ledger.ArchitectureSpec, active, cp.CompactionSummary)
				workingMsgs = append([]domain.Message{{
					Role:      domain.RoleUser,
					Text:      l1Refreshed,
					Timestamp: time.Now().UTC(),
				}}, trimmed...)
				cp.Messages = workingMsgs
				_ = runStore.AppendEvent("context_summarized", cp.Step, map[string]any{"remaining_messages": len(workingMsgs)})
			}

			resp, callErr := e.cfg.Provider.Stream(ctx, provider.Request{
				Model:         e.cfg.Model,
				SystemPrompt:  systemPrefix,
				Tools:         registry.Schemas(),
				Messages:      workingMsgs,
				MaxTokens:     4096,
				EnableCaching: true,
			}, e.cfg.StreamHandler)
			if callErr != nil {
				return e.failRun(runStore, cp, fmt.Errorf("builder llm step %d: %w", cp.Step, callErr))
			}

			cp.Step++
			cp.CumulativeUsage.Add(resp.Usage)
			cp.Messages = append(cp.Messages, resp.Message)
			_ = runStore.AppendEvent("llm_turn", cp.Step, map[string]any{
				"stop_reason": resp.StopReason,
				"tool_calls":  len(resp.Message.ToolCalls),
				"usage":       resp.Usage,
				"latency_ms":  resp.LatencyMS,
			})
			if err := runStore.SaveCheckpoint(cp); err != nil {
				return e.failRun(runStore, cp, err)
			}

			if len(resp.Message.ToolCalls) > 0 {
				results := registry.ExecuteBatch(ctx, resp.Message.ToolCalls)
				cp.Messages = append(cp.Messages, domain.Message{
					Role:        domain.RoleTool,
					ToolResults: results,
					Timestamp:   time.Now().UTC(),
				})
				_ = runStore.AppendEvent("tool_batch", cp.Step, results)

				if looped, nudge := guard.RecordToolCalls(resp.Message.ToolCalls); looped {
					cp.Messages = append(cp.Messages, domain.Message{
						Role:      domain.RoleUser,
						Text:      nudge,
						Timestamp: time.Now().UTC(),
					})
					_ = runStore.AppendEvent("doom_loop_nudge", cp.Step, nudge)
				}

				if err := runStore.SaveCheckpoint(cp); err != nil {
					return e.failRun(runStore, cp, err)
				}
				continue
			}

			cp.Phase = domain.PhaseVerifying
			_ = runStore.SaveCheckpoint(cp)
			e.emit("phase", string(cp.Phase))

			if hooks != nil && hooks.HasRules() {
				if _, stopErr := hooks.Fire(ctx, sandbox.HookInput{
					Event:    domain.HookStop,
					ToolName: "stop",
					Target:   active.ID,
				}); stopErr != nil {
					cp.Messages = append(cp.Messages, domain.Message{
						Role:      domain.RoleUser,
						Text:      fmt.Sprintf("STOP HOOK BLOCKED COMPLETION: %v\nResolve this deterministic hook failure before finishing.", stopErr),
						Timestamp: time.Now().UTC(),
					})
					cp.Phase = domain.PhaseDeveloping
					_ = runStore.SaveCheckpoint(cp)
					e.emit("stop_hook_blocked", stopErr.Error())
					continue
				}
			}

			policyReport := domain.PolicyReport{Passed: true, CheckedAt: time.Now().UTC()}
			if !e.cfg.DisablePolicy && e.cfg.PolicyEngine != nil {
				report, polErr := e.cfg.PolicyEngine.Check(e.cfg.WorkspaceRoot)
				if polErr != nil {
					return e.failRun(runStore, cp, fmt.Errorf("policy engine error: %w", polErr))
				}
				policyReport = report
				if raw, mErr := json.MarshalIndent(policyReport, "", "  "); mErr == nil {
					_, _ = runStore.WriteArtifact(fmt.Sprintf("policy-%s-step-%d.json", active.ID, cp.Step), raw)
				}
				_ = runStore.AppendEvent("policy_check", cp.Step, policyReport)
			}

			bundle, verErr := verifyFactory.Run(ctx, cp.RunID, active.ID)
			if verErr != nil {
				return e.failRun(runStore, cp, fmt.Errorf("verification factory error: %w", verErr))
			}
			if raw, mErr := json.MarshalIndent(bundle, "", "  "); mErr == nil {
				_, _ = runStore.WriteArtifact(fmt.Sprintf("verify-%s-step-%d.json", active.ID, cp.Step), raw)
			}
			_ = runStore.AppendEvent("verification", cp.Step, bundle)

			if !policyReport.Passed || !bundle.Passed {
				feedback := formatGateFailureFeedback(policyReport, bundle)
				cp.Messages = append(cp.Messages, domain.Message{
					Role:      domain.RoleUser,
					Text:      feedback,
					Timestamp: time.Now().UTC(),
				})
				cp.Phase = domain.PhaseDeveloping
				_ = runStore.SaveCheckpoint(cp)
				e.emit("gate_rejected", fmt.Sprintf("feature %s failed policy/verification; retrying", active.ID))
				continue
			}

			if !e.cfg.DisableReview {
				cp.Phase = domain.PhaseReviewing
				_ = runStore.SaveCheckpoint(cp)
				e.emit("phase", string(cp.Phase))

				diffText := "(non-git workspace)"
				if useGit {
					if d, dErr := gitMgr.ReviewDiff(ctx, 32*1024); dErr == nil {
						diffText = d
					}
				}

				verdict, revUsage, revErr := RunZeroBiasReview(ctx, e.cfg.Provider, e.cfg.Models.ReviewerModel(), ReviewInput{
					Goal:         cp.Goal,
					ArchSpec:     ledger.ArchitectureSpec,
					Feature:      *active,
					Diff:         diffText,
					PolicyReport: policyReport,
					Verification: bundle,
				})
				cp.CumulativeUsage.Add(revUsage)
				if revErr != nil {
					return e.failRun(runStore, cp, revErr)
				}
				if raw, mErr := json.MarshalIndent(verdict, "", "  "); mErr == nil {
					_, _ = runStore.WriteArtifact(fmt.Sprintf("review-%s-step-%d.json", active.ID, cp.Step), raw)
				}
				_ = runStore.AppendEvent("zero_bias_review", cp.Step, verdict)

				if !verdict.Approved {
					feedback := formatReviewRejection(verdict)
					cp.Messages = append(cp.Messages, domain.Message{
						Role:      domain.RoleUser,
						Text:      feedback,
						Timestamp: time.Now().UTC(),
					})
					cp.Phase = domain.PhaseDeveloping
					_ = runStore.SaveCheckpoint(cp)
					e.emit("review_rejected", verdict.Summary)
					continue
				}
			}

			commitSHA := ""
			if useGit {
				sha, commitErr := gitMgr.AtomicCommit(ctx, fmt.Sprintf("feat(%s): %s", active.ID, active.Title))
				if commitErr != nil {
					return e.failRun(runStore, cp, commitErr)
				}
				commitSHA = sha
				e.emit("git_commit", commitSHA)
			}

			if err := ledger.MarkPassed(active.ID, commitSHA); err != nil {
				return e.failRun(runStore, cp, err)
			}
			if err := runStore.SaveLedger(ledger); err != nil {
				return e.failRun(runStore, cp, err)
			}

			cp.Messages = nil
			cp.CompactionSummary = ""
			_ = runStore.AppendEvent("feature_passed", cp.Step, map[string]any{
				"feature_id": active.ID,
				"commit_sha": commitSHA,
			})
			if err := runStore.SaveCheckpoint(cp); err != nil {
				return e.failRun(runStore, cp, err)
			}
			e.emit("feature_passed", fmt.Sprintf("%s committed (%s)", active.ID, commitSHA))
			break
		}
	}

	cp.Phase = domain.PhaseCompleted
	cp.ActiveFeatureID = ""
	cp.LastError = ""
	_ = runStore.AppendEvent("run_completed", cp.Step, cp.CumulativeUsage)
	if err := runStore.SaveCheckpoint(cp); err != nil {
		return cp, err
	}
	e.emit("phase", string(cp.Phase))
	return cp, nil
}

func (e *Engine) failRun(runStore *store.RunStore, cp domain.Checkpoint, err error) (domain.Checkpoint, error) {
	cp.Phase = domain.PhaseFailed
	cp.LastError = err.Error()
	_ = runStore.AppendEvent("run_failed", cp.Step, cp.LastError)
	_ = runStore.SaveCheckpoint(cp)
	e.emit("run_failed", cp.LastError)
	return cp, err
}

func (e *Engine) emit(kind string, detail string) {
	if e.cfg.OnEvent != nil {
		e.cfg.OnEvent(kind, detail)
	}
}

func formatGateFailureFeedback(policyReport domain.PolicyReport, bundle domain.VerificationBundle) string {
	var b strings.Builder
	b.WriteString("AUTOMATED GATE REJECTED YOUR CHANGES. Fix every root cause below and re-submit:\n\n")
	if !policyReport.Passed {
		b.WriteString("### Policy-as-Code Violations\n")
		for _, v := range policyReport.Violations {
			fmt.Fprintf(&b, "- [%s] %s:%d: %s | Remediation: %s\n", v.Rule, v.File, v.Line, v.Message, v.Remediation)
		}
		b.WriteString("\n")
	}
	if !bundle.Passed {
		b.WriteString("### Verification Failures\n")
		for _, c := range bundle.Checks {
			if !c.Passed {
				fmt.Fprintf(&b, "- [%s/%s] FAILED (%dms):\n%s\n", c.Kind, c.Name, c.DurationMS, c.Summary)
			}
		}
	}
	return b.String()
}

func formatReviewRejection(verdict domain.ReviewVerdict) string {
	var b strings.Builder
	b.WriteString("ZERO-BIAS INDEPENDENT REVIEWER REJECTED YOUR CHANGES.\n")
	fmt.Fprintf(&b, "Summary: %s\n", verdict.Summary)
	if len(verdict.Issues) > 0 {
		b.WriteString("Required fixes:\n")
		for _, issue := range verdict.Issues {
			fmt.Fprintf(&b, "- %s\n", issue)
		}
	}
	return b.String()
}
