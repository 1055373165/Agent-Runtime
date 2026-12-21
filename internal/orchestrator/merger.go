package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/gitops"
	"github.com/1055373165/Agent-Runtime/internal/policy"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
	"github.com/1055373165/Agent-Runtime/internal/verify"
)

type MergeCoordinator struct {
	mu            sync.Mutex
	RunID         string
	WorkspaceRoot string
	GitMgr        *gitops.Manager
	Provider      provider.Client
	Model         string
	PolicyEngine  *policy.Engine
	DisablePolicy bool
	VerifyFactory *verify.Factory
	Bus           *ArtifactBus
}

type MergeOutcome struct {
	MergeCommitSHA     string
	HadConflict        bool
	ResolvedFiles      []string
	Usage              domain.TokenUsage
	PostMergePolicy    domain.PolicyReport
	PostMergeVerify    domain.VerificationBundle
}

func (m *MergeCoordinator) IntegrateSlice(ctx context.Context, slice domain.ContextSlice, archSpec string) (MergeOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var outcome MergeOutcome
	preMergeHead, err := m.GitMgr.HeadSHA(ctx)
	if err != nil {
		return outcome, fmt.Errorf("read pre-merge HEAD: %w", err)
	}

	mergeMsg := fmt.Sprintf("merge(%s): %s", slice.ID, slice.Title)
	mergeRes, err := m.GitMgr.MergeNoFF(ctx, slice.Branch, mergeMsg)
	if err != nil {
		return outcome, err
	}

	if mergeRes.Conflicted {
		outcome.HadConflict = true
		outcome.ResolvedFiles = append([]string(nil), mergeRes.ConflictedFiles...)
		sha, usage, resErr := m.resolveConflicts(ctx, slice, archSpec, mergeRes.ConflictedFiles, mergeMsg)
		outcome.Usage.Add(usage)
		if resErr != nil {
			_ = m.GitMgr.AbortMerge(ctx)
			return outcome, fmt.Errorf("merge conflict resolution failed for slice %s: %w", slice.ID, resErr)
		}
		outcome.MergeCommitSHA = sha

		if m.Bus != nil {
			_, _ = m.Bus.Publish(
				slice.ID,
				domain.ArtifactConflictFix,
				fmt.Sprintf("Resolved merge conflicts in %s (merge commit %s)", strings.Join(mergeRes.ConflictedFiles, ", "), sha),
				map[string]any{"files": mergeRes.ConflictedFiles, "merge_commit": sha},
			)
		}
	} else {
		outcome.MergeCommitSHA = mergeRes.CommitSHA
	}

	if !m.DisablePolicy && m.PolicyEngine != nil {
		report, polErr := m.PolicyEngine.Check(m.WorkspaceRoot)
		if polErr != nil {
			return outcome, fmt.Errorf("post-merge policy check error: %w", polErr)
		}
		outcome.PostMergePolicy = report
		if !report.Passed {
			return outcome, fmt.Errorf("post-merge policy gate failed after integrating %s (%d violation(s))", slice.ID, len(report.Violations))
		}
	}

	if m.VerifyFactory != nil {
		bundle, verErr := m.VerifyFactory.Run(ctx, m.RunID, slice.ID+"-integrated")
		if verErr != nil {
			return outcome, fmt.Errorf("post-merge verification error: %w", verErr)
		}
		outcome.PostMergeVerify = bundle
		if !bundle.Passed {
			return outcome, fmt.Errorf("post-merge verification failed after integrating %s", slice.ID)
		}
		if m.Bus != nil {
			_, _ = m.Bus.Publish(
				slice.ID,
				domain.ArtifactVerification,
				fmt.Sprintf("Post-merge verification passed (%d check(s)) on commit %s", len(bundle.Checks), outcome.MergeCommitSHA),
				bundle,
			)
		}
	}

	if m.Bus != nil {
		diffSnippet, _ := m.GitMgr.CommitRangeDiff(ctx, preMergeHead, outcome.MergeCommitSHA, 4096)
		summary := fmt.Sprintf(
			"Slice %s (%s) integrated at %s; owned_paths=%v",
			slice.ID,
			slice.Title,
			outcome.MergeCommitSHA,
			slice.OwnedPaths,
		)
		_, _ = m.Bus.Publish(slice.ID, domain.ArtifactCommitProof, summary, map[string]any{
			"commit_sha":  outcome.MergeCommitSHA,
			"owned_paths": slice.OwnedPaths,
			"diff_head":   diffSnippet,
		})
	}

	return outcome, nil
}

func (m *MergeCoordinator) resolveConflicts(
	ctx context.Context,
	slice domain.ContextSlice,
	archSpec string,
	conflictedFiles []string,
	mergeMsg string,
) (string, domain.TokenUsage, error) {
	if m.Provider == nil {
		return "", domain.TokenUsage{}, errors.New("conflict resolver requires a configured LLM provider")
	}

	var totalUsage domain.TokenUsage
	for _, relPath := range conflictedFiles {
		safePath, err := sandbox.ResolveSafePath(m.WorkspaceRoot, relPath)
		if err != nil {
			return "", totalUsage, err
		}
		raw, err := os.ReadFile(safePath)
		if err != nil {
			return "", totalUsage, fmt.Errorf("read conflicted file %s: %w", relPath, err)
		}

		resolved, usage, err := resolveSingleConflictFile(ctx, m.Provider, m.Model, slice, archSpec, relPath, string(raw))
		totalUsage.Add(usage)
		if err != nil {
			return "", totalUsage, fmt.Errorf("resolve %s: %w", relPath, err)
		}
		if hasConflictMarkers(resolved) {
			return "", totalUsage, fmt.Errorf("resolved output for %s still contains git conflict markers", relPath)
		}
		if err := os.WriteFile(safePath, []byte(resolved), 0o644); err != nil {
			return "", totalUsage, fmt.Errorf("write resolved %s: %w", relPath, err)
		}
	}

	sha, err := m.GitMgr.CompleteMerge(ctx, conflictedFiles, mergeMsg)
	if err != nil {
		return "", totalUsage, err
	}
	return sha, totalUsage, nil
}

func resolveSingleConflictFile(
	ctx context.Context,
	client provider.Client,
	model string,
	slice domain.ContextSlice,
	archSpec string,
	relPath string,
	conflictedContent string,
) (string, domain.TokenUsage, error) {
	sysPrompt := "You are a deterministic Git Merge Conflict Resolver. Preserve both integration-branch functionality and the incoming bounded-context slice without losing code or introducing comments in Go files. Return ONLY JSON: {\"resolved_content\":\"full file contents\"}."
	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "Incoming Slice: %s (%s)\nOwned Paths: %v\n", slice.ID, slice.Title, slice.OwnedPaths)
	if strings.TrimSpace(archSpec) != "" {
		fmt.Fprintf(&userPrompt, "Architecture Spec:\n%s\n\n", archSpec)
	}
	fmt.Fprintf(&userPrompt, "Conflicted File: %s\n\n%s\n", relPath, conflictedContent)

	resp, err := client.Stream(ctx, provider.Request{
		Model:        model,
		SystemPrompt: sysPrompt,
		Messages: []domain.Message{
			{
				Role:      domain.RoleUser,
				Text:      userPrompt.String(),
				Timestamp: time.Now().UTC(),
			},
		},
		MaxTokens:     4096,
		EnableCaching: false,
	}, nil)
	if err != nil {
		return "", domain.TokenUsage{}, err
	}

	jsonBody, err := extractJSONObject(resp.Message.Text)
	if err != nil {
		return "", resp.Usage, err
	}
	var out struct {
		ResolvedContent string `json:"resolved_content"`
	}
	if err := json.Unmarshal([]byte(jsonBody), &out); err != nil {
		return "", resp.Usage, err
	}
	if out.ResolvedContent == "" {
		return "", resp.Usage, errors.New("resolver returned empty resolved_content")
	}
	return out.ResolvedContent, resp.Usage, nil
}

func hasConflictMarkers(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "<<<<<<<") || strings.HasPrefix(line, "=======") || strings.HasPrefix(line, ">>>>>>>") {
			return true
		}
	}
	return false
}
