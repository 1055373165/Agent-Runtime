package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"anvil.dev/anvil/internal/domain"
)

type RunStore struct {
	mu      sync.Mutex
	runDir  string
	runID   string
	nextSeq int64
}

func Open(baseDir string, runID string) (*RunStore, error) {
	if err := validateRunID(runID); err != nil {
		return nil, err
	}
	runDir := filepath.Join(baseDir, ".anvil", "runs", runID)
	for _, sub := range []string{"", "spec", "offload", "artifacts", "checkpoints"} {
		if err := os.MkdirAll(filepath.Join(runDir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("create run dir %s: %w", sub, err)
		}
	}

	seq, err := countTranscriptLines(filepath.Join(runDir, "transcript.jsonl"))
	if err != nil {
		return nil, err
	}

	return &RunStore{
		runDir:  runDir,
		runID:   runID,
		nextSeq: seq + 1,
	}, nil
}

func (s *RunStore) RunDir() string {
	return s.runDir
}

func (s *RunStore) RunID() string {
	return s.runID
}

func (s *RunStore) SaveCheckpoint(cp domain.Checkpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cp.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal checkpoint: %w", err)
	}
	if err := atomicWriteFile(filepath.Join(s.runDir, "checkpoint.json"), data); err != nil {
		return err
	}
	stepPath := filepath.Join(s.runDir, "checkpoints", fmt.Sprintf("step-%d.json", cp.Step))
	return atomicWriteFile(stepPath, data)
}

func (s *RunStore) ListStepSnapshots() ([]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(filepath.Join(s.runDir, "checkpoints"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var steps []int
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "step-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		rawNum := strings.TrimSuffix(strings.TrimPrefix(name, "step-"), ".json")
		if n, convErr := strconv.Atoi(rawNum); convErr == nil {
			steps = append(steps, n)
		}
	}
	sort.Ints(steps)
	return steps, nil
}

func (s *RunStore) RewindToStep(step int) (domain.Checkpoint, error) {
	s.mu.Lock()
	stepPath := filepath.Join(s.runDir, "checkpoints", fmt.Sprintf("step-%d.json", step))
	data, err := os.ReadFile(stepPath)
	if err != nil {
		s.mu.Unlock()
		return domain.Checkpoint{}, fmt.Errorf("read step %d snapshot: %w", step, err)
	}
	var cp domain.Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		s.mu.Unlock()
		return domain.Checkpoint{}, fmt.Errorf("unmarshal step %d snapshot: %w", step, err)
	}
	if cp.Phase == domain.PhaseFailed {
		cp.Phase = domain.PhaseDeveloping
	}
	cp.LastError = ""
	cp.UpdatedAt = time.Now().UTC()
	outData, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		s.mu.Unlock()
		return domain.Checkpoint{}, err
	}
	if err := atomicWriteFile(filepath.Join(s.runDir, "checkpoint.json"), outData); err != nil {
		s.mu.Unlock()
		return domain.Checkpoint{}, err
	}
	s.mu.Unlock()

	_ = s.AppendEvent("checkpoint_rewound", cp.Step, map[string]any{"target_step": step})
	return cp, nil
}

func (s *RunStore) LoadCheckpoint() (domain.Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(filepath.Join(s.runDir, "checkpoint.json"))
	if err != nil {
		return domain.Checkpoint{}, err
	}
	var cp domain.Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return domain.Checkpoint{}, fmt.Errorf("unmarshal checkpoint: %w", err)
	}
	return cp, nil
}

func (s *RunStore) AppendEvent(kind string, step int, payload any) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ev := domain.TranscriptEvent{
		Sequence:  s.nextSeq,
		Timestamp: time.Now().UTC(),
		RunID:     s.runID,
		Kind:      kind,
		Step:      step,
		Payload:   payload,
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal transcript event: %w", err)
	}
	line = append(line, '\n')

	path := filepath.Join(s.runDir, "transcript.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("write transcript: %w", err)
	}
	s.nextSeq++
	return nil
}

func (s *RunStore) SaveLedger(ledger domain.FeatureLedger) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := filepath.Join(s.runDir, "spec", "features.json")
	if existingBytes, err := os.ReadFile(path); err == nil {
		var existing domain.FeatureLedger
		if err := json.Unmarshal(existingBytes, &existing); err == nil {
			if err := validateMonotonicLedger(existing, ledger); err != nil {
				return err
			}
		}
	}

	data, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal ledger: %w", err)
	}
	return atomicWriteFile(path, data)
}

func (s *RunStore) LoadLedger() (domain.FeatureLedger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(filepath.Join(s.runDir, "spec", "features.json"))
	if err != nil {
		return domain.FeatureLedger{}, err
	}
	var ledger domain.FeatureLedger
	if err := json.Unmarshal(data, &ledger); err != nil {
		return domain.FeatureLedger{}, fmt.Errorf("unmarshal ledger: %w", err)
	}
	return ledger, nil
}

func (s *RunStore) WriteOffload(name string, content string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	safeName := filepath.Base(name)
	fullPath := filepath.Join(s.runDir, "offload", safeName)
	if err := atomicWriteFile(fullPath, []byte(content)); err != nil {
		return "", err
	}
	return fullPath, nil
}

func (s *RunStore) WriteArtifact(relName string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	safeName := filepath.Base(relName)
	fullPath := filepath.Join(s.runDir, "artifacts", safeName)
	if err := atomicWriteFile(fullPath, data); err != nil {
		return "", err
	}
	return fullPath, nil
}

func (s *RunStore) WriteSpec(relName string, data []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	safeName := filepath.Base(relName)
	fullPath := filepath.Join(s.runDir, "spec", safeName)
	if err := atomicWriteFile(fullPath, data); err != nil {
		return "", err
	}
	return fullPath, nil
}

func validateMonotonicLedger(prev domain.FeatureLedger, next domain.FeatureLedger) error {
	nextByID := make(map[string]domain.FeatureItem, len(next.Features))
	for _, f := range next.Features {
		nextByID[f.ID] = f
	}
	for _, oldF := range prev.Features {
		newF, ok := nextByID[oldF.ID]
		if !ok {
			return fmt.Errorf("immutable ledger violation: feature %q cannot be removed", oldF.ID)
		}
		if oldF.Passes && !newF.Passes {
			return fmt.Errorf("%w: %s", domain.ErrFeatureRegression, oldF.ID)
		}
	}
	return nil
}

func validateRunID(runID string) error {
	if strings.TrimSpace(runID) == "" {
		return errors.New("run id is required")
	}
	if strings.Contains(runID, "..") || strings.ContainsAny(runID, "/\\") {
		return fmt.Errorf("invalid run id %q: path traversal denied", runID)
	}
	return nil
}

func atomicWriteFile(target string, data []byte) error {
	tmpPath := fmt.Sprintf("%s.tmp.%d", target, time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("atomic rename: %w", err)
	}
	return nil
}

func countTranscriptLines(path string) (int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()

	var count int64
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		count++
	}
	return count, scanner.Err()
}
