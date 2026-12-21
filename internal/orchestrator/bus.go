package orchestrator

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

type ArtifactBus struct {
	mu        sync.RWMutex
	runID     string
	filePath  string
	envelopes []domain.ArtifactEnvelope
}

func OpenArtifactBus(runDir string, runID string) (*ArtifactBus, error) {
	busDir := filepath.Join(runDir, "bus")
	if err := os.MkdirAll(busDir, 0o755); err != nil {
		return nil, fmt.Errorf("create artifact bus dir: %w", err)
	}
	filePath := filepath.Join(busDir, "artifacts.jsonl")
	bus := &ArtifactBus{
		runID:    runID,
		filePath: filePath,
	}
	if err := bus.reload(); err != nil {
		return nil, err
	}
	return bus, nil
}

func (b *ArtifactBus) Publish(sliceID string, kind domain.ArtifactKind, summary string, payload any) (domain.ArtifactEnvelope, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	env := domain.ArtifactEnvelope{
		ID:        fmt.Sprintf("art-%04d", len(b.envelopes)+1),
		RunID:     b.runID,
		SliceID:   sliceID,
		Kind:      kind,
		Summary:   strings.TrimSpace(summary),
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}

	line, err := json.Marshal(env)
	if err != nil {
		return domain.ArtifactEnvelope{}, fmt.Errorf("marshal artifact envelope: %w", err)
	}
	line = append(line, '\n')

	f, err := os.OpenFile(b.filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return domain.ArtifactEnvelope{}, fmt.Errorf("open artifact bus log: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(line); err != nil {
		return domain.ArtifactEnvelope{}, fmt.Errorf("append artifact envelope: %w", err)
	}

	b.envelopes = append(b.envelopes, env)
	return env, nil
}

func (b *ArtifactBus) ForSlices(sliceIDs []string) []domain.ArtifactEnvelope {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if len(sliceIDs) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(sliceIDs))
	for _, id := range sliceIDs {
		allowed[id] = struct{}{}
	}

	var out []domain.ArtifactEnvelope
	for _, env := range b.envelopes {
		if _, ok := allowed[env.SliceID]; ok {
			out = append(out, env)
		}
	}
	return out
}

func (b *ArtifactBus) All() []domain.ArtifactEnvelope {
	b.mu.RLock()
	defer b.mu.RUnlock()

	out := make([]domain.ArtifactEnvelope, len(b.envelopes))
	copy(out, b.envelopes)
	return out
}

func (b *ArtifactBus) FormatUpstreamContext(sliceIDs []string) string {
	envs := b.ForSlices(sliceIDs)
	if len(envs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Typed Upstream Contracts (Artifact Bus)\n")
	for _, env := range envs {
		fmt.Fprintf(&sb, "- [%s | slice=%s | kind=%s] %s\n", env.ID, env.SliceID, env.Kind, env.Summary)
	}
	return strings.TrimSpace(sb.String())
}

func (b *ArtifactBus) reload() error {
	f, err := os.Open(b.filePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open existing artifact bus: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var env domain.ArtifactEnvelope
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			return fmt.Errorf("decode artifact bus entry: %w", err)
		}
		b.envelopes = append(b.envelopes, env)
	}
	return scanner.Err()
}
