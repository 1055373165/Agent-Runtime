package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

type StreamEvent struct {
	TextDelta string
	ToolDelta string
}

type StreamHandler func(StreamEvent)

type Request struct {
	Model          string
	SystemPrompt   string
	Tools          []domain.ToolSchema
	Messages       []domain.Message
	MaxTokens      int
	Temperature    *float64
	EnableCaching  bool
}

type Response struct {
	Message    domain.Message
	StopReason domain.StopReason
	Usage      domain.TokenUsage
	LatencyMS  int64
}

type Client interface {
	Name() string
	Stream(ctx context.Context, req Request, onEvent StreamHandler) (Response, error)
}

type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
}

func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   300 * time.Millisecond,
		MaxDelay:    5 * time.Second,
	}
}

type HTTPStatusError struct {
	StatusCode int
	Body       string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("provider http status %d: %s", e.StatusCode, e.Body)
}

func (e *HTTPStatusError) Retryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= 500
}

func doWithRetry[T any](ctx context.Context, policy RetryPolicy, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	attempts := policy.MaxAttempts
	if attempts < 1 {
		attempts = 1
	}
	delay := policy.BaseDelay
	if delay <= 0 {
		delay = 200 * time.Millisecond
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		res, err := fn(ctx)
		if err == nil {
			return res, nil
		}
		lastErr = err

		var statusErr *HTTPStatusError
		retryable := errors.As(err, &statusErr) && statusErr.Retryable()
		if !retryable || attempt == attempts {
			return zero, err
		}

		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
		if policy.MaxDelay > 0 && delay > policy.MaxDelay {
			delay = policy.MaxDelay
		}
	}
	return zero, lastErr
}
