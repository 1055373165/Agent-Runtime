package evals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/provider"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type BlindEvalConfig struct {
	SuiteName     string
	WorkspaceRoot string
	Runner        *sandbox.Runner
	Provider      provider.Client
	Model         string
	Scenarios     []domain.EvalScenario
}

type judgeJSON struct {
	Passed       bool     `json:"passed"`
	Score        int      `json:"score"`
	Summary      string   `json:"summary"`
	Deficiencies []string `json:"deficiencies"`
}

func RunBlindEval(ctx context.Context, cfg BlindEvalConfig) (domain.EvalReport, error) {
	if len(cfg.Scenarios) == 0 {
		return domain.EvalReport{}, errors.New("at least one eval scenario is required")
	}
	suiteName := strings.TrimSpace(cfg.SuiteName)
	if suiteName == "" {
		suiteName = "blind-eval-suite"
	}

	report := domain.EvalReport{
		SuiteName:   suiteName,
		BlindMode:   true,
		TotalCount:  len(cfg.Scenarios),
		Outcomes:    make([]domain.EvalOutcome, 0, len(cfg.Scenarios)),
		EvaluatedAt: time.Now().UTC(),
	}

	scoreSum := 0
	for _, sc := range cfg.Scenarios {
		outcome, usage, err := evaluateScenarioBlindly(ctx, cfg, sc)
		report.TokenUsage.Add(usage)
		if err != nil {
			outcome = domain.EvalOutcome{
				ScenarioID:   sc.ID,
				ScenarioName: sc.Name,
				Passed:       false,
				Score:        0,
				Summary:      fmt.Sprintf("evaluator error: %v", err),
			}
		}
		if outcome.Passed {
			report.PassCount++
		}
		scoreSum += outcome.Score
		report.Outcomes = append(report.Outcomes, outcome)
	}

	if report.TotalCount > 0 {
		report.MeanScore = float64(scoreSum) / float64(report.TotalCount)
	}
	report.Passed = report.TotalCount > 0 && report.PassCount == report.TotalCount
	return report, nil
}

func LoadScenariosFromFile(path string) ([]domain.EvalScenario, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var scenarios []domain.EvalScenario
	if err := json.Unmarshal(raw, &scenarios); err != nil {
		return nil, fmt.Errorf("parse eval scenarios %s: %w", path, err)
	}
	return scenarios, nil
}

func evaluateScenarioBlindly(
	ctx context.Context,
	cfg BlindEvalConfig,
	sc domain.EvalScenario,
) (domain.EvalOutcome, domain.TokenUsage, error) {
	start := time.Now()
	var totalUsage domain.TokenUsage

	observed := ""
	exitCode := 0
	if strings.TrimSpace(sc.Command) != "" {
		if cfg.Runner == nil {
			return domain.EvalOutcome{}, totalUsage, errors.New("sandbox runner required to execute scenario command")
		}
		res, err := cfg.Runner.RunShell(ctx, sc.Command, 60*time.Second, false)
		if err != nil {
			return domain.EvalOutcome{}, totalUsage, err
		}
		exitCode = res.ExitCode
		observed = strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	}

	var deficiencies []string
	if exitCode != 0 {
		deficiencies = append(deficiencies, fmt.Sprintf("command exited with non-zero code %d", exitCode))
	}
	for _, expected := range sc.ExpectedSubstrs {
		if !strings.Contains(observed, expected) {
			deficiencies = append(deficiencies, fmt.Sprintf("observable output missing %q", expected))
		}
	}

	deterministicPass := len(deficiencies) == 0

	if cfg.Provider != nil && strings.TrimSpace(sc.Rubric) != "" {
		verdict, usage, err := callBlindJudge(ctx, cfg.Provider, cfg.Model, sc, exitCode, observed)
		totalUsage.Add(usage)
		if err != nil {
			return domain.EvalOutcome{}, totalUsage, err
		}
		allDefs := append(deficiencies, verdict.Deficiencies...)
		passed := deterministicPass && verdict.Passed
		score := verdict.Score
		if !deterministicPass && score > 49 {
			score = 49
		}
		return domain.EvalOutcome{
			ScenarioID:   sc.ID,
			ScenarioName: sc.Name,
			Passed:       passed,
			Score:        score,
			Summary:      verdict.Summary,
			Deficiencies: allDefs,
			DurationMS:   time.Since(start).Milliseconds(),
		}, totalUsage, nil
	}

	score := 100
	summary := "All deterministic observable assertions passed."
	if !deterministicPass {
		score = 0
		summary = strings.Join(deficiencies, "; ")
	}
	return domain.EvalOutcome{
		ScenarioID:   sc.ID,
		ScenarioName: sc.Name,
		Passed:       deterministicPass,
		Score:        score,
		Summary:      summary,
		Deficiencies: deficiencies,
		DurationMS:   time.Since(start).Milliseconds(),
	}, totalUsage, nil
}

func callBlindJudge(
	ctx context.Context,
	client provider.Client,
	model string,
	sc domain.EvalScenario,
	exitCode int,
	observedOutput string,
) (judgeJSON, domain.TokenUsage, error) {
	systemPrompt := "You are a STRICT BLIND SUB-AGENT EVALUATOR. You have zero knowledge of how the software was implemented or what the builder claimed. Grade strictly based on the user rubric and observed runtime output. Return ONLY JSON: {\"passed\":bool,\"score\":0-100,\"summary\":\"concise reason\",\"deficiencies\":[\"...\"]}."

	if len(observedOutput) > 8000 {
		observedOutput = observedOutput[:4000] + "\n...[truncated]...\n" + observedOutput[len(observedOutput)-3500:]
	}

	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Scenario: %s (%s)\n", sc.ID, sc.Name)
	fmt.Fprintf(&prompt, "User Acceptance Rubric:\n%s\n\n", sc.Rubric)
	fmt.Fprintf(&prompt, "Observed Exit Code: %d\nObserved Output:\n%s\n", exitCode, observedOutput)

	resp, err := client.Stream(ctx, provider.Request{
		Model:        model,
		SystemPrompt: systemPrompt,
		Messages: []domain.Message{
			{Role: domain.RoleUser, Text: prompt.String(), Timestamp: time.Now().UTC()},
		},
		MaxTokens:     1024,
		EnableCaching: false,
	}, nil)
	if err != nil {
		return judgeJSON{}, domain.TokenUsage{}, err
	}

	rawJSON, err := extractJSONObject(resp.Message.Text)
	if err != nil {
		return judgeJSON{}, resp.Usage, err
	}
	var parsed judgeJSON
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		return judgeJSON{}, resp.Usage, err
	}
	if parsed.Score < 0 {
		parsed.Score = 0
	}
	if parsed.Score > 100 {
		parsed.Score = 100
	}
	return parsed, resp.Usage, nil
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
		return "", errors.New("no JSON object found in judge response")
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
	return "", errors.New("unterminated JSON object in judge response")
}
