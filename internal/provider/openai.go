package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"anvil.dev/anvil/internal/domain"
)

type OpenAIConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
	Retry      RetryPolicy
}

type OpenAIClient struct {
	apiKey  string
	baseURL string
	client  *http.Client
	retry   RetryPolicy
}

func NewOpenAIClient(cfg OpenAIConfig) *OpenAIClient {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = newDefaultHTTPClient()
	}
	retry := cfg.Retry
	if retry.MaxAttempts == 0 {
		retry = DefaultRetryPolicy()
	}
	return &OpenAIClient{
		apiKey:  cfg.APIKey,
		baseURL: baseURL,
		client:  httpClient,
		retry:   retry,
	}
}

func (c *OpenAIClient) Name() string {
	return "openai-compatible"
}

func (c *OpenAIClient) Stream(ctx context.Context, req Request, onEvent StreamHandler) (Response, error) {
	return doWithRetry(ctx, c.retry, func(callCtx context.Context) (Response, error) {
		return c.streamOnce(callCtx, req, onEvent)
	})
}

func (c *OpenAIClient) streamOnce(ctx context.Context, req Request, onEvent StreamHandler) (Response, error) {
	start := time.Now()
	bodyBytes, err := buildOpenAIBody(req)
	if err != nil {
		return Response{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	httpResp, err := c.client.Do(httpReq)
	if err != nil {
		return Response{}, err
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(httpResp.Body, 4096))
		return Response{}, &HTTPStatusError{
			StatusCode: httpResp.StatusCode,
			Body:       string(errBody),
			RetryAfter: parseRetryAfter(httpResp.Header.Get("Retry-After")),
		}
	}

	parsed, err := parseOpenAISSE(httpResp.Body, onEvent)
	if err != nil {
		return Response{}, err
	}
	parsed.LatencyMS = time.Since(start).Milliseconds()
	return parsed, nil
}

func buildOpenAIBody(req Request) ([]byte, error) {
	payload := map[string]any{
		"model":          req.Model,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}

	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  t.InputSchema,
				},
			}
		}
		payload["tools"] = tools
	}

	msgs := make([]map[string]any, 0, len(req.Messages)+1)
	if req.SystemPrompt != "" {
		msgs = append(msgs, map[string]any{
			"role":    "system",
			"content": req.SystemPrompt,
		})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case domain.RoleUser:
			if len(m.Images) == 0 {
				msgs = append(msgs, map[string]any{
					"role":    "user",
					"content": m.Text,
				})
			} else {
				parts := make([]map[string]any, 0, len(m.Images)+1)
				if m.Text != "" {
					parts = append(parts, map[string]any{
						"type": "text",
						"text": m.Text,
					})
				}
				for _, img := range m.Images {
					parts = append(parts, map[string]any{
						"type": "image_url",
						"image_url": map[string]any{
							"url": fmt.Sprintf("data:%s;base64,%s", img.MediaType, img.Base64Data),
						},
					})
				}
				msgs = append(msgs, map[string]any{
					"role":    "user",
					"content": parts,
				})
			}
		case domain.RoleAssistant:
			item := map[string]any{
				"role":    "assistant",
				"content": m.Text,
			}
			if len(m.ToolCalls) > 0 {
				tcs := make([]map[string]any, len(m.ToolCalls))
				for i, tc := range m.ToolCalls {
					tcs[i] = map[string]any{
						"id":   tc.ID,
						"type": "function",
						"function": map[string]any{
							"name":      tc.Name,
							"arguments": string(tc.Arguments),
						},
					}
				}
				item["tool_calls"] = tcs
			}
			msgs = append(msgs, item)
		case domain.RoleTool:
			for _, tr := range m.ToolResults {
				msgs = append(msgs, map[string]any{
					"role":         "tool",
					"tool_call_id": tr.ToolCallID,
					"content":      tr.Content,
				})
			}
		}
	}
	payload["messages"] = msgs
	return json.Marshal(payload)
}

func parseOpenAISSE(r io.Reader, onEvent StreamHandler) (Response, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var textBuf strings.Builder
	type pendingCall struct {
		id      string
		name    string
		argsBuf strings.Builder
	}
	callsByIdx := make(map[int]*pendingCall)
	var usage domain.TokenUsage
	stopReason := domain.StopReasonEndTurn

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}

		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
			return Response{}, fmt.Errorf("decode openai sse: %w", err)
		}

		if chunk.Usage != nil {
			usage.InputTokens = chunk.Usage.PromptTokens
			usage.OutputTokens = chunk.Usage.CompletionTokens
			if chunk.Usage.PromptTokensDetails != nil {
				usage.CacheReadTokens = chunk.Usage.PromptTokensDetails.CachedTokens
			}
		}

		for _, ch := range chunk.Choices {
			if ch.Delta.Content != "" {
				textBuf.WriteString(ch.Delta.Content)
				if onEvent != nil {
					onEvent(StreamEvent{TextDelta: ch.Delta.Content})
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				pc, ok := callsByIdx[tc.Index]
				if !ok {
					pc = &pendingCall{}
					callsByIdx[tc.Index] = pc
				}
				if tc.ID != "" {
					pc.id = tc.ID
				}
				if tc.Function.Name != "" {
					pc.name = tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					pc.argsBuf.WriteString(tc.Function.Arguments)
					if onEvent != nil {
						onEvent(StreamEvent{ToolDelta: tc.Function.Arguments})
					}
				}
			}
			if ch.FinishReason != "" {
				stopReason = mapOpenAIFinishReason(ch.FinishReason)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Response{}, err
	}

	indices := make([]int, 0, len(callsByIdx))
	for idx := range callsByIdx {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	toolCalls := make([]domain.ToolCall, 0, len(indices))
	for _, idx := range indices {
		pc := callsByIdx[idx]
		rawArgs := strings.TrimSpace(pc.argsBuf.String())
		if rawArgs == "" {
			rawArgs = "{}"
		}
		toolCalls = append(toolCalls, domain.ToolCall{
			ID:        pc.id,
			Name:      pc.name,
			Arguments: json.RawMessage(rawArgs),
		})
	}
	if len(toolCalls) > 0 {
		stopReason = domain.StopReasonToolUse
	}

	return Response{
		Message: domain.Message{
			Role:      domain.RoleAssistant,
			Text:      textBuf.String(),
			ToolCalls: toolCalls,
			Timestamp: time.Now().UTC(),
		},
		StopReason: stopReason,
		Usage:      usage,
	}, nil
}

func mapOpenAIFinishReason(r string) domain.StopReason {
	switch r {
	case "tool_calls":
		return domain.StopReasonToolUse
	case "length":
		return domain.StopReasonMaxTokens
	default:
		return domain.StopReasonEndTurn
	}
}
