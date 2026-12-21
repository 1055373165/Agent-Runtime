package domain

import "time"

type MemoryNetwork string

const (
	MemoryWorld       MemoryNetwork = "world"
	MemoryExperience  MemoryNetwork = "experience"
	MemoryObservation MemoryNetwork = "observation"
	MemoryMentalModel MemoryNetwork = "mental_model"
)

type MemoryEntry struct {
	ID         string        `json:"id"`
	BankID     string        `json:"bank_id"`
	Network    MemoryNetwork `json:"network"`
	Content    string        `json:"content"`
	ScopePaths []string      `json:"scope_paths,omitempty"`
	Entities   []string      `json:"entities,omitempty"`
	SourceRun  string        `json:"source_run,omitempty"`
	Confidence float64       `json:"confidence"`
	HitCount   int           `json:"hit_count"`
	CreatedAt  time.Time     `json:"created_at"`
	UpdatedAt  time.Time     `json:"updated_at"`
}

type MemoryQuery struct {
	Text       string          `json:"text"`
	Networks   []MemoryNetwork `json:"networks,omitempty"`
	ScopePaths []string        `json:"scope_paths,omitempty"`
	Entities   []string        `json:"entities,omitempty"`
	TopK       int             `json:"top_k,omitempty"`
}

type ReflectionResult struct {
	BankID       string        `json:"bank_id"`
	Topic        string        `json:"topic"`
	Synthesized  []MemoryEntry `json:"synthesized,omitempty"`
	CompiledPath string        `json:"compiled_path,omitempty"`
	TokenUsage   TokenUsage    `json:"token_usage"`
	ReflectedAt  time.Time     `json:"reflected_at"`
}
