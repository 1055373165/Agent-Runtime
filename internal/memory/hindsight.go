package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"anvil.dev/anvil/internal/domain"
)

type HindsightAdapter struct {
	baseURL string
	token   string
	client  *http.Client
}

func (*HindsightAdapter) Name() string {
	return "hindsight"
}

func (h *HindsightAdapter) Retain(ctx context.Context, bankID string, entry domain.MemoryEntry) (domain.MemoryEntry, error) {
	bank := sanitizeBankID(bankID)
	endpoint := fmt.Sprintf("%s/v1/default/banks/%s/memories", h.baseURL, url.PathEscape(bank))
	payload := map[string]any{
		"items": []map[string]any{
			{
				"content": entry.Content,
				"context": string(normalizeNetwork(entry.Network)),
				"metadata": map[string]any{
					"scope_paths": entry.ScopePaths,
					"entities":    entry.Entities,
					"source_run":  entry.SourceRun,
					"confidence":  clampConfidence(entry.Confidence),
				},
			},
		},
	}

	if _, err := h.doJSON(ctx, http.MethodPost, endpoint, payload); err != nil {
		return domain.MemoryEntry{}, fmt.Errorf("hindsight retain: %w", err)
	}

	entry.BankID = bank
	entry.Network = normalizeNetwork(entry.Network)
	entry.Confidence = clampConfidence(entry.Confidence)
	entry.UpdatedAt = time.Now().UTC()
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = entry.UpdatedAt
	}
	return entry, nil
}

func (h *HindsightAdapter) Recall(ctx context.Context, bankID string, query domain.MemoryQuery) ([]domain.MemoryEntry, error) {
	bank := sanitizeBankID(bankID)
	endpoint := fmt.Sprintf("%s/v1/default/banks/%s/memories/recall", h.baseURL, url.PathEscape(bank))
	topK := query.TopK
	if topK <= 0 {
		topK = defaultTopK
	}
	payload := map[string]any{
		"query": query.Text,
		"limit": topK,
	}
	if len(query.Networks) > 0 {
		types := make([]string, len(query.Networks))
		for i, n := range query.Networks {
			types[i] = string(normalizeNetwork(n))
		}
		payload["types"] = types
	}

	raw, err := h.doJSON(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, fmt.Errorf("hindsight recall: %w", err)
	}

	var resp struct {
		Results []struct {
			ID         string         `json:"id"`
			Text       string         `json:"text"`
			Content    string         `json:"content"`
			Type       string         `json:"type"`
			Confidence float64        `json:"confidence"`
			Metadata   map[string]any `json:"metadata"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode hindsight recall: %w", err)
	}

	out := make([]domain.MemoryEntry, 0, len(resp.Results))
	for _, r := range resp.Results {
		text := strings.TrimSpace(r.Text)
		if text == "" {
			text = strings.TrimSpace(r.Content)
		}
		out = append(out, domain.MemoryEntry{
			ID:         r.ID,
			BankID:     bank,
			Network:    normalizeNetwork(domain.MemoryNetwork(r.Type)),
			Content:    text,
			Confidence: clampConfidence(r.Confidence),
		})
	}
	return out, nil
}

func (h *HindsightAdapter) Reflect(ctx context.Context, bankID string, topic string) (domain.ReflectionResult, error) {
	bank := sanitizeBankID(bankID)
	endpoint := fmt.Sprintf("%s/v1/default/banks/%s/reflect", h.baseURL, url.PathEscape(bank))
	payload := map[string]any{
		"query": topic,
	}
	raw, err := h.doJSON(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return domain.ReflectionResult{}, fmt.Errorf("hindsight reflect: %w", err)
	}

	var resp struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &resp)

	res := domain.ReflectionResult{
		BankID:      bank,
		Topic:       topic,
		ReflectedAt: time.Now().UTC(),
	}
	if strings.TrimSpace(resp.Text) != "" {
		res.Synthesized = []domain.MemoryEntry{
			{
				BankID:     bank,
				Network:    domain.MemoryMentalModel,
				Content:    strings.TrimSpace(resp.Text),
				Confidence: 0.85,
			},
		}
	}
	return res, nil
}

func (h *HindsightAdapter) List(ctx context.Context, bankID string, network domain.MemoryNetwork) ([]domain.MemoryEntry, error) {
	var nets []domain.MemoryNetwork
	if network != "" {
		nets = []domain.MemoryNetwork{network}
	}
	return h.Recall(ctx, bankID, domain.MemoryQuery{
		Text:     "*",
		Networks: nets,
		TopK:     50,
	})
}

func (*HindsightAdapter) Prune(_ context.Context, _ string, _ float64, _ int) (int, error) {
	return 0, errors.New("prune is managed server-side by the Hindsight service")
}

func (h *HindsightAdapter) doJSON(ctx context.Context, method string, endpoint string, payload any) ([]byte, error) {
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return respBytes, fmt.Errorf("http status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return respBytes, nil
}
