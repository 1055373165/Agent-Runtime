package policy

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

func CheckNoSlopComments(root string) ([]domain.PolicyViolation, int, error) {
	var violations []domain.PolicyViolation
	filesChecked := 0

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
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
		if !strings.HasPrefix(relSlash, "internal/") && !strings.HasPrefix(relSlash, "cmd/") {
			return nil
		}

		filesChecked++
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse comments %s: %w", relSlash, err)
		}

		for _, cg := range parsed.Comments {
			for _, c := range cg.List {
				if isAllowedDirective(c.Text) {
					continue
				}
				pos := fset.Position(c.Pos())
				violations = append(violations, domain.PolicyViolation{
					Rule:        "style/no-slop-comments",
					File:        relSlash,
					Line:        pos.Line,
					Message:     fmt.Sprintf("disallowed comment detected: %s", truncateText(c.Text, 64)),
					Remediation: "Remove inline prose comments. Express intent through clear naming, types, architecture, tests, or deterministic lint rules.",
				})
			}
		}
		return nil
	})
	if err != nil {
		return nil, filesChecked, err
	}

	sortViolations(violations)
	return violations, filesChecked, nil
}

func isAllowedDirective(raw string) bool {
	return strings.HasPrefix(raw, "//go:")
}

func truncateText(s string, maxLen int) string {
	clean := strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(clean) <= maxLen {
		return clean
	}
	return clean[:maxLen] + "..."
}
