package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"anvil.dev/anvil/internal/domain"
)

func TestAnthropicSSEStreamingWithRetryAndCacheMetrics(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`data: {"type":"message_start","message":{"usage":{"input_tokens":1200,"cache_read_input_tokens":900,"cache_creation_input_tokens":300}}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Inspecting repo."}}`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"list_dir"}}`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\".\"}"}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`,
			`data: {"type":"message_stop"}`,
		}
		for _, ch := range chunks {
			_, _ = fmt.Fprintln(w, ch)
		}
	}))
	defer srv.Close()

	client := NewAnthropicClient(AnthropicConfig{
		APIKey:  "test-key",
		BaseURL: srv.URL,
		Retry:   RetryPolicy{MaxAttempts: 2, BaseDelay: 5 * time.Millisecond, MaxDelay: 20 * time.Millisecond},
	})

	resp, err := client.Stream(context.Background(), Request{
		Model:         "claude-sonnet-test",
		SystemPrompt:  "static prefix",
		EnableCaching: true,
		Messages:      []domain.Message{{Role: domain.RoleUser, Text: "list files"}},
	}, nil)
	if err != nil {
		t.Fatalf("anthropic stream error: %v", err)
	}
	if resp.StopReason != domain.StopReasonToolUse {
		t.Fatalf("expected tool_use stop reason, got %s", resp.StopReason)
	}
	if resp.Usage.CacheReadTokens != 900 || resp.Usage.OutputTokens != 42 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Name != "list_dir" {
		t.Fatalf("unexpected tool calls: %+v", resp.Message.ToolCalls)
	}
	var args map[string]string
	if err := json.Unmarshal(resp.Message.ToolCalls[0].Arguments, &args); err != nil || args["path"] != "." {
		t.Fatalf("unexpected tool args: %s", string(resp.Message.ToolCalls[0].Arguments))
	}
}

func TestOpenAICompatibleSSEStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`data: {"choices":[{"delta":{"content":"Checking "}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_9","function":{"name":"read_file","arguments":"{\"path\":\"go."}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"mod\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":500,"completion_tokens":30,"prompt_tokens_details":{"cached_tokens":400}}}`,
			`data: [DONE]`,
		}
		for _, ch := range chunks {
			_, _ = fmt.Fprintln(w, ch)
		}
	}))
	defer srv.Close()

	client := NewOpenAIClient(OpenAIConfig{
		APIKey:  "test-key",
		BaseURL: srv.URL,
	})

	resp, err := client.Stream(context.Background(), Request{
		Model:    "gpt-test",
		Messages: []domain.Message{{Role: domain.RoleUser, Text: "read go.mod"}},
	}, nil)
	if err != nil {
		t.Fatalf("openai stream error: %v", err)
	}
	if resp.StopReason != domain.StopReasonToolUse {
		t.Fatalf("expected tool_use, got %s", resp.StopReason)
	}
	if resp.Usage.CacheReadTokens != 400 || resp.Usage.InputTokens != 500 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "tc_9" {
		t.Fatalf("unexpected tool calls: %+v", resp.Message.ToolCalls)
	}
}

func TestMultimodalImageEncodingForAnthropicAndOpenAI(t *testing.T) {
	req := Request{
		Model: "vision-model",
		Messages: []domain.Message{
			{
				Role: domain.RoleUser,
				Text: "Fix this modal alignment",
				Images: []domain.ImageAttachment{
					{MediaType: "image/png", Base64Data: "iVBORw0KGgo="},
				},
			},
		},
	}

	anthBody, err := buildAnthropicBody(req)
	if err != nil {
		t.Fatalf("buildAnthropicBody: %v", err)
	}
	if !strings.Contains(string(anthBody), `"type":"image"`) || !strings.Contains(string(anthBody), `"media_type":"image/png"`) {
		t.Fatalf("expected Anthropic base64 image block, got: %s", string(anthBody))
	}

	oaiBody, err := buildOpenAIBody(req)
	if err != nil {
		t.Fatalf("buildOpenAIBody: %v", err)
	}
	if !strings.Contains(string(oaiBody), `"type":"image_url"`) || !strings.Contains(string(oaiBody), `data:image/png;base64,iVBORw0KGgo=`) {
		t.Fatalf("expected OpenAI image_url block, got: %s", string(oaiBody))
	}
}

func TestAnthropicSSEErrorFrameAndRetryAfter(t *testing.T) {
	if d := parseRetryAfter("2"); d != 2*time.Second {
		t.Fatalf("expected 2s retry-after, got %s", d)
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limit"}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 2 {
			_, _ = fmt.Fprintln(w, `data: {"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`)
			return
		}
		_, _ = fmt.Fprintln(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"recovered"}}`)
		_, _ = fmt.Fprintln(w, `data: {"type":"message_stop"}`)
	}))
	defer srv.Close()

	client := NewAnthropicClient(AnthropicConfig{
		APIKey:  "k",
		BaseURL: srv.URL,
		Retry:   RetryPolicy{MaxAttempts: 3, BaseDelay: 5 * time.Millisecond, MaxDelay: 20 * time.Millisecond},
	})
	resp, err := client.Stream(context.Background(), Request{Model: "m", Messages: []domain.Message{{Role: domain.RoleUser, Text: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("expected recovery after 429 and SSE error frame, got: %v", err)
	}
	if resp.Message.Text != "recovered" || attempts.Load() != 3 {
		t.Fatalf("unexpected response=%q attempts=%d", resp.Message.Text, attempts.Load())
	}

	_, err = parseAnthropicSSE(strings.NewReader(`data: {"type":"error","error":{"type":"overloaded_error","message":"busy"}}`+"\n"), nil)
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != 529 {
		t.Fatalf("expected 529 HTTPStatusError from SSE error frame, got: %v", err)
	}
}

func BenchmarkParseAnthropicSSE(b *testing.B) {
	stream := strings.Join([]string{
		`data: {"type":"message_start","message":{"usage":{"input_tokens":1200,"cache_read_input_tokens":900}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello world"}}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"read_file"}}`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"main.go\"}"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":32}}`,
		`data: {"type":"message_stop"}`,
	}, "\n")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := parseAnthropicSSE(strings.NewReader(stream), nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseOpenAISSE(b *testing.B) {
	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Checking "}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_1","function":{"name":"read_file","arguments":"{\"path\":\"go."}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"mod\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":500,"completion_tokens":30}}`,
		`data: [DONE]`,
	}, "\n")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := parseOpenAISSE(strings.NewReader(stream), nil); err != nil {
			b.Fatal(err)
		}
	}
}
