package contexteng

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

func DiscoverSkills(workspaceRoot string) ([]domain.SkillMeta, error) {
	roots := []string{
		filepath.Join(workspaceRoot, ".agentrt", "skills"),
		filepath.Join(workspaceRoot, ".agents", "skills"),
	}

	seen := make(map[string]struct{})
	var out []domain.SkillMeta

	for _, dir := range roots {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			skillFile := filepath.Join(dir, entry.Name(), "SKILL.md")
			raw, readErr := os.ReadFile(skillFile)
			if readErr != nil {
				continue
			}
			name, desc := parseSkillFrontmatter(string(raw))
			if name == "" {
				name = entry.Name()
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			relPath, relErr := filepath.Rel(workspaceRoot, skillFile)
			if relErr != nil {
				relPath = skillFile
			}
			out = append(out, domain.SkillMeta{
				Name:        name,
				Description: desc,
				Path:        filepath.ToSlash(relPath),
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func LoadSkillBody(workspaceRoot string, skillName string) (domain.SkillMeta, string, error) {
	skills, err := DiscoverSkills(workspaceRoot)
	if err != nil {
		return domain.SkillMeta{}, "", err
	}
	target := strings.TrimSpace(skillName)
	for _, s := range skills {
		if s.Name == target {
			raw, readErr := os.ReadFile(filepath.Join(workspaceRoot, filepath.FromSlash(s.Path)))
			if readErr != nil {
				return domain.SkillMeta{}, "", readErr
			}
			return s, strings.TrimSpace(string(raw)), nil
		}
	}
	return domain.SkillMeta{}, "", fmt.Errorf("skill %q not found", skillName)
}

func parseSkillFrontmatter(content string) (string, string) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return "", ""
	}
	var name, desc string
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" {
			break
		}
		if strings.HasPrefix(trimmed, "name:") {
			name = trimYAMLValue(strings.TrimPrefix(trimmed, "name:"))
		} else if strings.HasPrefix(trimmed, "description:") {
			desc = trimYAMLValue(strings.TrimPrefix(trimmed, "description:"))
		}
	}
	return name, desc
}

func trimYAMLValue(raw string) string {
	val := strings.TrimSpace(raw)
	if len(val) >= 2 {
		if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
			return val[1 : len(val)-1]
		}
	}
	return val
}
