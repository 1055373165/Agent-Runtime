package memory

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/provider"
)

const (
	rrfConstant          = 60.0
	compiledMaxLines     = 190
	compiledMaxBytes     = 24 * 1024
	defaultTopK          = 8
)

type cachedBank struct {
	modTime time.Time
	size    int64
	entries []domain.MemoryEntry
}

type LocalBackend struct {
	mu            sync.Mutex
	workspaceRoot string
	provider      provider.Client
	reflectModel  string
	cache         map[string]cachedBank
}

func NewLocalBackend(workspaceRoot string, client provider.Client, reflectModel string) *LocalBackend {
	return &LocalBackend{
		workspaceRoot: workspaceRoot,
		provider:      client,
		reflectModel:  strings.TrimSpace(reflectModel),
		cache:         make(map[string]cachedBank),
	}
}

func (*LocalBackend) Name() string {
	return "local"
}

func (b *LocalBackend) Retain(_ context.Context, bankID string, entry domain.MemoryEntry) (domain.MemoryEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	content := strings.TrimSpace(entry.Content)
	if content == "" {
		return domain.MemoryEntry{}, errors.New("memory content must not be empty")
	}
	bank := sanitizeBankID(bankID)
	net := normalizeNetwork(entry.Network)
	conf := clampConfidence(entry.Confidence)
	now := time.Now().UTC()

	entries, err := b.loadLocked(bank)
	if err != nil {
		return domain.MemoryEntry{}, err
	}

	normContent := normalizeKey(content)
	for i := range entries {
		if entries[i].Network == net && normalizeKey(entries[i].Content) == normContent {
			entries[i].HitCount++
			entries[i].Confidence = clampConfidence(math.Max(entries[i].Confidence, conf) + 0.05)
			entries[i].ScopePaths = mergeUniqueStrings(entries[i].ScopePaths, entry.ScopePaths)
			entries[i].Entities = mergeUniqueStrings(entries[i].Entities, entry.Entities)
			if entry.SourceRun != "" {
				entries[i].SourceRun = entry.SourceRun
			}
			entries[i].UpdatedAt = now
			if err := b.saveLocked(bank, entries); err != nil {
				return domain.MemoryEntry{}, err
			}
			if net == domain.MemoryMentalModel || net == domain.MemoryWorld {
				_, _ = b.compileL0Locked(bank, entries)
			}
			return entries[i], nil
		}
	}

	created := domain.MemoryEntry{
		ID:         fmt.Sprintf("mem-%04d", nextSequenceID(entries)),
		BankID:     bank,
		Network:    net,
		Content:    content,
		ScopePaths: mergeUniqueStrings(nil, entry.ScopePaths),
		Entities:   mergeUniqueStrings(nil, entry.Entities),
		SourceRun:  strings.TrimSpace(entry.SourceRun),
		Confidence: conf,
		HitCount:   1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	entries = append(entries, created)
	if err := b.saveLocked(bank, entries); err != nil {
		return domain.MemoryEntry{}, err
	}
	if net == domain.MemoryMentalModel || net == domain.MemoryWorld {
		_, _ = b.compileL0Locked(bank, entries)
	}
	return created, nil
}

func (b *LocalBackend) Recall(_ context.Context, bankID string, query domain.MemoryQuery) ([]domain.MemoryEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	bank := sanitizeBankID(bankID)
	entries, err := b.loadLocked(bank)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}

	allowedNet := make(map[domain.MemoryNetwork]struct{}, len(query.Networks))
	for _, n := range query.Networks {
		allowedNet[normalizeNetwork(n)] = struct{}{}
	}

	var candidates []domain.MemoryEntry
	for _, e := range entries {
		if len(allowedNet) > 0 {
			if _, ok := allowedNet[e.Network]; !ok {
				continue
			}
		}
		candidates = append(candidates, e)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	topK := query.TopK
	if topK <= 0 {
		topK = defaultTopK
	}

	queryTokens := tokenize(query.Text)
	kwScores := make([]float64, len(candidates))
	scopeScores := make([]float64, len(candidates))
	recencyScores := make([]float64, len(candidates))
	confScores := make([]float64, len(candidates))

	now := time.Now().UTC()
	for i, c := range candidates {
		kwScores[i] = keywordOverlapScore(queryTokens, c)
		scopeScores[i] = scopeEntityAffinityScore(query.ScopePaths, query.Entities, c)
		ageHours := math.Max(0, now.Sub(c.UpdatedAt).Hours())
		recencyScores[i] = 1.0 / (1.0 + ageHours/72.0)
		confScores[i] = c.Confidence * networkWeight(c.Network)
	}

	kwRank := rankDescending(kwScores)
	scopeRank := rankDescending(scopeScores)
	recencyRank := rankDescending(recencyScores)
	confRank := rankDescending(confScores)

	type scored struct {
		entry domain.MemoryEntry
		score float64
	}
	fused := make([]scored, 0, len(candidates))
	for i, c := range candidates {
		if len(queryTokens) > 0 && len(query.ScopePaths) == 0 && len(query.Entities) == 0 && kwScores[i] == 0 {
			continue
		}
		rrf := 0.0
		if kwScores[i] > 0 {
			rrf += 2.0 / (rrfConstant + float64(kwRank[i]+1))
		}
		if scopeScores[i] > 0 {
			rrf += 1.8 / (rrfConstant + float64(scopeRank[i]+1))
		}
		rrf += 0.7 / (rrfConstant + float64(recencyRank[i]+1))
		rrf += 0.9 / (rrfConstant + float64(confRank[i]+1))
		fused = append(fused, scored{entry: c, score: rrf})
	}

	sort.Slice(fused, func(i, j int) bool {
		if fused[i].score != fused[j].score {
			return fused[i].score > fused[j].score
		}
		return fused[i].entry.UpdatedAt.After(fused[j].entry.UpdatedAt)
	})

	if len(fused) > topK {
		fused = fused[:topK]
	}
	out := make([]domain.MemoryEntry, len(fused))
	for i, item := range fused {
		out[i] = item.entry
	}
	return out, nil
}

func (b *LocalBackend) Reflect(ctx context.Context, bankID string, topic string) (domain.ReflectionResult, error) {
	bank := sanitizeBankID(bankID)

	b.mu.Lock()
	entries, err := b.loadLocked(bank)
	b.mu.Unlock()
	if err != nil {
		return domain.ReflectionResult{}, err
	}

	var experiences []domain.MemoryEntry
	var existingModels []domain.MemoryEntry
	for _, e := range entries {
		switch e.Network {
		case domain.MemoryExperience:
			experiences = append(experiences, e)
		case domain.MemoryMentalModel:
			existingModels = append(existingModels, e)
		}
	}

	res := domain.ReflectionResult{
		BankID:      bank,
		Topic:       strings.TrimSpace(topic),
		ReflectedAt: time.Now().UTC(),
	}

	var candidateModels []domain.MemoryEntry
	if b.provider != nil && b.reflectModel != "" && len(experiences) > 0 {
		models, usage, llmErr := reflectWithLLM(ctx, b.provider, b.reflectModel, topic, experiences, existingModels)
		res.TokenUsage.Add(usage)
		if llmErr != nil {
			return res, llmErr
		}
		candidateModels = models
	} else {
		candidateModels = deterministicConsolidate(experiences)
	}

	for _, m := range candidateModels {
		saved, retainErr := b.Retain(ctx, bank, m)
		if retainErr == nil {
			res.Synthesized = append(res.Synthesized, saved)
		}
	}

	b.mu.Lock()
	refreshed, loadErr := b.loadLocked(bank)
	if loadErr == nil {
		if compiled, compErr := b.compileL0Locked(bank, refreshed); compErr == nil {
			res.CompiledPath = compiled
		}
	}
	b.mu.Unlock()

	return res, nil
}

func (b *LocalBackend) List(_ context.Context, bankID string, network domain.MemoryNetwork) ([]domain.MemoryEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	entries, err := b.loadLocked(sanitizeBankID(bankID))
	if err != nil {
		return nil, err
	}
	if network == "" {
		return entries, nil
	}
	target := normalizeNetwork(network)
	var out []domain.MemoryEntry
	for _, e := range entries {
		if e.Network == target {
			out = append(out, e)
		}
	}
	return out, nil
}

func (b *LocalBackend) Prune(_ context.Context, bankID string, minConfidence float64, maxEntries int) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	bank := sanitizeBankID(bankID)
	entries, err := b.loadLocked(bank)
	if err != nil {
		return 0, err
	}

	var kept []domain.MemoryEntry
	for _, e := range entries {
		if minConfidence > 0 && e.Confidence < minConfidence {
			continue
		}
		kept = append(kept, e)
	}

	if maxEntries > 0 && len(kept) > maxEntries {
		sort.Slice(kept, func(i, j int) bool {
			wi := kept[i].Confidence * networkWeight(kept[i].Network)
			wj := kept[j].Confidence * networkWeight(kept[j].Network)
			if wi != wj {
				return wi > wj
			}
			return kept[i].UpdatedAt.After(kept[j].UpdatedAt)
		})
		kept = kept[:maxEntries]
	}

	removed := len(entries) - len(kept)
	if err := b.saveLocked(bank, kept); err != nil {
		return 0, err
	}
	_, _ = b.compileL0Locked(bank, kept)
	return removed, nil
}

func (b *LocalBackend) entriesPath(bank string) string {
	return filepath.Join(b.workspaceRoot, ".anvil", "memory", bank, "entries.jsonl")
}

func (b *LocalBackend) loadLocked(bank string) ([]domain.MemoryEntry, error) {
	path := b.entriesPath(bank)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		delete(b.cache, bank)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat memory bank %s: %w", bank, err)
	}
	if b.cache != nil {
		if hit, ok := b.cache[bank]; ok && hit.size == info.Size() && hit.modTime.Equal(info.ModTime()) {
			return cloneMemoryEntries(hit.entries), nil
		}
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open memory bank %s: %w", bank, err)
	}
	defer f.Close()

	var entries []domain.MemoryEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var e domain.MemoryEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("decode memory entry: %w", err)
		}
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if b.cache == nil {
		b.cache = make(map[string]cachedBank)
	}
	b.cache[bank] = cachedBank{
		modTime: info.ModTime(),
		size:    info.Size(),
		entries: cloneMemoryEntries(entries),
	}
	return entries, nil
}

func (b *LocalBackend) saveLocked(bank string, entries []domain.MemoryEntry) error {
	path := b.entriesPath(bank)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	var buf strings.Builder
	for _, e := range entries {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}

	if err := syncAtomicWrite(path, []byte(buf.String())); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil {
		if b.cache == nil {
			b.cache = make(map[string]cachedBank)
		}
		b.cache[bank] = cachedBank{
			modTime: info.ModTime(),
			size:    info.Size(),
			entries: cloneMemoryEntries(entries),
		}
	} else {
		delete(b.cache, bank)
	}
	return nil
}

func cloneMemoryEntries(src []domain.MemoryEntry) []domain.MemoryEntry {
	if len(src) == 0 {
		return nil
	}
	out := make([]domain.MemoryEntry, len(src))
	for i, e := range src {
		cp := e
		if len(e.ScopePaths) > 0 {
			cp.ScopePaths = append([]string(nil), e.ScopePaths...)
		}
		if len(e.Entities) > 0 {
			cp.Entities = append([]string(nil), e.Entities...)
		}
		out[i] = cp
	}
	return out
}

func syncAtomicWrite(target string, data []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d", target, time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (b *LocalBackend) compileL0Locked(bank string, entries []domain.MemoryEntry) (string, error) {
	var selected []domain.MemoryEntry
	for _, e := range entries {
		if e.Network == domain.MemoryMentalModel || e.Network == domain.MemoryWorld || e.Network == domain.MemoryObservation {
			selected = append(selected, e)
		}
	}
	sort.Slice(selected, func(i, j int) bool {
		wi := selected[i].Confidence * networkWeight(selected[i].Network)
		wj := selected[j].Confidence * networkWeight(selected[j].Network)
		if wi != wj {
			return wi > wj
		}
		return selected[i].UpdatedAt.After(selected[j].UpdatedAt)
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "# Compiled Repository Memory (bank=%s)\n\n", bank)
	lineCount := 2
	for _, e := range selected {
		scopeSuffix := ""
		if len(e.ScopePaths) > 0 {
			scopeSuffix = fmt.Sprintf(" [scope: %s]", strings.Join(e.ScopePaths, ", "))
		}
		line := fmt.Sprintf("- [%s | conf=%.2f]%s %s\n", e.Network, e.Confidence, scopeSuffix, strings.ReplaceAll(e.Content, "\n", " "))
		if lineCount+1 > compiledMaxLines || sb.Len()+len(line) > compiledMaxBytes {
			break
		}
		sb.WriteString(line)
		lineCount++
	}

	outPath := filepath.Join(b.workspaceRoot, ".anvil", "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	tmpErr := syncAtomicWrite(outPath, []byte(sb.String()))
	if tmpErr != nil {
		return "", tmpErr
	}
	return outPath, nil
}

func reflectWithLLM(
	ctx context.Context,
	client provider.Client,
	model string,
	topic string,
	experiences []domain.MemoryEntry,
	existingModels []domain.MemoryEntry,
) ([]domain.MemoryEntry, domain.TokenUsage, error) {
	sys := `You are a Cognitive Memory Reflector. Synthesize recurring tool/policy/review failures and engineering experiences into 1-3 crisp, reusable mental_model rules so future coding runs avoid repeating mistakes. Return ONLY JSON: {"lessons":[{"content":"actionable rule","scope_paths":["optional/path"],"entities":["keyword"],"confidence":0.85}]}.`

	var prompt strings.Builder
	if strings.TrimSpace(topic) != "" {
		fmt.Fprintf(&prompt, "Focus Topic: %s\n\n", topic)
	}
	prompt.WriteString("Recent Experiences:\n")
	start := 0
	if len(experiences) > 20 {
		start = len(experiences) - 20
	}
	for _, e := range experiences[start:] {
		fmt.Fprintf(&prompt, "- [%s | scope=%v] %s\n", e.ID, e.ScopePaths, e.Content)
	}
	if len(existingModels) > 0 {
		prompt.WriteString("\nExisting Mental Models (avoid duplicates; reinforce or refine only when needed):\n")
		for _, m := range existingModels {
			fmt.Fprintf(&prompt, "- [conf=%.2f] %s\n", m.Confidence, m.Content)
		}
	}

	resp, err := client.Stream(ctx, provider.Request{
		Model:        model,
		SystemPrompt: sys,
		Messages:     []domain.Message{{Role: domain.RoleUser, Text: prompt.String(), Timestamp: time.Now().UTC()}},
		MaxTokens:    1024,
	}, nil)
	if err != nil {
		return nil, domain.TokenUsage{}, fmt.Errorf("memory reflection llm call: %w", err)
	}

	jsonBody, err := extractJSONObject(resp.Message.Text)
	if err != nil {
		return nil, resp.Usage, err
	}
	var parsed struct {
		Lessons []struct {
			Content    string   `json:"content"`
			ScopePaths []string `json:"scope_paths"`
			Entities   []string `json:"entities"`
			Confidence float64  `json:"confidence"`
		} `json:"lessons"`
	}
	if err := json.Unmarshal([]byte(jsonBody), &parsed); err != nil {
		return nil, resp.Usage, err
	}

	var out []domain.MemoryEntry
	for _, l := range parsed.Lessons {
		if strings.TrimSpace(l.Content) == "" {
			continue
		}
		out = append(out, domain.MemoryEntry{
			Network:    domain.MemoryMentalModel,
			Content:    strings.TrimSpace(l.Content),
			ScopePaths: l.ScopePaths,
			Entities:   l.Entities,
			Confidence: clampConfidence(l.Confidence),
		})
	}
	return out, resp.Usage, nil
}

func deterministicConsolidate(experiences []domain.MemoryEntry) []domain.MemoryEntry {
	var out []domain.MemoryEntry
	for _, e := range experiences {
		if e.HitCount >= 2 || e.Confidence >= 0.75 {
			out = append(out, domain.MemoryEntry{
				Network:    domain.MemoryObservation,
				Content:    e.Content,
				ScopePaths: e.ScopePaths,
				Entities:   e.Entities,
				Confidence: clampConfidence(e.Confidence),
			})
		}
	}
	return out
}

func keywordOverlapScore(queryTokens []string, entry domain.MemoryEntry) float64 {
	if len(queryTokens) == 0 {
		return 0
	}
	docTokens := make(map[string]int)
	for _, tok := range tokenize(entry.Content) {
		docTokens[tok]++
	}
	for _, ent := range entry.Entities {
		for _, tok := range tokenize(ent) {
			docTokens[tok] += 2
		}
	}
	for _, sp := range entry.ScopePaths {
		for _, tok := range tokenize(sp) {
			docTokens[tok] += 2
		}
	}
	score := 0.0
	for _, qt := range queryTokens {
		if freq, ok := docTokens[qt]; ok {
			score += 1.0 + math.Log1p(float64(freq))
		}
	}
	return score
}

func scopeEntityAffinityScore(queryPaths []string, queryEntities []string, entry domain.MemoryEntry) float64 {
	score := 0.0
	for _, qp := range queryPaths {
		nq := strings.Trim(filepath.ToSlash(strings.TrimSpace(qp)), "/")
		if nq == "" {
			continue
		}
		for _, ep := range entry.ScopePaths {
			ne := strings.Trim(filepath.ToSlash(strings.TrimSpace(ep)), "/")
			if ne == "" {
				continue
			}
			if nq == ne {
				score += 3.0
			} else if strings.HasPrefix(nq, ne+"/") || strings.HasPrefix(ne, nq+"/") {
				score += 2.0
			}
		}
	}

	entSet := make(map[string]struct{}, len(entry.Entities))
	for _, e := range entry.Entities {
		entSet[strings.ToLower(strings.TrimSpace(e))] = struct{}{}
	}
	for _, qe := range queryEntities {
		if _, ok := entSet[strings.ToLower(strings.TrimSpace(qe))]; ok {
			score += 2.5
		}
	}
	return score
}

func rankDescending(values []float64) []int {
	idx := make([]int, len(values))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		return values[idx[i]] > values[idx[j]]
	})
	ranks := make([]int, len(values))
	for rank, originalIdx := range idx {
		ranks[originalIdx] = rank
	}
	return ranks
}

func tokenize(s string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() >= 2 {
			tokens = append(tokens, cur.String())
		}
		cur.Reset()
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func normalizeNetwork(n domain.MemoryNetwork) domain.MemoryNetwork {
	switch domain.MemoryNetwork(strings.ToLower(strings.TrimSpace(string(n)))) {
	case domain.MemoryWorld:
		return domain.MemoryWorld
	case domain.MemoryExperience:
		return domain.MemoryExperience
	case domain.MemoryObservation:
		return domain.MemoryObservation
	case domain.MemoryMentalModel:
		return domain.MemoryMentalModel
	default:
		return domain.MemoryExperience
	}
}

func networkWeight(n domain.MemoryNetwork) float64 {
	switch n {
	case domain.MemoryMentalModel:
		return 1.25
	case domain.MemoryWorld:
		return 1.15
	case domain.MemoryObservation:
		return 1.05
	default:
		return 0.90
	}
}

func clampConfidence(c float64) float64 {
	if c <= 0 {
		return 0.75
	}
	if c < 0.1 {
		return 0.1
	}
	if c > 1.0 {
		return 1.0
	}
	return c
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func mergeUniqueStrings(base []string, extra []string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	var out []string
	for _, list := range [][]string{base, extra} {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

func nextSequenceID(entries []domain.MemoryEntry) int {
	return len(entries) + 1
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
		return "", errors.New("no JSON object found in reflector response")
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
	return "", errors.New("unterminated JSON object in reflector response")
}
