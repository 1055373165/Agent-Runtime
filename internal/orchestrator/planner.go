package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/provider"
)

type plannerJSON struct {
	ArchitectureSpec string                `json:"architecture_spec"`
	Slices           []domain.ContextSlice `json:"slices"`
}

func PlanSlices(
	ctx context.Context,
	client provider.Client,
	model string,
	systemPrefix string,
	goal domain.GoalInput,
	codebaseDigest string,
) (domain.SlicePlan, domain.TokenUsage, error) {
	if client == nil {
		return domain.SlicePlan{}, domain.TokenUsage{}, errors.New("planner provider is required")
	}

	var prompt strings.Builder
	prompt.WriteString("You are the BOUNDED-CONTEXT PLANNER (RFC-002 Design First).\n")
	prompt.WriteString("Partition the engineering goal into an acyclic DAG of ContextSlices by BOUNDED-CONTEXT OWNERSHIP, never by human job titles.\n")
	prompt.WriteString("Hard Rules:\n")
	prompt.WriteString("1. Every slice MUST declare non-empty owned_paths (relative workspace directories or files).\n")
	prompt.WriteString("2. Any two slices that can run concurrently (neither depends on the other) MUST have strictly disjoint owned_paths.\n")
	prompt.WriteString("3. If a downstream integration slice needs upstream contracts, list upstream slice IDs in depends_on.\n")
	prompt.WriteString("Return ONLY a valid JSON object matching:\n")
	prompt.WriteString(`{"architecture_spec":"markdown spec","slices":[{"id":"S1","title":"short title","description":"scope","owned_paths":["pkg/alpha"],"read_only_paths":["internal/domain"],"depends_on":[],"acceptance_criteria":["criterion"]}]}`)
	prompt.WriteString("\n\nGoal:\n")
	prompt.WriteString(goal.Goal)
	prompt.WriteString("\n")
	if strings.TrimSpace(codebaseDigest) != "" {
		prompt.WriteString("\nCodebaseDigest (from Read-Only Explorer):\n")
		prompt.WriteString(strings.TrimSpace(codebaseDigest))
		prompt.WriteString("\n")
	}

	msgs := []domain.Message{
		{
			Role:      domain.RoleUser,
			Text:      prompt.String(),
			Timestamp: time.Now().UTC(),
		},
	}

	var totalUsage domain.TokenUsage
	var lastErr error

	for attempt := 1; attempt <= 3; attempt++ {
		resp, err := client.Stream(ctx, provider.Request{
			Model:         model,
			SystemPrompt:  systemPrefix,
			Messages:      msgs,
			MaxTokens:     4096,
			EnableCaching: true,
		}, nil)
		if err != nil {
			return domain.SlicePlan{}, totalUsage, fmt.Errorf("planner provider call (attempt %d): %w", attempt, err)
		}
		totalUsage.Add(resp.Usage)
		msgs = append(msgs, resp.Message)

		plan, parseErr := parseSlicePlan(goal.Goal, resp.Message.Text)
		if parseErr == nil {
			if valErr := ValidateSlicePlan(plan); valErr == nil {
				return plan, totalUsage, nil
			} else {
				lastErr = valErr
			}
		} else {
			lastErr = parseErr
		}

		msgs = append(msgs, domain.Message{
			Role: domain.RoleUser,
			Text: fmt.Sprintf(
				"PLAN VALIDATION FAILED: %v\nFix the ownership boundaries or dependency DAG and return ONLY the corrected JSON object.",
				lastErr,
			),
			Timestamp: time.Now().UTC(),
		})
	}

	return domain.SlicePlan{}, totalUsage, fmt.Errorf("planner failed to produce a valid bounded-context plan: %w", lastErr)
}

func parseSlicePlan(goal string, raw string) (domain.SlicePlan, error) {
	jsonBody, err := extractJSONObject(raw)
	if err != nil {
		return domain.SlicePlan{}, err
	}
	var parsed plannerJSON
	if err := json.Unmarshal([]byte(jsonBody), &parsed); err != nil {
		return domain.SlicePlan{}, fmt.Errorf("unmarshal slice plan: %w", err)
	}
	if strings.TrimSpace(parsed.ArchitectureSpec) == "" {
		return domain.SlicePlan{}, errors.New("architecture_spec must not be empty")
	}

	for i := range parsed.Slices {
		parsed.Slices[i].ID = strings.TrimSpace(parsed.Slices[i].ID)
		parsed.Slices[i].Title = strings.TrimSpace(parsed.Slices[i].Title)
		parsed.Slices[i].Status = domain.SlicePending
		for j := range parsed.Slices[i].OwnedPaths {
			parsed.Slices[i].OwnedPaths[j] = normalizeRelPath(parsed.Slices[i].OwnedPaths[j])
		}
	}

	return domain.SlicePlan{
		Goal:             goal,
		ArchitectureSpec: strings.TrimSpace(parsed.ArchitectureSpec),
		Slices:           parsed.Slices,
	}, nil
}

func ValidateSlicePlan(plan domain.SlicePlan) error {
	if len(plan.Slices) == 0 {
		return errors.New("slice plan must contain at least one context slice")
	}

	byID := make(map[string]domain.ContextSlice, len(plan.Slices))
	for _, s := range plan.Slices {
		if s.ID == "" {
			return errors.New("every slice must have a non-empty id")
		}
		if _, dup := byID[s.ID]; dup {
			return fmt.Errorf("duplicate slice id %q", s.ID)
		}
		if len(s.OwnedPaths) == 0 {
			return fmt.Errorf("slice %q must declare at least one owned_path", s.ID)
		}
		for _, p := range s.OwnedPaths {
			norm := normalizeRelPath(p)
			if norm == "" || norm == ".." || strings.HasPrefix(norm, "../") || strings.HasPrefix(norm, "/") {
				return fmt.Errorf("slice %q has invalid owned_path %q", s.ID, p)
			}
		}
		byID[s.ID] = s
	}

	for _, s := range plan.Slices {
		for _, dep := range s.DependsOn {
			if dep == s.ID {
				return fmt.Errorf("slice %q cannot depend on itself", s.ID)
			}
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("slice %q depends on unknown slice %q", s.ID, dep)
			}
		}
	}

	if _, err := ComputeWaves(plan.Slices); err != nil {
		return err
	}

	ancestors := computeAncestors(plan.Slices)
	for i := 0; i < len(plan.Slices); i++ {
		for j := i + 1; j < len(plan.Slices); j++ {
			a := plan.Slices[i]
			b := plan.Slices[j]
			if ancestors[a.ID][b.ID] || ancestors[b.ID][a.ID] {
				continue
			}
			if pathA, pathB, overlaps := findOwnedPathOverlap(a.OwnedPaths, b.OwnedPaths); overlaps {
				return fmt.Errorf(
					"concurrent ownership conflict: slices %q (%s) and %q (%s) can execute in parallel with overlapping owned_paths; isolate directories or add a depends_on edge",
					a.ID,
					pathA,
					b.ID,
					pathB,
				)
			}
		}
	}

	return nil
}

func ComputeWaves(slices []domain.ContextSlice) ([][]string, error) {
	inDegree := make(map[string]int, len(slices))
	dependents := make(map[string][]string, len(slices))

	for _, s := range slices {
		inDegree[s.ID] = len(s.DependsOn)
		for _, dep := range s.DependsOn {
			dependents[dep] = append(dependents[dep], s.ID)
		}
	}

	var waves [][]string
	processed := 0

	for processed < len(slices) {
		var ready []string
		for id, deg := range inDegree {
			if deg == 0 {
				ready = append(ready, id)
			}
		}
		if len(ready) == 0 {
			return nil, errors.New("dependency cycle detected in slice plan DAG")
		}
		sort.Strings(ready)
		waves = append(waves, ready)
		for _, id := range ready {
			delete(inDegree, id)
			processed++
			for _, child := range dependents[id] {
				inDegree[child]--
			}
		}
	}

	return waves, nil
}

func computeAncestors(slices []domain.ContextSlice) map[string]map[string]bool {
	deps := make(map[string][]string, len(slices))
	for _, s := range slices {
		deps[s.ID] = s.DependsOn
	}

	memo := make(map[string]map[string]bool, len(slices))
	var visit func(id string) map[string]bool
	visit = func(id string) map[string]bool {
		if existing, ok := memo[id]; ok {
			return existing
		}
		res := make(map[string]bool)
		for _, d := range deps[id] {
			res[d] = true
			for anc := range visit(d) {
				res[anc] = true
			}
		}
		memo[id] = res
		return res
	}

	for _, s := range slices {
		visit(s.ID)
	}
	return memo
}

func findOwnedPathOverlap(pathsA []string, pathsB []string) (string, string, bool) {
	for _, a := range pathsA {
		na := normalizeRelPath(a)
		for _, b := range pathsB {
			nb := normalizeRelPath(b)
			if pathsOverlap(na, nb) {
				return na, nb, true
			}
		}
	}
	return "", "", false
}

func pathsOverlap(a string, b string) bool {
	if a == "." || b == "." || a == b {
		return true
	}
	if strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
		return true
	}
	return false
}

func normalizeRelPath(raw string) string {
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" {
		return "."
	}
	return cleaned
}
