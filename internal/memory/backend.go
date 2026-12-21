package memory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/provider"
)

type Backend interface {
	Name() string
	Retain(ctx context.Context, bankID string, entry domain.MemoryEntry) (domain.MemoryEntry, error)
	Recall(ctx context.Context, bankID string, query domain.MemoryQuery) ([]domain.MemoryEntry, error)
	Reflect(ctx context.Context, bankID string, topic string) (domain.ReflectionResult, error)
	List(ctx context.Context, bankID string, network domain.MemoryNetwork) ([]domain.MemoryEntry, error)
	Prune(ctx context.Context, bankID string, minConfidence float64, maxEntries int) (int, error)
}

type Config struct {
	Kind          string
	WorkspaceRoot string
	BaseURL       string
	Token         string
	Provider      provider.Client
	ReflectModel  string
	HTTPClient    *http.Client
}

func NewBackend(cfg Config) (Backend, error) {
	kind := strings.ToLower(strings.TrimSpace(cfg.Kind))
	if kind == "" {
		kind = "local"
	}

	switch kind {
	case "local":
		if strings.TrimSpace(cfg.WorkspaceRoot) == "" {
			return nil, errors.New("local memory backend requires workspace root")
		}
		return NewLocalBackend(cfg.WorkspaceRoot, cfg.Provider, cfg.ReflectModel), nil
	case "hindsight":
		baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if baseURL == "" {
			return nil, errors.New("hindsight memory backend requires --memory-url")
		}
		httpClient := cfg.HTTPClient
		if httpClient == nil {
			httpClient = &http.Client{Timeout: 30 * time.Second}
		}
		return &HindsightAdapter{
			baseURL: baseURL,
			token:   strings.TrimSpace(cfg.Token),
			client:  httpClient,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported memory backend %q (supported: local, hindsight)", cfg.Kind)
	}
}

func DefaultBankID(workspaceRoot string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(workspaceRoot), "/\\")
	if trimmed == "" || trimmed == "." {
		return "default"
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	if len(parts) == 0 {
		return "default"
	}
	return sanitizeBankID(parts[len(parts)-1])
}

func sanitizeBankID(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "default"
	}
	return out
}
