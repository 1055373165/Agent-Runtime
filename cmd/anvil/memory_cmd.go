package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"anvil.dev/anvil/internal/domain"
	"anvil.dev/anvil/internal/memory"
	"anvil.dev/anvil/internal/provider"
)

func buildMemoryBackend(
	kind string,
	workspaceRoot string,
	baseURL string,
	tokenEnv string,
	client provider.Client,
	reflectModel string,
) (memory.Backend, error) {
	envName := strings.TrimSpace(tokenEnv)
	if envName == "" && strings.EqualFold(strings.TrimSpace(kind), "hindsight") {
		envName = "HINDSIGHT_API_KEY"
	}
	token := ""
	if envName != "" {
		token = os.Getenv(envName)
	}
	return memory.NewBackend(memory.Config{
		Kind:          kind,
		WorkspaceRoot: workspaceRoot,
		BaseURL:       baseURL,
		Token:         token,
		Provider:      client,
		ReflectModel:  reflectModel,
	})
}

func runMemoryCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: anvil memory <retain|recall|reflect|list|prune> [flags]")
	}
	switch args[0] {
	case "retain":
		return runMemoryRetain(args[1:])
	case "recall":
		return runMemoryRecall(args[1:])
	case "reflect":
		return runMemoryReflect(args[1:])
	case "list":
		return runMemoryList(args[1:])
	case "prune":
		return runMemoryPrune(args[1:])
	default:
		return fmt.Errorf("unknown memory subcommand %q (supported: retain, recall, reflect, list, prune)", args[0])
	}
}

func runMemoryRetain(args []string) error {
	fs := flag.NewFlagSet("memory retain", flag.ContinueOnError)
	workspace := fs.String("workspace", ".", "workspace directory")
	backendKind := fs.String("backend", "local", "memory backend: local | hindsight")
	backendURL := fs.String("url", "", "Hindsight API base URL when backend=hindsight")
	tokenEnv := fs.String("token-env", "", "environment variable holding Hindsight token")
	bank := fs.String("bank", "", "memory bank ID (defaults to workspace directory name)")
	network := fs.String("network", "world", "memory network: world | experience | observation | mental_model")
	content := fs.String("content", "", "memory lesson or fact to retain")
	scopeRaw := fs.String("scope", "", "comma-separated workspace scope paths")
	entitiesRaw := fs.String("entities", "", "comma-separated entity keywords")
	confidence := fs.Float64("confidence", 0.85, "confidence score between 0.1 and 1.0")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*content) == "" {
		return errors.New("--content is required")
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	backend, err := buildMemoryBackend(*backendKind, absWorkspace, *backendURL, *tokenEnv, nil, "")
	if err != nil {
		return err
	}
	bankID := resolveBankID(*bank, absWorkspace)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	saved, err := backend.Retain(ctx, bankID, domain.MemoryEntry{
		Network:    domain.MemoryNetwork(*network),
		Content:    *content,
		ScopePaths: splitCSV(*scopeRaw),
		Entities:   splitCSV(*entitiesRaw),
		Confidence: *confidence,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Retained %s [%s | conf=%.2f | hits=%d] in bank %q (%s)\n", saved.ID, saved.Network, saved.Confidence, saved.HitCount, bankID, backend.Name())
	return nil
}

func runMemoryRecall(args []string) error {
	fs := flag.NewFlagSet("memory recall", flag.ContinueOnError)
	workspace := fs.String("workspace", ".", "workspace directory")
	backendKind := fs.String("backend", "local", "memory backend: local | hindsight")
	backendURL := fs.String("url", "", "Hindsight API base URL")
	tokenEnv := fs.String("token-env", "", "environment variable holding Hindsight token")
	bank := fs.String("bank", "", "memory bank ID")
	query := fs.String("query", "", "recall search query")
	scopeRaw := fs.String("scope", "", "comma-separated scope paths")
	topK := fs.Int("top-k", 8, "maximum number of results")
	asJSON := fs.Bool("json", false, "output as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	backend, err := buildMemoryBackend(*backendKind, absWorkspace, *backendURL, *tokenEnv, nil, "")
	if err != nil {
		return err
	}
	bankID := resolveBankID(*bank, absWorkspace)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	entries, err := backend.Recall(ctx, bankID, domain.MemoryQuery{
		Text:       *query,
		ScopePaths: splitCSV(*scopeRaw),
		TopK:       *topK,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(entries) == 0 {
		fmt.Println("No matching memories found.")
		return nil
	}
	for _, e := range entries {
		fmt.Printf("- [%s | %s | conf=%.2f | hits=%d] %s\n", e.ID, e.Network, e.Confidence, e.HitCount, e.Content)
	}
	return nil
}

func runMemoryReflect(args []string) error {
	fs := flag.NewFlagSet("memory reflect", flag.ContinueOnError)
	workspace := fs.String("workspace", ".", "workspace directory")
	backendKind := fs.String("backend", "local", "memory backend: local | hindsight")
	backendURL := fs.String("url", "", "Hindsight API base URL")
	tokenEnv := fs.String("token-env", "", "environment variable holding Hindsight token")
	bank := fs.String("bank", "", "memory bank ID")
	topic := fs.String("topic", "", "optional focus topic for reflection")
	providerName := fs.String("provider", "", "optional LLM provider for synthesis: anthropic | openai")
	model := fs.String("model", "", "optional model ID for reflection synthesis")
	baseURL := fs.String("base-url", "", "optional LLM API base URL")
	apiKeyEnv := fs.String("api-key-env", "", "optional LLM API key env var")
	asJSON := fs.Bool("json", false, "output as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}

	var client provider.Client
	var resolvedModel string
	if strings.TrimSpace(*providerName) != "" {
		c, m, pErr := buildProviderClient(*providerName, *model, *baseURL, *apiKeyEnv)
		if pErr != nil {
			return pErr
		}
		client = c
		resolvedModel = m
	}

	backend, err := buildMemoryBackend(*backendKind, absWorkspace, *backendURL, *tokenEnv, client, resolvedModel)
	if err != nil {
		return err
	}
	bankID := resolveBankID(*bank, absWorkspace)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := backend.Reflect(ctx, bankID, *topic)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Printf("Reflected bank %q: synthesized %d lesson(s)\n", res.BankID, len(res.Synthesized))
	if res.CompiledPath != "" {
		fmt.Printf("Compiled L0 Memory: %s\n", res.CompiledPath)
	}
	return nil
}

func runMemoryList(args []string) error {
	fs := flag.NewFlagSet("memory list", flag.ContinueOnError)
	workspace := fs.String("workspace", ".", "workspace directory")
	backendKind := fs.String("backend", "local", "memory backend: local | hindsight")
	backendURL := fs.String("url", "", "Hindsight API base URL")
	tokenEnv := fs.String("token-env", "", "environment variable holding Hindsight token")
	bank := fs.String("bank", "", "memory bank ID")
	network := fs.String("network", "", "optional network filter")
	asJSON := fs.Bool("json", false, "output as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	backend, err := buildMemoryBackend(*backendKind, absWorkspace, *backendURL, *tokenEnv, nil, "")
	if err != nil {
		return err
	}
	bankID := resolveBankID(*bank, absWorkspace)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	entries, err := backend.List(ctx, bankID, domain.MemoryNetwork(*network))
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	fmt.Printf("Memory Bank %q (%d entries):\n", bankID, len(entries))
	for _, e := range entries {
		fmt.Printf("  - [%s | %s | conf=%.2f | hits=%d] %s\n", e.ID, e.Network, e.Confidence, e.HitCount, e.Content)
	}
	return nil
}

func runMemoryPrune(args []string) error {
	fs := flag.NewFlagSet("memory prune", flag.ContinueOnError)
	workspace := fs.String("workspace", ".", "workspace directory")
	bank := fs.String("bank", "", "memory bank ID")
	minConf := fs.Float64("min-confidence", 0.4, "drop entries with confidence below threshold")
	maxEntries := fs.Int("max-entries", 200, "maximum entries to keep")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	backend := memory.NewLocalBackend(absWorkspace, nil, "")
	bankID := resolveBankID(*bank, absWorkspace)

	removed, err := backend.Prune(context.Background(), bankID, *minConf, *maxEntries)
	if err != nil {
		return err
	}
	fmt.Printf("Pruned %d entry/entries from memory bank %q.\n", removed, bankID)
	return nil
}

func resolveBankID(explicit string, workspaceRoot string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	return memory.DefaultBankID(workspaceRoot)
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
