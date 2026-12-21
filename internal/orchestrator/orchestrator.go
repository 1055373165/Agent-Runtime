package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"anvil.dev/anvil/internal/contexteng"
	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/gitops"
	"anvil.dev/anvil/internal/harness"
	"anvil.dev/anvil/internal/memory"
	"anvil.dev/anvil/internal/policy"
	"anvil.dev/anvil/internal/provider"
	"anvil.dev/anvil/internal/sandbox"
	"anvil.dev/anvil/internal/store"
	"anvil.dev/anvil/internal/telemetry"
	"anvil.dev/anvil/internal/verify"
)

type Config struct {
	WorkspaceRoot  string
	Model          string
	Models         domain.ModelProfile
	Provider       provider.Client
	MaxConcurrency int
	EnableExplorer bool
	KeepWorktrees  bool
	PolicyEngine   *policy.Engine
	DisablePolicy  bool
	VerifyChecks   []verify.CheckSpec
	DisableReview  bool
	Gate           sandbox.PermissionGate
	Memory         memory.Backend
	MemoryBank     string
	AutoReflect    bool
	ScrubSecrets   bool
	Telemetry      *telemetry.Registry
	Budget         contexteng.Budget
	Guardrails     harness.GuardrailsConfig
	OnEvent        func(kind string, detail string)
}

type Orchestrator struct {
	cfg Config
}

func New(cfg Config) (*Orchestrator, error) {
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
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = 3
	}
	if cfg.Gate == nil {
		cfg.Gate = sandbox.DefaultPolicyGate(true)
	}
	if cfg.Budget.MaxContextTokens <= 0 {
		cfg.Budget = contexteng.DefaultBudget()
	}
	if cfg.Guardrails.MaxSteps <= 0 {
		cfg.Guardrails = harness.DefaultGuardrailsConfig()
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
	if cfg.Memory == nil {
		cfg.Memory = memory.NewLocalBackend(cfg.WorkspaceRoot, cfg.Provider, cfg.Models.FastModel())
	}
	if strings.TrimSpace(cfg.MemoryBank) == "" {
		cfg.MemoryBank = memory.DefaultBankID(cfg.WorkspaceRoot)
	}
	return &Orchestrator{cfg: cfg}, nil
}

func (o *Orchestrator) Run(ctx context.Context, runID string, goal domain.GoalInput) (domain.OrchestratorState, error) {
	if strings.TrimSpace(goal.Goal) == "" {
		return domain.OrchestratorState{}, errors.New("goal is required")
	}
	goal.Workspace = o.cfg.WorkspaceRoot

	runStore, err := store.Open(o.cfg.WorkspaceRoot, runID)
	if err != nil {
		return domain.OrchestratorState{}, err
	}
	bus, err := OpenArtifactBus(runStore.RunDir(), runID)
	if err != nil {
		return domain.OrchestratorState{}, err
	}

	state := domain.OrchestratorState{
		RunID: runID,
		Goal:  goal,
		Phase: domain.PhaseIntake,
	}
	_ = saveOrchestratorState(runStore, state)
	_ = runStore.AppendEvent("orchestrator_started", 0, goal)

	runner, err := sandbox.NewRunner(o.cfg.WorkspaceRoot)
	if err != nil {
		return o.fail(runStore, state, err)
	}
	gitMgr := gitops.NewManager(runner)
	if !gitMgr.IsRepo(ctx) {
		return o.fail(runStore, state, errors.New("bounded-context orchestrator requires a git repository for isolated worktree execution"))
	}

	integrationBranch, err := gitMgr.EnsureFeatureBranch(ctx, "feat/anvil-orch-"+runID)
	if err != nil {
		return o.fail(runStore, state, err)
	}
	state.IntegrationBranch = integrationBranch
	o.emit("integration_branch", integrationBranch)

	state.Phase = domain.PhaseInitializing
	_ = saveOrchestratorState(runStore, state)

	if o.cfg.EnableExplorer {
		o.emit("explorer_start", "running read-only codebase reconnaissance")
		digest, expUsage, expErr := RunExplorer(ctx, ExplorerConfig{
			WorkspaceRoot: o.cfg.WorkspaceRoot,
			Model:         o.cfg.Models.FastModel(),
			Provider:      o.cfg.Provider,
		}, goal)
		state.CumulativeUsage.Add(expUsage)
		if expErr != nil {
			return o.fail(runStore, state, expErr)
		}
		state.CodebaseDigest = digest
		_, _ = bus.Publish("explorer", domain.ArtifactCodebaseDigest, digest, nil)
		_ = runStore.AppendEvent("explorer_completed", 0, map[string]any{"usage": expUsage})
	}

	loader := contexteng.NewLoader(o.cfg.WorkspaceRoot)
	systemPrefix, err := loader.BuildSystemPrefix()
	if err != nil {
		return o.fail(runStore, state, err)
	}

	plan, planUsage, err := PlanSlices(ctx, o.cfg.Provider, o.cfg.Model, systemPrefix, goal, state.CodebaseDigest)
	state.CumulativeUsage.Add(planUsage)
	if err != nil {
		return o.fail(runStore, state, err)
	}
	state.Plan = plan
	state.Phase = domain.PhaseDeveloping

	if rawPlan, mErr := json.MarshalIndent(plan, "", "  "); mErr == nil {
		_, _ = runStore.WriteSpec("slice-plan.json", rawPlan)
	}
	_, _ = runStore.WriteSpec("architecture.md", []byte(plan.ArchitectureSpec+"\n"))
	_ = saveOrchestratorState(runStore, state)
	_ = runStore.AppendEvent("plan_validated", 0, plan)

	waves, err := ComputeWaves(plan.Slices)
	if err != nil {
		return o.fail(runStore, state, err)
	}

	verifyFactory := verify.NewFactory(runner, o.cfg.VerifyChecks)
	mergeCoord := &MergeCoordinator{
		RunID:         runID,
		WorkspaceRoot: o.cfg.WorkspaceRoot,
		GitMgr:        gitMgr,
		Provider:      o.cfg.Provider,
		Model:         o.cfg.Model,
		PolicyEngine:  o.cfg.PolicyEngine,
		DisablePolicy: o.cfg.DisablePolicy,
		VerifyFactory: verifyFactory,
		Bus:           bus,
	}

	sliceIndex := make(map[string]int, len(state.Plan.Slices))
	for i, s := range state.Plan.Slices {
		sliceIndex[s.ID] = i
	}

	var stateMu sync.Mutex
	var gitMetaMu sync.Mutex

	for waveIdx, waveIDs := range waves {
		o.emit("wave_start", fmt.Sprintf("wave %d/%d: slices=%v", waveIdx+1, len(waves), waveIDs))

		sem := make(chan struct{}, o.cfg.MaxConcurrency)
		var wg sync.WaitGroup
		errCh := make(chan error, len(waveIDs))

		for _, sliceID := range waveIDs {
			idx := sliceIndex[sliceID]
			wg.Add(1)
			go func(sliceIdx int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				stateMu.Lock()
				slice := state.Plan.Slices[sliceIdx]
				state.Plan.Slices[sliceIdx].Status = domain.SliceRunning
				_ = saveOrchestratorState(runStore, state)
				stateMu.Unlock()

				updatedSlice, usage, sliceErr := o.executeSlice(
					ctx,
					runID,
					goal,
					plan.ArchitectureSpec,
					slice,
					gitMgr,
					mergeCoord,
					bus,
					&gitMetaMu,
				)

				stateMu.Lock()
				state.CumulativeUsage.Add(usage)
				if sliceErr != nil {
					updatedSlice.Status = domain.SliceFailed
					updatedSlice.Error = sliceErr.Error()
					state.Plan.Slices[sliceIdx] = updatedSlice
					_ = saveOrchestratorState(runStore, state)
					stateMu.Unlock()
					errCh <- fmt.Errorf("slice %s failed: %w", slice.ID, sliceErr)
					return
				}
				updatedSlice.Status = domain.SliceCompleted
				state.Plan.Slices[sliceIdx] = updatedSlice
				_ = saveOrchestratorState(runStore, state)
				stateMu.Unlock()
				_ = runStore.AppendEvent("slice_integrated", waveIdx+1, updatedSlice)
			}(idx)
		}

		wg.Wait()
		close(errCh)

		var waveErrs []string
		for e := range errCh {
			waveErrs = append(waveErrs, e.Error())
		}
		if len(waveErrs) > 0 {
			return o.fail(runStore, state, errors.New(strings.Join(waveErrs, "; ")))
		}
	}

	if o.cfg.AutoReflect && o.cfg.Memory != nil {
		if refRes, refErr := o.cfg.Memory.Reflect(ctx, o.cfg.MemoryBank, goal.Goal); refErr == nil {
			state.CumulativeUsage.Add(refRes.TokenUsage)
			_ = runStore.AppendEvent("memory_reflected", len(waves), refRes)
		}
	}

	state.Phase = domain.PhaseCompleted
	state.LastError = ""
	_ = saveOrchestratorState(runStore, state)
	_ = runStore.AppendEvent("orchestrator_completed", len(waves), state.CumulativeUsage)
	o.cfg.Telemetry.RecordRun("completed")
	o.emit("phase", string(state.Phase))
	return state, nil
}

func (o *Orchestrator) executeSlice(
	ctx context.Context,
	runID string,
	rootGoal domain.GoalInput,
	archSpec string,
	slice domain.ContextSlice,
	gitMgr *gitops.Manager,
	mergeCoord *MergeCoordinator,
	bus *ArtifactBus,
	gitMetaMu *sync.Mutex,
) (domain.ContextSlice, domain.TokenUsage, error) {
	var totalUsage domain.TokenUsage
	relWorktree := filepath.Join(".anvil", "worktrees", runID, strings.ToLower(slice.ID))
	rawBranch := fmt.Sprintf("feat/orch-%s-%s", runID, slice.ID)

	gitMetaMu.Lock()
	baseHead, headErr := gitMgr.HeadSHA(ctx)
	var worktreeBranch string
	var worktreePath string
	var wtErr error
	if headErr == nil {
		worktreeBranch, worktreePath, wtErr = gitMgr.CreateWorktreeFrom(ctx, rawBranch, relWorktree, baseHead)
	}
	gitMetaMu.Unlock()

	if headErr != nil {
		return slice, totalUsage, headErr
	}
	if wtErr != nil {
		return slice, totalUsage, wtErr
	}

	slice.Branch = worktreeBranch
	slice.WorktreePath = worktreePath
	o.emit("slice_start", fmt.Sprintf("%s (%s) -> worktree %s", slice.ID, slice.Title, relWorktree))

	var cleanupBranches []string
	cleanupBranches = append(cleanupBranches, worktreeBranch)
	defer func() {
		if o.cfg.KeepWorktrees {
			return
		}
		gitMetaMu.Lock()
		defer gitMetaMu.Unlock()
		_ = gitMgr.RemoveWorktree(context.Background(), relWorktree)
		seen := make(map[string]struct{}, len(cleanupBranches))
		for _, b := range cleanupBranches {
			if b == "" {
				continue
			}
			if _, ok := seen[b]; ok {
				continue
			}
			seen[b] = struct{}{}
			_ = gitMgr.DeleteBranch(context.Background(), b)
		}
	}()

	scopedGate := sandbox.NewScopedGate(o.cfg.Gate, worktreePath, slice.OwnedPaths)
	sliceGoalText := buildSliceGoalPrompt(rootGoal.Goal, archSpec, slice, bus.FormatUpstreamContext(slice.DependsOn))

	sliceEngine, err := harness.NewEngine(harness.Config{
		WorkspaceRoot: worktreePath,
		Model:         o.cfg.Models.Primary,
		Models:        o.cfg.Models,
		Provider:      o.cfg.Provider,
		PolicyEngine:  o.cfg.PolicyEngine,
		DisablePolicy: o.cfg.DisablePolicy,
		VerifyChecks:  o.cfg.VerifyChecks,
		DisableReview: o.cfg.DisableReview,
		Gate:          scopedGate,
		Memory:        o.cfg.Memory,
		MemoryBank:    o.cfg.MemoryBank,
		ScrubSecrets:  o.cfg.ScrubSecrets,
		Telemetry:     o.cfg.Telemetry,
		Budget:        o.cfg.Budget,
		Guardrails:    o.cfg.Guardrails,
		OnEvent: func(kind string, detail string) {
			o.emit(fmt.Sprintf("slice:%s:%s", slice.ID, kind), detail)
		},
	})
	if err != nil {
		return slice, totalUsage, err
	}

	sliceRunID := fmt.Sprintf("%s-%s", runID, strings.ToLower(slice.ID))
	cp, err := sliceEngine.Run(ctx, sliceRunID, domain.GoalInput{
		Goal:        sliceGoalText,
		Workspace:   worktreePath,
		Attachments: rootGoal.Attachments,
	})
	totalUsage.Add(cp.CumulativeUsage)
	if err != nil {
		return slice, totalUsage, err
	}

	if cp.Branch != "" && cp.Branch != slice.Branch {
		slice.Branch = cp.Branch
		cleanupBranches = append(cleanupBranches, cp.Branch)
	}

	wtRunner, err := sandbox.NewRunner(worktreePath)
	if err == nil {
		if sha, shaErr := gitops.NewManager(wtRunner).HeadSHA(ctx); shaErr == nil {
			slice.CommitSHA = sha
		}
	}

	gitMetaMu.Lock()
	mergeOutcome, mergeErr := mergeCoord.IntegrateSlice(ctx, slice, archSpec)
	gitMetaMu.Unlock()

	totalUsage.Add(mergeOutcome.Usage)
	if mergeErr != nil {
		return slice, totalUsage, mergeErr
	}
	slice.MergeCommitSHA = mergeOutcome.MergeCommitSHA
	if mergeOutcome.HadConflict && o.cfg.Memory != nil {
		_, _ = o.cfg.Memory.Retain(ctx, o.cfg.MemoryBank, domain.MemoryEntry{
			Network:    domain.MemoryExperience,
			Content:    fmt.Sprintf("Merge conflict resolved for slice %s in files %v", slice.ID, mergeOutcome.ResolvedFiles),
			ScopePaths: mergeOutcome.ResolvedFiles,
			SourceRun:  runID,
			Confidence: 0.85,
		})
	}
	o.emit("slice_merged", fmt.Sprintf("%s integrated at %s (conflict=%v)", slice.ID, slice.MergeCommitSHA, mergeOutcome.HadConflict))
	return slice, totalUsage, nil
}

func LoadOrchestratorState(workspaceRoot string, runID string) (domain.OrchestratorState, error) {
	path := filepath.Join(workspaceRoot, ".anvil", "runs", runID, "orchestrator-state.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.OrchestratorState{}, err
	}
	var state domain.OrchestratorState
	if err := json.Unmarshal(raw, &state); err != nil {
		return domain.OrchestratorState{}, fmt.Errorf("unmarshal orchestrator state: %w", err)
	}
	return state, nil
}

func saveOrchestratorState(runStore *store.RunStore, state domain.OrchestratorState) error {
	state.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(runStore.RunDir(), "orchestrator-state.json")
	tmp := fmt.Sprintf("%s.tmp.%d", target, time.Now().UnixNano())
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func (o *Orchestrator) fail(runStore *store.RunStore, state domain.OrchestratorState, err error) (domain.OrchestratorState, error) {
	state.Phase = domain.PhaseFailed
	state.LastError = err.Error()
	_ = saveOrchestratorState(runStore, state)
	_ = runStore.AppendEvent("orchestrator_failed", 0, state.LastError)
	o.cfg.Telemetry.RecordRun("failed")
	o.emit("orchestrator_failed", state.LastError)
	return state, err
}

func (o *Orchestrator) emit(kind string, detail string) {
	if o.cfg.OnEvent != nil {
		o.cfg.OnEvent(kind, detail)
	}
}

func buildSliceGoalPrompt(rootGoal string, archSpec string, slice domain.ContextSlice, upstreamContracts string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Bounded-Context Slice %s: %s\n", slice.ID, slice.Title)
	fmt.Fprintf(&b, "Overall Mission: %s\n", rootGoal)
	if slice.Description != "" {
		fmt.Fprintf(&b, "Slice Scope: %s\n", slice.Description)
	}
	fmt.Fprintf(&b, "STRICT Owned Write Paths (sandbox-enforced): %v\n", slice.OwnedPaths)
	if len(slice.ReadOnlyPaths) > 0 {
		fmt.Fprintf(&b, "Read-Only Reference Paths: %v\n", slice.ReadOnlyPaths)
	}
	if len(slice.AcceptanceCriteria) > 0 {
		b.WriteString("Acceptance Criteria:\n")
		for _, c := range slice.AcceptanceCriteria {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	if strings.TrimSpace(archSpec) != "" {
		fmt.Fprintf(&b, "\nApproved Multi-Slice Architecture Spec:\n%s\n", strings.TrimSpace(archSpec))
	}
	if strings.TrimSpace(upstreamContracts) != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(upstreamContracts))
	}
	return b.String()
}
