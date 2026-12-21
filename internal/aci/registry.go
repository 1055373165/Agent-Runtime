package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/memory"
	"anvil.dev/anvil/internal/sandbox"
)

type ToolContext struct {
	WorkspaceRoot string
	Runner        *sandbox.Runner
	Gate          sandbox.PermissionGate
	Hooks         *sandbox.HookRunner
	Memory        memory.Backend
	MemoryBank    string
}

type Tool interface {
	Schema() domain.ToolSchema
	Execute(ctx context.Context, tctx ToolContext, args json.RawMessage) (string, error)
}

type OffloadHook func(res domain.ToolResult) domain.ToolResult

type Registry struct {
	mu            sync.RWMutex
	tools         map[string]Tool
	tctx          ToolContext
	offload       OffloadHook
	disclosedDirs map[string]bool
}

func NewRegistry(tctx ToolContext, offload OffloadHook) *Registry {
	return &Registry{
		tools:         make(map[string]Tool),
		tctx:          tctx,
		offload:       offload,
		disclosedDirs: make(map[string]bool),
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
	target := extractTargetHint(call.Arguments)

	if r.tctx.Gate != nil {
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

	if r.tctx.Hooks != nil && r.tctx.Hooks.HasRules() {
		if _, hookErr := r.tctx.Hooks.Fire(ctx, sandbox.HookInput{
			Event:    domain.HookPreToolUse,
			ToolName: schema.Name,
			Target:   target,
			ArgsJSON: string(call.Arguments),
		}); hookErr != nil {
			return domain.ToolResult{
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    fmt.Sprintf("hook_blocked: %v", hookErr),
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
	} else if scopedNote := r.discoverScopedBriefing(schema.Name, target); scopedNote != "" {
		res.Content = strings.TrimRight(res.Content, "\n") + "\n\n" + scopedNote
	}

	if r.tctx.Hooks != nil && r.tctx.Hooks.HasRules() {
		if _, hookErr := r.tctx.Hooks.Fire(ctx, sandbox.HookInput{
			Event:    domain.HookPostToolUse,
			ToolName: schema.Name,
			Target:   target,
			ArgsJSON: string(call.Arguments),
			IsError:  res.IsError,
		}); hookErr != nil {
			res.IsError = true
			res.Content = strings.TrimRight(res.Content, "\n") + "\nhook_blocked: " + hookErr.Error()
		}
	}

	if r.offload != nil {
		res = r.offload(res)
	}
	return res
}

func (r *Registry) discoverScopedBriefing(toolName string, target string) string {
	switch toolName {
	case "read_file", "edit_file", "write_file", "list_dir":
	default:
		return ""
	}
	if strings.TrimSpace(target) == "" || strings.TrimSpace(r.tctx.WorkspaceRoot) == "" {
		return ""
	}

	safeTarget, err := sandbox.ResolveSafePath(r.tctx.WorkspaceRoot, target)
	if err != nil {
		return ""
	}
	safeRoot, err := sandbox.ResolveSafePath(r.tctx.WorkspaceRoot, ".")
	if err != nil {
		return ""
	}

	dir := safeTarget
	if info, statErr := os.Stat(safeTarget); statErr != nil || !info.IsDir() {
		dir = filepath.Dir(safeTarget)
	}

	var notes []string
	cur := dir
	for cur != safeRoot && strings.HasPrefix(cur, safeRoot+string(filepath.Separator)) {
		relDir, relErr := filepath.Rel(safeRoot, cur)
		if relErr != nil || relDir == "." {
			break
		}
		relSlash := filepath.ToSlash(relDir)

		r.mu.Lock()
		already := r.disclosedDirs[relSlash]
		if !already {
			r.disclosedDirs[relSlash] = true
		}
		r.mu.Unlock()

		if !already {
			for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
				raw, readErr := os.ReadFile(filepath.Join(cur, name))
				if readErr == nil && strings.TrimSpace(string(raw)) != "" {
					notes = append(notes, fmt.Sprintf("--- Scoped Directory Instructions (%s/%s) ---\n%s", relSlash, name, strings.TrimSpace(string(raw))))
					break
				}
			}
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	if len(notes) == 0 {
		return ""
	}
	return strings.Join(notes, "\n\n")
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
	for _, key := range []string{"command", "path", "url", "pattern", "name"} {
		if val, ok := m[key].(string); ok && val != "" {
			return val
		}
	}
	return ""
}
