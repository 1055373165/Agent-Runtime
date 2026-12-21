package policy

import (
	"bufio"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"anvil.dev/anvil/internal/domain"
)

type ArchitectureRules struct {
	AllowedInternalImports map[string][]string
}

func DefaultArchitectureRules() ArchitectureRules {
	return ArchitectureRules{
		AllowedInternalImports: map[string][]string{
			"domain":     {},
			"store":      {"domain"},
			"provider":   {"domain"},
			"contexteng": {"domain"},
			"sandbox":      {"domain"},
			"policy":       {"domain"},
			"memory":       {"domain", "provider"},
			"aci":          {"domain", "sandbox", "memory"},
			"verify":       {"domain", "sandbox"},
			"gitops":       {"domain", "sandbox"},
			"telemetry":    {"domain"},
			"harness":      {"domain", "store", "provider", "contexteng", "sandbox", "aci", "policy", "verify", "gitops", "memory", "telemetry"},
			"orchestrator": {"domain", "store", "provider", "contexteng", "sandbox", "aci", "policy", "verify", "gitops", "harness", "memory", "telemetry"},
			"delivery":     {"domain", "sandbox", "gitops", "verify"},
			"evals":        {"domain", "store", "provider", "sandbox", "verify"},
			"tui":          {"domain", "store", "orchestrator"},
		},
	}
}

func CheckArchitecture(root string, rules ArchitectureRules) ([]domain.PolicyViolation, int, error) {
	modulePath, err := readModulePath(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, 0, err
	}

	internalPrefix := modulePath + "/internal/"
	var violations []domain.PolicyViolation
	filesChecked := 0

	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if shouldSkipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}

		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(relPath)
		if !strings.HasPrefix(relSlash, "internal/") {
			return nil
		}

		filesChecked++
		ownerPkg := topInternalPackage(relSlash)
		allowed, known := rules.AllowedInternalImports[ownerPkg]
		if !known {
			violations = append(violations, domain.PolicyViolation{
				Rule:        "arch/registered-package",
				File:        relSlash,
				Line:        1,
				Message:     fmt.Sprintf("internal package %q is not registered in RFC-001 dependency DAG", ownerPkg),
				Remediation: "Register the bounded context in internal/policy/archguard.go and docs/RFC-001-architecture.md before introducing a new top-level internal package.",
			})
			return nil
		}

		allowedSet := make(map[string]struct{}, len(allowed)+1)
		allowedSet[ownerPkg] = struct{}{}
		for _, dep := range allowed {
			allowedSet[dep] = struct{}{}
		}

		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return fmt.Errorf("parse imports %s: %w", relSlash, err)
		}

		for _, imp := range parsed.Imports {
			importPath := strings.Trim(imp.Path.Value, "\"")
			if !strings.HasPrefix(importPath, internalPrefix) {
				continue
			}
			targetPkg := topInternalPackage("internal/" + strings.TrimPrefix(importPath, internalPrefix))
			if _, ok := allowedSet[targetPkg]; ok {
				continue
			}
			pos := fset.Position(imp.Pos())
			violations = append(violations, domain.PolicyViolation{
				Rule:        "arch/dependency-dag",
				File:        relSlash,
				Line:        pos.Line,
				Message:     fmt.Sprintf("forbidden import: internal/%s cannot depend on internal/%s", ownerPkg, targetPkg),
				Remediation: fmt.Sprintf("Invert the dependency via an interface in internal/domain or internal/%s instead of importing internal/%s directly.", ownerPkg, targetPkg),
			})
		}
		return nil
	})
	if err != nil {
		return nil, filesChecked, err
	}

	sortViolations(violations)
	return violations, filesChecked, nil
}

func readModulePath(goModPath string) (string, error) {
	f, err := os.Open(goModPath)
	if err != nil {
		return "", fmt.Errorf("open go.mod: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("module directive missing in %s", goModPath)
}

func topInternalPackage(relSlash string) string {
	trimmed := strings.TrimPrefix(relSlash, "internal/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", ".anvil", "bin", "vendor", "node_modules", "testdata":
		return true
	default:
		return false
	}
}

func sortViolations(v []domain.PolicyViolation) {
	sort.Slice(v, func(i, j int) bool {
		if v[i].File != v[j].File {
			return v[i].File < v[j].File
		}
		if v[i].Line != v[j].Line {
			return v[i].Line < v[j].Line
		}
		return v[i].Rule < v[j].Rule
	})
}
