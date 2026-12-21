package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"anvil.dev/anvil/internal/domain"
)

type AnthropicConfig struct {
	APIKey     string
	BaseURL    string
	Version    string
	HTTPClient *http.Client
	Retry      RetryPolicy
}

type AnthropicClient struct {
	apiKey  string
	baseURL string
	version string
	client  *http.Client
	retry   RetryPolicy
}

func NewAnthropicClient(cfg AnthropicConfig) *AnthropicClient {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	version := cfg.Version
	if version == "" {
		version = "2023-06-01"
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = newDefaultHTTPClient()
	}
	retry := cfg.Retry
	if retry.MaxAttempts == 0 {
		retry = DefaultRetryPolicy()
	}
	return &AnthropicClient{
		apiKey:  cfg.APIKey,
		baseURL: baseURL,
		version: version,
		client:  httpClient,
		retry:   retry,
	}
}

func (c *AnthropicClient) Name() string {
	return "anthropic"
}

func (c *AnthropicClient) Stream(ctx context.Context, req Request, onEvent StreamHandler) (Response, error) {
	return doWithRetry(ctx, c.retry, func(callCtx context.Context) (Response, error) {
		return c.streamOnce(callCtx, req, onEvent)
	})
}

func (c *AnthropicClient) streamOnce(ctx context.Context, req Request, onEvent StreamHandler) (Response, error) {
	start := time.Now()
	bodyBytes, err := buildAnthropicBody(req)
	if err != nil {
		return Response{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/messages", bytes.NewReader(bodyBytes))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("x-api-key", c.apiKey)
	httpReq.Header.Set("anthropic-version", c.version)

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

	parsed, err := parseAnthropicSSE(httpResp.Body, onEvent)
	if err != nil {
		return Response{}, err
	}
	parsed.LatencyMS = time.Since(start).Milliseconds()
	return parsed, nil
}

type anthropicCacheControl struct {
	Type string `json:"type"`
}

type anthropicSystemBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicTool struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description"`
	InputSchema  json.RawMessage        `json:"input_schema"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func buildAnthropicBody(req Request) ([]byte, error) {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	payload := map[string]any{
		"model":      req.Model,
		"max_tokens": maxTokens,
		"stream":     true,
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if req.SystemPrompt != "" {
		block := anthropicSystemBlock{Type: "text", Text: req.SystemPrompt}
		if req.EnableCaching {
			block.CacheControl = &anthropicCacheControl{Type: "ephemeral"}
		}
		payload["system"] = []anthropicSystemBlock{block}
	}
	if len(req.Tools) > 0 {
		tools := make([]anthropicTool, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = anthropicTool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.InputSchema,
			}
		}
		if req.EnableCaching {
			tools[len(tools)-1].CacheControl = &anthropicCacheControl{Type: "ephemeral"}
		}
		payload["tools"] = tools
	}

	msgs := make([]anthropicMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case domain.RoleUser:
			if len(m.Images) == 0 {
				msgs = append(msgs, anthropicMessage{Role: "user", Content: m.Text})
			} else {
				blocks := make([]map[string]any, 0, len(m.Images)+1)
				for _, img := range m.Images {
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": img.MediaType,
							"data":       img.Base64Data,
						},
					})
				}
				if m.Text != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": m.Text})
				}
				msgs = append(msgs, anthropicMessage{Role: "user", Content: blocks})
			}
		case domain.RoleAssistant:
			blocks := make([]map[string]any, 0, 1+len(m.ToolCalls))
			if m.Text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Text})
			}
			for _, tc := range m.ToolCalls {
				var inputObj any = map[string]any{}
				if len(tc.Arguments) > 0 {
					_ = json.Unmarshal(tc.Arguments, &inputObj)
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": inputObj,
				})
			}
			msgs = append(msgs, anthropicMessage{Role: "assistant", Content: blocks})
		case domain.RoleTool:
			blocks := make([]map[string]any, 0, len(m.ToolResults))
			for _, tr := range m.ToolResults {
				blocks = append(blocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": tr.ToolCallID,
					"content":     tr.Content,
					"is_error":    tr.IsError,
				})
			}
			msgs = append(msgs, anthropicMessage{Role: "user", Content: blocks})
		}
	}
	payload["messages"] = msgs
	return json.Marshal(payload)
}

func parseAnthropicSSE(r io.Reader, onEvent StreamHandler) (Response, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var textBuf strings.Builder
	type pendingTool struct {
		id      string
		name    string
		jsonBuf strings.Builder
	}
	activeTools := make(map[int]*pendingTool)
	toolOrder := make([]int, 0)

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

		var ev struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message *struct {
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ContentBlock *struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta *struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage *struct {
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			return Response{}, fmt.Errorf("decode anthropic sse: %w", err)
		}

		switch ev.Type {
		case "error":
			msg := raw
			if ev.Error != nil && ev.Error.Message != "" {
				msg = ev.Error.Type + ": " + ev.Error.Message
			}
			return Response{}, &HTTPStatusError{StatusCode: 529, Body: msg}
		case "message_start":
			if ev.Message != nil {
				usage.InputTokens = ev.Message.Usage.InputTokens
				usage.OutputTokens = ev.Message.Usage.OutputTokens
				usage.CacheReadTokens = ev.Message.Usage.CacheReadInputTokens
				usage.CacheWriteTokens = ev.Message.Usage.CacheCreationInputTokens
			}
		case "content_block_start":
			if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
				activeTools[ev.Index] = &pendingTool{
					id:   ev.ContentBlock.ID,
					name: ev.ContentBlock.Name,
				}
				toolOrder = append(toolOrder, ev.Index)
			}
		case "content_block_delta":
			if ev.Delta == nil {
				continue
			}
			switch ev.Delta.Type {
			case "text_delta":
				textBuf.WriteString(ev.Delta.Text)
				if onEvent != nil {
					onEvent(StreamEvent{TextDelta: ev.Delta.Text})
				}
			case "input_json_delta":
				if pt, ok := activeTools[ev.Index]; ok {
					pt.jsonBuf.WriteString(ev.Delta.PartialJSON)
				}
				if onEvent != nil {
					onEvent(StreamEvent{ToolDelta: ev.Delta.PartialJSON})
				}
			}
		case "message_delta":
			if ev.Delta != nil && ev.Delta.StopReason != "" {
				stopReason = mapAnthropicStopReason(ev.Delta.StopReason)
			}
			if ev.Usage != nil && ev.Usage.OutputTokens > 0 {
				usage.OutputTokens = ev.Usage.OutputTokens
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Response{}, err
	}

	toolCalls := make([]domain.ToolCall, 0, len(toolOrder))
	for _, idx := range toolOrder {
		pt := activeTools[idx]
		rawArgs := strings.TrimSpace(pt.jsonBuf.String())
		if rawArgs == "" {
			rawArgs = "{}"
		}
		toolCalls = append(toolCalls, domain.ToolCall{
			ID:        pt.id,
			Name:      pt.name,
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

func mapAnthropicStopReason(s string) domain.StopReason {
	switch s {
	case "tool_use":
		return domain.StopReasonToolUse
	case "max_tokens":
		return domain.StopReasonMaxTokens
	default:
		return domain.StopReasonEndTurn
	}
}
