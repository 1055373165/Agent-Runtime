package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
	"github.com/1055373165/Agent-Runtime/internal/sandbox"
)

type ToolContext struct {
	WorkspaceRoot string
	Runner        *sandbox.Runner
	Gate          sandbox.PermissionGate
}

type Tool interface {
	Schema() domain.ToolSchema
	Execute(ctx context.Context, tctx ToolContext, args json.RawMessage) (string, error)
}

type OffloadHook func(res domain.ToolResult) domain.ToolResult

type Registry struct {
	mu      sync.RWMutex
	tools   map[string]Tool
	tctx    ToolContext
	offload OffloadHook
}

func NewRegistry(tctx ToolContext, offload OffloadHook) *Registry {
	return &Registry{
		tools:   make(map[string]Tool),
		tctx:    tctx,
		offload: offload,
	}
}

func (r *Registry) Register(t Tool) error {
	schema := t.Schema()
	if schema.Name == "" {
		return fmt.Errorf("tool schema name must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[schema.Name]; exists {
		return fmt.Errorf("duplicate tool registration: %s", schema.Name)
	}
	r.tools[schema.Name] = t
	return nil
}

func (r *Registry) Schemas() []domain.ToolSchema {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]domain.ToolSchema, 0, len(names))
	for _, name := range names {
		out = append(out, r.tools[name].Schema())
	}
	return out
}

func (r *Registry) ExecuteBatch(ctx context.Context, calls []domain.ToolCall) []domain.ToolResult {
	results := make([]domain.ToolResult, len(calls))
	if len(calls) == 0 {
		return results
	}

	i := 0
	for i < len(calls) {
		if !r.isReadOnly(calls[i].Name) {
			results[i] = r.ExecuteOne(ctx, calls[i])
			i++
			continue
		}
		j := i + 1
		for j < len(calls) && r.isReadOnly(calls[j].Name) {
			j++
		}
		if j-i == 1 {
			results[i] = r.ExecuteOne(ctx, calls[i])
		} else {
			var wg sync.WaitGroup
			for k := i; k < j; k++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					results[idx] = r.ExecuteOne(ctx, calls[idx])
				}(k)
			}
			wg.Wait()
		}
		i = j
	}
	return results
}

func (r *Registry) ExecuteOne(ctx context.Context, call domain.ToolCall) domain.ToolResult {
	start := time.Now()

	r.mu.RLock()
	tool, ok := r.tools[call.Name]
	r.mu.RUnlock()

	if !ok {
		return domain.ToolResult{
			ToolCallID: call.ID,
			ToolName:   call.Name,
			Content:    fmt.Sprintf("tool_error: unknown tool %q", call.Name),
			IsError:    true,
			DurationMS: time.Since(start).Milliseconds(),
		}
	}

	schema := tool.Schema()
	if r.tctx.Gate != nil {
		target := extractTargetHint(call.Arguments)
		if err := r.tctx.Gate.Authorize(ctx, sandbox.ApprovalRequest{
			ToolName: schema.Name,
			Risk:     schema.Risk,
			Summary:  schema.Description,
			Target:   target,
		}); err != nil {
			return domain.ToolResult{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("permission_error: %v", err),
				IsError:    true,
				DurationMS: time.Since(start).Milliseconds(),
			}
		}
	}

	output, err := tool.Execute(ctx, r.tctx, call.Arguments)
	res := domain.ToolResult{
		ToolCallID: call.ID,
		ToolName:   call.Name,
		Content:    output,
		DurationMS: time.Since(start).Milliseconds(),
	}
	if err != nil {
		res.IsError = true
		if res.Content == "" {
			res.Content = fmt.Sprintf("tool_error: %v", err)
		} else {
			res.Content = fmt.Sprintf("tool_error: %v\n%s", err, res.Content)
		}
	}

	if r.offload != nil {
		res = r.offload(res)
	}
	return res
}

func (r *Registry) isReadOnly(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	if !ok {
		return false
	}
	return t.Schema().Risk == domain.RiskReadOnly
}

func extractTargetHint(raw json.RawMessage) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, key := range []string{"command", "path", "url", "pattern"} {
		if val, ok := m[key].(string); ok && val != "" {
			return val
		}
	}
	return ""
}
