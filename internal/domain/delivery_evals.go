package domain

import "time"

type PRSpec struct {
	BaseBranch string `json:"base_branch"`
	HeadBranch string `json:"head_branch"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft,omitempty"`
}

type PRReceipt struct {
	Forge       string    `json:"forge"`
	Created     bool      `json:"created"`
	DryRun      bool      `json:"dry_run"`
	URL         string    `json:"url,omitempty"`
	BaseBranch  string    `json:"base_branch"`
	HeadBranch  string    `json:"head_branch"`
	Title       string    `json:"title"`
	BodyPath    string    `json:"body_path,omitempty"`
	GeneratedAt time.Time `json:"generated_at"`
}

type HTTPProbeResult struct {
	Name       string `json:"name"`
	Method     string `json:"method"`
	URL        string `json:"url"`
	StatusCode int    `json:"status_code"`
	LatencyMS  int64  `json:"latency_ms"`
	Passed     bool   `json:"passed"`
	Error      string `json:"error,omitempty"`
}

type CanaryReport struct {
	BaseURL        string             `json:"base_url"`
	Rounds         int                `json:"rounds"`
	Passed         bool               `json:"passed"`
	RolledBack     bool               `json:"rolled_back,omitempty"`
	RollbackOutput string             `json:"rollback_output,omitempty"`
	Probes         []HTTPProbeResult  `json:"probes"`
	UICheck        *VerificationCheck `json:"ui_check,omitempty"`
	DurationMS     int64              `json:"duration_ms"`
	CheckedAt      time.Time          `json:"checked_at"`
}

type FuzzFinding struct {
	Iteration   int    `json:"iteration"`
	Target      string `json:"target"`
	Method      string `json:"method,omitempty"`
	Input       string `json:"input"`
	StatusCode  int    `json:"status_code,omitempty"`
	Failure     string `json:"failure"`
	Repro       string `json:"repro"`
}

type FuzzReport struct {
	Mode       string        `json:"mode"`
	Seed       int64         `json:"seed"`
	Iterations int           `json:"iterations"`
	Passed     bool          `json:"passed"`
	Findings   []FuzzFinding `json:"findings,omitempty"`
	DurationMS int64         `json:"duration_ms"`
	ExecutedAt time.Time     `json:"executed_at"`
}

type EvalScenario struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Command         string   `json:"command,omitempty"`
	ExpectedSubstrs []string `json:"expected_substrings,omitempty"`
	Rubric          string   `json:"rubric,omitempty"`
}

type EvalOutcome struct {
	ScenarioID   string   `json:"scenario_id"`
	ScenarioName string   `json:"scenario_name"`
	Passed       bool     `json:"passed"`
	Score        int      `json:"score"`
	Summary      string   `json:"summary"`
	Deficiencies []string `json:"deficiencies,omitempty"`
	DurationMS   int64    `json:"duration_ms"`
}

type EvalReport struct {
	SuiteName   string        `json:"suite_name"`
	BlindMode   bool          `json:"blind_mode"`
	Passed      bool          `json:"passed"`
	PassCount   int           `json:"pass_count"`
	TotalCount  int           `json:"total_count"`
	MeanScore   float64       `json:"mean_score"`
	Outcomes    []EvalOutcome `json:"outcomes"`
	TokenUsage  TokenUsage    `json:"token_usage"`
	EvaluatedAt time.Time     `json:"evaluated_at"`
}
