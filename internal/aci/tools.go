package aci

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/memory"
	"anvil.dev/anvil/internal/sandbox"
)

func RegisterBuiltinTools(r *Registry) error {
	builtins := []Tool{
		listDirTool{},
		readFileTool{},
		editFileTool{},
		writeFileTool{},
		grepSearchTool{},
		runShellTool{},
		loadSkillTool{},
		retainMemoryTool{},
		recallMemoryTool{},
	}
	for _, t := range builtins {
		if err := r.Register(t); err != nil {
			return err
		}
	}
	return nil
}

type listDirTool struct{}

func (listDirTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "list_dir",
		Description: "List files and subdirectories inside a workspace directory up to max_depth (default 2).",
		Risk:        domain.RiskReadOnly,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Relative directory path inside workspace (default '.')"},"max_depth":{"type":"integer","description":"Recursion depth between 1 and 4 (default 2)"}}}`),
	}
}

func (listDirTool) Execute(_ context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	var in struct {
		Path     string `json:"path"`
		MaxDepth int    `json:"max_depth"`
	}
	if len(bytes.TrimSpace(args)) > 0 {
		if err := json.Unmarshal(args, &in); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if in.Path == "" {
		in.Path = "."
	}
	if in.MaxDepth <= 0 {
		in.MaxDepth = 2
	}
	if in.MaxDepth > 4 {
		in.MaxDepth = 4
	}

	targetDir, err := sandbox.ResolveSafePath(tctx.WorkspaceRoot, in.Path)
	if err != nil {
		return "", err
	}

	var lines []string
	err = walkDirDepth(targetDir, targetDir, 1, in.MaxDepth, &lines)
	if err != nil {
		return "", err
	}
	if len(lines) == 0 {
		return "(empty directory)", nil
	}
	return strings.Join(lines, "\n"), nil
}

func walkDirDepth(base string, cur string, depth int, maxDepth int, lines *[]string) error {
	entries, err := os.ReadDir(cur)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})
	for _, entry := range entries {
		if shouldSkipWalkDir(entry.Name()) {
			continue
		}
		full := filepath.Join(cur, entry.Name())
		rel, err := filepath.Rel(base, full)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if entry.IsDir() {
			*lines = append(*lines, relSlash+"/")
			if depth < maxDepth {
				if err := walkDirDepth(base, full, depth+1, maxDepth, lines); err != nil {
					return err
				}
			}
		} else {
			info, infoErr := entry.Info()
			if infoErr == nil {
				*lines = append(*lines, fmt.Sprintf("%s (%dB)", relSlash, info.Size()))
			} else {
				*lines = append(*lines, relSlash)
			}
		}
		if len(*lines) >= 250 {
			*lines = append(*lines, "... (truncated at 250 entries)")
			return nil
		}
	}
	return nil
}

type readFileTool struct{}

func (readFileTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "read_file",
		Description: "Read a text file inside workspace with 1-based line numbers. Supports start_line and end_line slices (max 400 lines per call).",
		Risk:        domain.RiskReadOnly,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path inside workspace"},"start_line":{"type":"integer","description":"1-based inclusive start line (default 1)"},"end_line":{"type":"integer","description":"1-based inclusive end line"}},"required":["path"]}`),
	}
}

func (readFileTool) Execute(_ context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	var in struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Path) == "" {
		return "", errors.New("path is required")
	}

	safePath, err := sandbox.ResolveSafePath(tctx.WorkspaceRoot, in.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(safePath)
	if err != nil {
		return "", err
	}
	const maxReadBytes = 16 * 1024 * 1024
	if info.Size() > maxReadBytes {
		return "", fmt.Errorf("file %s is %d bytes (exceeds %d-byte limit); inspect slices with run_shell", in.Path, info.Size(), maxReadBytes)
	}
	raw, err := os.ReadFile(safePath)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return "", errors.New("refusing to read binary file")
	}

	lines := strings.Split(string(raw), "\n")
	total := len(lines)

	start := in.StartLine
	if start <= 0 {
		start = 1
	}
	if start > total {
		return fmt.Sprintf("File has %d lines; start_line %d is past EOF.", total, start), nil
	}

	end := in.EndLine
	if end <= 0 || end > total {
		end = total
	}
	if end < start {
		return "", fmt.Errorf("end_line (%d) must be >= start_line (%d)", end, start)
	}
	if end-start+1 > 400 {
		end = start + 399
	}

	var b strings.Builder
	fmt.Fprintf(&b, "File: %s (showing lines %d-%d of %d)\n", in.Path, start, end, total)
	for i := start; i <= end; i++ {
		fmt.Fprintf(&b, "%d: %s\n", i, lines[i-1])
	}
	return b.String(), nil
}

type editFileTool struct{}

func (editFileTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "edit_file",
		Description: "Deterministically replace an exact target substring with replacement in a workspace file. Fails if target is missing or ambiguous unless replace_all is true.",
		Risk:        domain.RiskWriteWorkspace,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"target":{"type":"string"},"replacement":{"type":"string"},"replace_all":{"type":"boolean"}},"required":["path","target","replacement"]}`),
	}
}

func (editFileTool) Execute(_ context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	var in struct {
		Path        string `json:"path"`
		Target      string `json:"target"`
		Replacement string `json:"replacement"`
		ReplaceAll  bool   `json:"replace_all"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Path) == "" {
		return "", errors.New("path is required")
	}
	if in.Target == "" {
		return "", errors.New("target must not be empty")
	}

	safePath, err := sandbox.ResolveSafePath(tctx.WorkspaceRoot, in.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(safePath)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(safePath)
	if err != nil {
		return "", err
	}
	content := string(raw)
	count := strings.Count(content, in.Target)
	if count == 0 {
		return "", fmt.Errorf("target text not found in %s; read the exact file lines before retrying", in.Path)
	}
	if count > 1 && !in.ReplaceAll {
		return "", fmt.Errorf("target matched %d locations in %s; include more surrounding context or set replace_all=true", count, in.Path)
	}

	var updated string
	if in.ReplaceAll {
		updated = strings.ReplaceAll(content, in.Target, in.Replacement)
	} else {
		updated = strings.Replace(content, in.Target, in.Replacement, 1)
	}

	if err := writeFileAtomic(safePath, []byte(updated), info.Mode().Perm()); err != nil {
		return "", err
	}
	replaced := 1
	if in.ReplaceAll {
		replaced = count
	}
	return fmt.Sprintf("Edited %s (%d replacement(s)).", in.Path, replaced), nil
}

type writeFileTool struct{}

func (writeFileTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "write_file",
		Description: "Create or overwrite a file inside the workspace, creating parent directories as needed.",
		Risk:        domain.RiskWriteWorkspace,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`),
	}
}

func (writeFileTool) Execute(_ context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Path) == "" {
		return "", errors.New("path is required")
	}

	safePath, err := sandbox.ResolveSafePath(tctx.WorkspaceRoot, in.Path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(safePath), 0o755); err != nil {
		return "", err
	}
	perm := os.FileMode(0o644)
	if info, statErr := os.Stat(safePath); statErr == nil {
		perm = info.Mode().Perm()
	}
	if err := writeFileAtomic(safePath, []byte(in.Content), perm); err != nil {
		return "", err
	}
	return fmt.Sprintf("Wrote %s (%d bytes).", in.Path, len(in.Content)), nil
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".anvil-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

type grepSearchTool struct{}

func (grepSearchTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "grep_search",
		Description: "Search text files in the workspace for a literal substring or regular expression, returning file:line:content matches.",
		Risk:        domain.RiskReadOnly,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string","description":"Optional subdirectory or file inside workspace"},"is_regex":{"type":"boolean"},"max_results":{"type":"integer","description":"Max matches to return (default 50, max 200)"}},"required":["pattern"]}`),
	}
}

func (grepSearchTool) Execute(_ context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	var in struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		IsRegex    bool   `json:"is_regex"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if in.Pattern == "" {
		return "", errors.New("pattern is required")
	}
	if in.Path == "" {
		in.Path = "."
	}
	if in.MaxResults <= 0 {
		in.MaxResults = 50
	}
	if in.MaxResults > 200 {
		in.MaxResults = 200
	}

	var re *regexp.Regexp
	if in.IsRegex {
		compiled, err := regexp.Compile(in.Pattern)
		if err != nil {
			return "", fmt.Errorf("invalid regex: %w", err)
		}
		re = compiled
	}

	searchRoot, err := sandbox.ResolveSafePath(tctx.WorkspaceRoot, in.Path)
	if err != nil {
		return "", err
	}

	var matches []string
	stopErr := errors.New("limit reached")

	err = filepath.WalkDir(searchRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if shouldSkipWalkDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || info.Size() > 2*1024*1024 {
			return nil
		}

		f, openErr := os.Open(path)
		if openErr != nil {
			return nil
		}
		defer f.Close()

		rel, relErr := filepath.Rel(tctx.WorkspaceRoot, path)
		if relErr != nil {
			rel = path
		}
		relSlash := filepath.ToSlash(rel)

		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if strings.IndexByte(line, 0) >= 0 {
				return nil
			}
			matched := false
			if re != nil {
				matched = re.MatchString(line)
			} else {
				matched = strings.Contains(line, in.Pattern)
			}
			if matched {
				if len(line) > 240 {
					line = line[:240] + "..."
				}
				matches = append(matches, fmt.Sprintf("%s:%d:%s", relSlash, lineNo, line))
				if len(matches) >= in.MaxResults {
					return stopErr
				}
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, stopErr) {
		return "", err
	}
	if len(matches) == 0 {
		return "No matches found.", nil
	}
	return strings.Join(matches, "\n"), nil
}

type runShellTool struct{}

func (runShellTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "run_shell",
		Description: "Execute a bounded shell command inside the workspace root with timeout and output capture.",
		Risk:        domain.RiskExecuteShell,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"timeout_seconds":{"type":"integer","description":"Timeout in seconds (default 60, max 300)"}},"required":["command"]}`),
	}
}

func (runShellTool) Execute(ctx context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	if tctx.Runner == nil {
		return "", errors.New("sandbox runner is not configured")
	}
	var in struct {
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Command) == "" {
		return "", errors.New("command is required")
	}
	if in.TimeoutSeconds <= 0 {
		in.TimeoutSeconds = 60
	}
	if in.TimeoutSeconds > 300 {
		in.TimeoutSeconds = 300
	}

	res, err := tctx.Runner.RunShell(ctx, in.Command, time.Duration(in.TimeoutSeconds)*time.Second, false)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "exit_code=%d duration_ms=%d timed_out=%v truncated=%v\n", res.ExitCode, res.DurationMS, res.TimedOut, res.Truncated)
	if res.Stdout != "" {
		b.WriteString("--- stdout ---\n")
		b.WriteString(res.Stdout)
		if !strings.HasSuffix(res.Stdout, "\n") {
			b.WriteString("\n")
		}
	}
	if res.Stderr != "" {
		b.WriteString("--- stderr ---\n")
		b.WriteString(res.Stderr)
		if !strings.HasSuffix(res.Stderr, "\n") {
			b.WriteString("\n")
		}
	}
	if res.ExitCode != 0 || res.TimedOut {
		return b.String(), fmt.Errorf("command exited with code %d", res.ExitCode)
	}
	return b.String(), nil
}

func shouldSkipWalkDir(name string) bool {
	switch name {
	case ".git", ".anvil", "bin", "vendor", "node_modules", ".DS_Store":
		return true
	default:
		return false
	}
}

type loadSkillTool struct{}

func (loadSkillTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "load_skill",
		Description: "Progressively disclose the full SKILL.md procedural playbook for a skill listed in the L0 Skills Index.",
		Risk:        domain.RiskReadOnly,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Exact skill name from the L0 Skills Index"}},"required":["name"]}`),
	}
}

func (loadSkillTool) Execute(_ context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	target := strings.TrimSpace(in.Name)
	if target == "" {
		return "", errors.New("skill name is required")
	}

	candidates := []string{
		filepath.Join(".anvil", "skills"),
		filepath.Join(".agents", "skills"),
	}
	for _, base := range candidates {
		dirPath, err := sandbox.ResolveSafePath(tctx.WorkspaceRoot, base)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			skillPath := filepath.Join(dirPath, entry.Name(), "SKILL.md")
			raw, readErr := os.ReadFile(skillPath)
			if readErr != nil {
				continue
			}
			content := string(raw)
			if entry.Name() == target || extractFrontmatterName(content) == target {
				return fmt.Sprintf("Skill: %s\n\n%s", target, strings.TrimSpace(content)), nil
			}
		}
	}
	return "", fmt.Errorf("skill %q not found under .anvil/skills or .agents/skills", target)
}

func extractFrontmatterName(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" {
			break
		}
		if strings.HasPrefix(trimmed, "name:") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "name:"))
			val = strings.Trim(val, `"'`)
			return val
		}
	}
	return ""
}

type retainMemoryTool struct{}

func (retainMemoryTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "retain_memory",
		Description: "Retain a durable cross-run lesson, repository convention, or failure insight into cognitive memory (networks: world, experience, observation, mental_model).",
		Risk:        domain.RiskWriteWorkspace,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"network":{"type":"string","enum":["world","experience","observation","mental_model"]},"content":{"type":"string"},"scope_paths":{"type":"array","items":{"type":"string"}},"entities":{"type":"array","items":{"type":"string"}},"confidence":{"type":"number"}},"required":["content"]}`),
	}
}

func (retainMemoryTool) Execute(ctx context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	if tctx.Memory == nil {
		return "", errors.New("memory backend is not configured")
	}
	var in struct {
		Network    string   `json:"network"`
		Content    string   `json:"content"`
		ScopePaths []string `json:"scope_paths"`
		Entities   []string `json:"entities"`
		Confidence float64  `json:"confidence"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	bank := strings.TrimSpace(tctx.MemoryBank)
	if bank == "" {
		bank = memory.DefaultBankID(tctx.WorkspaceRoot)
	}
	saved, err := tctx.Memory.Retain(ctx, bank, domain.MemoryEntry{
		Network:    domain.MemoryNetwork(in.Network),
		Content:    in.Content,
		ScopePaths: in.ScopePaths,
		Entities:   in.Entities,
		Confidence: in.Confidence,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Retained memory %s [%s | conf=%.2f | hits=%d] in bank %q.", saved.ID, saved.Network, saved.Confidence, saved.HitCount, bank), nil
}

type recallMemoryTool struct{}

func (recallMemoryTool) Schema() domain.ToolSchema {
	return domain.ToolSchema{
		Name:        "recall_memory",
		Description: "Recall relevant cross-run repository facts, past pitfalls, and mental models via multi-signal RRF retrieval.",
		Risk:        domain.RiskReadOnly,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"scope_paths":{"type":"array","items":{"type":"string"}},"entities":{"type":"array","items":{"type":"string"}},"top_k":{"type":"integer"}},"required":["query"]}`),
	}
}

func (recallMemoryTool) Execute(ctx context.Context, tctx ToolContext, args json.RawMessage) (string, error) {
	if tctx.Memory == nil {
		return "", errors.New("memory backend is not configured")
	}
	var in struct {
		Query      string   `json:"query"`
		ScopePaths []string `json:"scope_paths"`
		Entities   []string `json:"entities"`
		TopK       int      `json:"top_k"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	bank := strings.TrimSpace(tctx.MemoryBank)
	if bank == "" {
		bank = memory.DefaultBankID(tctx.WorkspaceRoot)
	}
	entries, err := tctx.Memory.Recall(ctx, bank, domain.MemoryQuery{
		Text:       in.Query,
		ScopePaths: in.ScopePaths,
		Entities:   in.Entities,
		TopK:       in.TopK,
	})
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "No matching cross-run memories found.", nil
	}
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "- [%s | %s | conf=%.2f] %s", e.ID, e.Network, e.Confidence, e.Content)
		if len(e.ScopePaths) > 0 {
			fmt.Fprintf(&b, " (scope=%v)", e.ScopePaths)
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String()), nil
}
