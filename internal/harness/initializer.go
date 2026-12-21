package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"anvil.dev/anvil/internal/contexteng"
	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/provider"
	"anvil.dev/anvil/internal/store"
)

type initializerOutput struct {
	ArchitectureSpec string               `json:"architecture_spec"`
	Features         []domain.FeatureItem `json:"features"`
}

func RunInitializer(
	ctx context.Context,
	client provider.Client,
	model string,
	systemPrefix string,
	goal domain.GoalInput,
	runStore *store.RunStore,
	streamHandler provider.StreamHandler,
) (domain.FeatureLedger, domain.TokenUsage, error) {
	var prompt strings.Builder
	prompt.WriteString("You are in the INITIALIZER stage (Design First). Do NOT write implementation code yet.\n")
	prompt.WriteString("Produce a concise, concrete architecture specification and an ordered, verifiable feature ledger.\n")
	prompt.WriteString("Return ONLY a valid JSON object matching this exact schema:\n")
	prompt.WriteString(`{"architecture_spec":"markdown design covering bounded contexts, interfaces, and test plan","features":[{"id":"F1","title":"short title","acceptance_criteria":["verifiable criterion 1"]}]}`)
	prompt.WriteString("\n\nGoal:\n")
	prompt.WriteString(goal.Goal)
	prompt.WriteString("\n")
	if len(goal.Attachments) > 0 {
		prompt.WriteString("\nAttachments:\n")
		for _, att := range goal.Attachments {
			fmt.Fprintf(&prompt, "- [%s] %s %s\n", att.Kind, att.Location, att.Description)
		}
	}

	images := contexteng.LoadImageAttachments(goal.Attachments)
	resp, err := client.Stream(ctx, provider.Request{
		Model:         model,
		SystemPrompt:  systemPrefix,
		Messages:      []domain.Message{{Role: domain.RoleUser, Text: prompt.String(), Images: images, Timestamp: time.Now().UTC()}},
		MaxTokens:     4096,
		EnableCaching: true,
	}, streamHandler)
	if err != nil {
		return domain.FeatureLedger{}, domain.TokenUsage{}, fmt.Errorf("initializer provider call: %w", err)
	}

	jsonBody, err := extractJSONObject(resp.Message.Text)
	if err != nil {
		return domain.FeatureLedger{}, resp.Usage, fmt.Errorf("parse initializer output: %w", err)
	}

	var parsed initializerOutput
	if err := json.Unmarshal([]byte(jsonBody), &parsed); err != nil {
		return domain.FeatureLedger{}, resp.Usage, fmt.Errorf("unmarshal initializer json: %w", err)
	}
	if strings.TrimSpace(parsed.ArchitectureSpec) == "" {
		return domain.FeatureLedger{}, resp.Usage, errors.New("initializer returned empty architecture_spec")
	}
	if len(parsed.Features) == 0 {
		return domain.FeatureLedger{}, resp.Usage, errors.New("initializer returned zero features")
	}

	seen := make(map[string]struct{}, len(parsed.Features))
	for i := range parsed.Features {
		if strings.TrimSpace(parsed.Features[i].ID) == "" {
			parsed.Features[i].ID = fmt.Sprintf("F%d", i+1)
		}
		if _, dup := seen[parsed.Features[i].ID]; dup {
			return domain.FeatureLedger{}, resp.Usage, fmt.Errorf("duplicate feature id %q", parsed.Features[i].ID)
		}
		seen[parsed.Features[i].ID] = struct{}{}
		parsed.Features[i].Passes = false
		parsed.Features[i].CommitSHA = ""
	}

	ledger := domain.FeatureLedger{
		Goal:             goal.Goal,
		ArchitectureSpec: strings.TrimSpace(parsed.ArchitectureSpec),
		Features:         parsed.Features,
	}

	if _, err := runStore.WriteSpec("architecture.md", []byte(ledger.ArchitectureSpec+"\n")); err != nil {
		return domain.FeatureLedger{}, resp.Usage, fmt.Errorf("persist architecture spec: %w", err)
	}
	if err := runStore.SaveLedger(ledger); err != nil {
		return domain.FeatureLedger{}, resp.Usage, fmt.Errorf("persist feature ledger: %w", err)
	}

	return ledger, resp.Usage, nil
}

func extractJSONObject(raw string) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if strings.HasPrefix(cleaned, "```") {
		lines := strings.Split(cleaned, "\n")
		if len(lines) >= 2 {
			lines = lines[1:]
			for len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
				lines = lines[:len(lines)-1]
			}
			cleaned = strings.TrimSpace(strings.Join(lines, "\n"))
		}
	}

	start := strings.IndexByte(cleaned, '{')
	if start < 0 {
		return "", errors.New("no JSON object found in response")
	}

	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(cleaned); i++ {
		ch := cleaned[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return cleaned[start : i+1], nil
			}
		}
	}
	return "", errors.New("unterminated JSON object in response")
}
