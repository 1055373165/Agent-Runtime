package domain

import (
	"encoding/json"
	"errors"
	"time"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type StopReason string

const (
	StopReasonEndTurn   StopReason = "end_turn"
	StopReasonToolUse   StopReason = "tool_use"
	StopReasonMaxTokens StopReason = "max_tokens"
	StopReasonError     StopReason = "error"
)

type RiskLevel string

const (
	RiskReadOnly       RiskLevel = "read_only"
	RiskWriteWorkspace RiskLevel = "write_workspace"
	RiskExecuteShell   RiskLevel = "execute_shell"
	RiskExternalNet    RiskLevel = "external_network"
)

type RunPhase string

const (
	PhaseIntake       RunPhase = "intake"
	PhaseInitializing RunPhase = "initializing"
	PhaseDeveloping   RunPhase = "developing"
	PhaseVerifying    RunPhase = "verifying"
	PhaseReviewing    RunPhase = "reviewing"
	PhaseCompleted    RunPhase = "completed"
	PhaseFailed       RunPhase = "failed"
)

type Attachment struct {
	Kind        string `json:"kind"`
	Location    string `json:"location"`
	Description string `json:"description,omitempty"`
}

type GoalInput struct {
	Goal        string       `json:"goal"`
	Workspace   string       `json:"workspace"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type ToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Risk        RiskLevel       `json:"risk"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error,omitempty"`
	Offloaded  string `json:"offloaded_path,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

type ImageAttachment struct {
	MediaType  string `json:"media_type"`
	Base64Data string `json:"base64_data"`
	SourcePath string `json:"source_path,omitempty"`
}

type Message struct {
	Role        Role              `json:"role"`
	Text        string            `json:"text,omitempty"`
	Images      []ImageAttachment `json:"images,omitempty"`
	ToolCalls   []ToolCall        `json:"tool_calls,omitempty"`
	ToolResults []ToolResult      `json:"tool_results,omitempty"`
	Compacted   bool              `json:"compacted,omitempty"`
	Timestamp   time.Time         `json:"timestamp"`
}

type TokenUsage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

func (u TokenUsage) Total() int {
	return u.InputTokens + u.OutputTokens
}

func (u *TokenUsage) Add(other TokenUsage) {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	u.CacheReadTokens += other.CacheReadTokens
	u.CacheWriteTokens += other.CacheWriteTokens
}

type FeatureItem struct {
	ID                 string   `json:"id"`
	Title              string   `json:"title"`
	AcceptanceCriteria []string `json:"acceptance_criteria"`
	Passes             bool     `json:"passes"`
	CommitSHA          string   `json:"commit_sha,omitempty"`
}

type FeatureLedger struct {
	Goal             string        `json:"goal"`
	ArchitectureSpec string        `json:"architecture_spec"`
	Features         []FeatureItem `json:"features"`
}

var ErrFeatureNotFound = errors.New("feature id not found in ledger")
var ErrFeatureRegression = errors.New("immutable ledger forbids reverting a passing feature without explicit reset")

func (l *FeatureLedger) MarkPassed(id string, commitSHA string) error {
	for i := range l.Features {
		if l.Features[i].ID == id {
			l.Features[i].Passes = true
			l.Features[i].CommitSHA = commitSHA
			return nil
		}
	}
	return ErrFeatureNotFound
}

func (l *FeatureLedger) NextPending() *FeatureItem {
	for i := range l.Features {
		if !l.Features[i].Passes {
			return &l.Features[i]
		}
	}
	return nil
}

func (l *FeatureLedger) AllPassed() bool {
	if len(l.Features) == 0 {
		return false
	}
	for _, f := range l.Features {
		if !f.Passes {
			return false
		}
	}
	return true
}

type Checkpoint struct {
	RunID             string     `json:"run_id"`
	Goal              GoalInput  `json:"goal"`
	Phase             RunPhase   `json:"phase"`
	Branch            string     `json:"branch,omitempty"`
	Step              int        `json:"step"`
	ActiveFeatureID   string     `json:"active_feature_id,omitempty"`
	Messages          []Message  `json:"messages"`
	CompactionSummary string     `json:"compaction_summary,omitempty"`
	CumulativeUsage   TokenUsage `json:"cumulative_usage"`
	LastError         string     `json:"last_error,omitempty"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type TranscriptEvent struct {
	Sequence  int64     `json:"seq"`
	Timestamp time.Time `json:"timestamp"`
	RunID     string    `json:"run_id"`
	Kind      string    `json:"kind"`
	Step      int       `json:"step"`
	Payload   any       `json:"payload"`
}

type PolicyViolation struct {
	Rule        string `json:"rule"`
	File        string `json:"file"`
	Line        int    `json:"line"`
	Message     string `json:"message"`
	Remediation string `json:"remediation"`
}

type PolicyReport struct {
	Passed     bool              `json:"passed"`
	CheckedAt  time.Time         `json:"checked_at"`
	FilesCount int               `json:"files_count"`
	Violations []PolicyViolation `json:"violations,omitempty"`
}

type VerificationCheck struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Passed     bool     `json:"passed"`
	DurationMS int64    `json:"duration_ms"`
	Summary    string   `json:"summary"`
	Artifacts  []string `json:"artifacts,omitempty"`
}

type VerificationBundle struct {
	RunID       string              `json:"run_id"`
	FeatureID   string              `json:"feature_id"`
	Passed      bool                `json:"passed"`
	GeneratedAt time.Time           `json:"generated_at"`
	Checks      []VerificationCheck `json:"checks"`
}

type ReviewVerdict struct {
	Approved bool     `json:"approved"`
	Summary  string   `json:"summary"`
	Issues   []string `json:"issues,omitempty"`
}
