package domain

import "time"

type SliceStatus string

const (
	SlicePending   SliceStatus = "pending"
	SliceRunning   SliceStatus = "running"
	SliceCompleted SliceStatus = "completed"
	SliceFailed    SliceStatus = "failed"
)

type ContextSlice struct {
	ID                 string      `json:"id"`
	Title              string      `json:"title"`
	Description        string      `json:"description,omitempty"`
	OwnedPaths         []string    `json:"owned_paths"`
	ReadOnlyPaths      []string    `json:"read_only_paths,omitempty"`
	DependsOn          []string    `json:"depends_on,omitempty"`
	AcceptanceCriteria []string    `json:"acceptance_criteria"`
	Status             SliceStatus `json:"status"`
	Branch             string      `json:"branch,omitempty"`
	WorktreePath       string      `json:"worktree_path,omitempty"`
	CommitSHA          string      `json:"commit_sha,omitempty"`
	MergeCommitSHA     string      `json:"merge_commit_sha,omitempty"`
	Error              string      `json:"error,omitempty"`
}

type SlicePlan struct {
	Goal             string         `json:"goal"`
	ArchitectureSpec string         `json:"architecture_spec"`
	Slices           []ContextSlice `json:"slices"`
}

type ArtifactKind string

const (
	ArtifactCodebaseDigest ArtifactKind = "codebase_digest"
	ArtifactContract       ArtifactKind = "contract"
	ArtifactCommitProof    ArtifactKind = "commit_proof"
	ArtifactVerification   ArtifactKind = "verification_bundle"
	ArtifactConflictFix    ArtifactKind = "conflict_resolution"
)

type ArtifactEnvelope struct {
	ID        string       `json:"id"`
	RunID     string       `json:"run_id"`
	SliceID   string       `json:"slice_id"`
	Kind      ArtifactKind `json:"kind"`
	Summary   string       `json:"summary"`
	Payload   any          `json:"payload,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
}

type OrchestratorState struct {
	RunID             string         `json:"run_id"`
	Goal              GoalInput      `json:"goal"`
	IntegrationBranch string         `json:"integration_branch"`
	Phase             RunPhase       `json:"phase"`
	CodebaseDigest    string         `json:"codebase_digest,omitempty"`
	Plan              SlicePlan      `json:"plan"`
	CumulativeUsage   TokenUsage     `json:"cumulative_usage"`
	LastError         string         `json:"last_error,omitempty"`
	UpdatedAt         time.Time      `json:"updated_at"`
}
