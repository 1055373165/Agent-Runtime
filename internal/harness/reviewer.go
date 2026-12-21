package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"anvil.dev/anvil/internal/contexteng"
	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/provider"
)

type ReviewInput struct {
	Goal         domain.GoalInput
	ArchSpec     string
	Feature      domain.FeatureItem
	Diff         string
	PolicyReport domain.PolicyReport
	Verification domain.VerificationBundle
}

func RunZeroBiasReview(
	ctx context.Context,
	client provider.Client,
	model string,
	input ReviewInput,
) (domain.ReviewVerdict, domain.TokenUsage, error) {
	reviewerSystem := strings.Join([]string{
		"You are an independent Zero-Bias Code Reviewer operating in a strictly isolated context.",
		"You have NEVER seen the builder's chain-of-thought. Judge ONLY by objective evidence: Code Diff, Policy Report, and Verification Artifacts.",
		"Reject any change with broken acceptance criteria, architectural drift, over-engineering, weak tests, or unverified claims.",
		`Return ONLY a valid JSON object: {"approved": true|false, "summary": "concise rationale", "issues": ["actionable issue if rejected"]}.`,
	}, "\n")

	policyJSON, _ := json.MarshalIndent(input.PolicyReport, "", "  ")
	verifyJSON, _ := json.MarshalIndent(input.Verification, "", "  ")

	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "## Goal\n%s\n\n", input.Goal.Goal)
	fmt.Fprintf(&userPrompt, "## Approved Architecture Spec\n%s\n\n", input.ArchSpec)
	fmt.Fprintf(&userPrompt, "## Feature Under Review\nID: %s\nTitle: %s\nAcceptance Criteria:\n", input.Feature.ID, input.Feature.Title)
	for _, c := range input.Feature.AcceptanceCriteria {
		fmt.Fprintf(&userPrompt, "- %s\n", c)
	}
	fmt.Fprintf(&userPrompt, "\n## Policy Gate Report\n%s\n\n", string(policyJSON))
	fmt.Fprintf(&userPrompt, "## Verification Bundle\n%s\n\n", string(verifyJSON))
	fmt.Fprintf(&userPrompt, "## Code Diff\n%s\n", input.Diff)

	images := contexteng.LoadImageAttachments(input.Goal.Attachments)
	resp, err := client.Stream(ctx, provider.Request{
		Model:        model,
		SystemPrompt: reviewerSystem,
		Messages: []domain.Message{
			{
				Role:      domain.RoleUser,
				Text:      userPrompt.String(),
				Images:    images,
				Timestamp: time.Now().UTC(),
			},
		},
		MaxTokens:     2048,
		EnableCaching: false,
	}, nil)
	if err != nil {
		return domain.ReviewVerdict{}, domain.TokenUsage{}, fmt.Errorf("zero-bias reviewer provider call: %w", err)
	}

	jsonBody, err := extractJSONObject(resp.Message.Text)
	if err != nil {
		return domain.ReviewVerdict{}, resp.Usage, fmt.Errorf("parse reviewer output: %w", err)
	}

	var verdict domain.ReviewVerdict
	if err := json.Unmarshal([]byte(jsonBody), &verdict); err != nil {
		return domain.ReviewVerdict{}, resp.Usage, fmt.Errorf("unmarshal review verdict: %w", err)
	}
	return verdict, resp.Usage, nil
}
