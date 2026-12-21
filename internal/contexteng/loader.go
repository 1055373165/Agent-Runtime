package contexteng

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

type Loader struct {
	WorkspaceRoot string
}

func NewLoader(workspaceRoot string) *Loader {
	return &Loader{WorkspaceRoot: workspaceRoot}
}

func (l *Loader) BuildSystemPrefix() (string, error) {
	topology, err := l.scanTopLevelTopology()
	if err != nil {
		return "", err
	}

	featureMapContent := l.readOptionalFeatureMap()

	var b strings.Builder
	b.WriteString("You are Agent-Runtime, an autonomous production software engineering agent.\n")
	b.WriteString("Operate strictly under the Inverted Trust Pyramid: Code > Verification > Prose.\n\n")
	b.WriteString("## Non-Negotiable Engineering Discipline\n")
	b.WriteString("1. Design First: Respect the approved architecture spec and package dependency DAG before editing files.\n")
	b.WriteString("2. Zero Slop Comments: Never write explanatory or excuse comments inside Go source files under internal/ or cmd/ (only //go: directives are permitted). Make names and structure self-documenting.\n")
	b.WriteString("3. Progressive Disclosure: Read only the directory slices and file line ranges you actually need.\n")
	b.WriteString("4. High Cohesion, Low Coupling: Keep changes minimal, idiomatic, and free of speculative abstractions.\n")
	b.WriteString("5. Evidence Over Claims: Never declare a feature complete until static policy checks and automated tests pass.\n\n")
	b.WriteString("## L0 Repository Topology\n")
	b.WriteString(topology)
	b.WriteString("\n")

	if featureMapContent != "" {
		b.WriteString("\n## L0 Feature Map (docs/feature-map.json)\n")
		b.WriteString(featureMapContent)
		b.WriteString("\n")
	}

	if briefingFile, briefingText := ReadRootBriefing(l.WorkspaceRoot); briefingText != "" {
		fmt.Fprintf(&b, "\n## L0 Project Briefing (%s)\n", briefingFile)
		b.WriteString(briefingText)
		b.WriteString("\n")
	}

	if memoryText := ReadBoundedMemory(l.WorkspaceRoot); memoryText != "" {
		b.WriteString("\n## L0 Bounded Auto-Memory (MEMORY.md)\n")
		b.WriteString(memoryText)
		b.WriteString("\n")
	}

	if skills, err := DiscoverSkills(l.WorkspaceRoot); err == nil && len(skills) > 0 {
		b.WriteString("\n## L0 Progressive Skills Index (call load_skill only when relevant)\n")
		for _, s := range skills {
			fmt.Fprintf(&b, "- %s: %s\n", s.Name, s.Description)
		}
	}

	return b.String(), nil
}

func (l *Loader) BuildL1StateBlock(
	goal domain.GoalInput,
	archSpec string,
	activeFeature *domain.FeatureItem,
	compactionSummary string,
) string {
	var b strings.Builder
	b.WriteString("## L1 Active Mission State\n")
	b.WriteString("Goal: ")
	b.WriteString(goal.Goal)
	b.WriteString("\n")

	if len(goal.Attachments) > 0 {
		b.WriteString("\nAttachments:\n")
		for _, att := range goal.Attachments {
			fmt.Fprintf(&b, "- [%s] %s", att.Kind, att.Location)
			if att.Description != "" {
				fmt.Fprintf(&b, " (%s)", att.Description)
			}
			b.WriteString("\n")
		}
	}

	if strings.TrimSpace(archSpec) != "" {
		b.WriteString("\n### Approved Architecture Spec\n")
		b.WriteString(strings.TrimSpace(archSpec))
		b.WriteString("\n")
	}

	if activeFeature != nil {
		b.WriteString("\n### Active Feature Ledger Item\n")
		fmt.Fprintf(&b, "ID: %s\nTitle: %s\nAcceptance Criteria:\n", activeFeature.ID, activeFeature.Title)
		for _, criterion := range activeFeature.AcceptanceCriteria {
			fmt.Fprintf(&b, "- %s\n", criterion)
		}
	}

	if strings.TrimSpace(compactionSummary) != "" {
		b.WriteString("\n### Compacted Prior Progress Summary\n")
		b.WriteString(strings.TrimSpace(compactionSummary))
		b.WriteString("\n")
	}

	return b.String()
}

func (l *Loader) scanTopLevelTopology() (string, error) {
	entries, err := os.ReadDir(l.WorkspaceRoot)
	if err != nil {
		return "", fmt.Errorf("read workspace root: %w", err)
	}

	var lines []string
	for _, entry := range entries {
		name := entry.Name()
		if shouldIgnoreEntry(name) {
			continue
		}
		if entry.IsDir() {
			subEntries, subErr := os.ReadDir(filepath.Join(l.WorkspaceRoot, name))
			if subErr != nil {
				lines = append(lines, fmt.Sprintf("- %s/", name))
				continue
			}
			var children []string
			for _, sub := range subEntries {
				if shouldIgnoreEntry(sub.Name()) {
					continue
				}
				childName := sub.Name()
				if sub.IsDir() {
					childName += "/"
				}
				children = append(children, childName)
			}
			sort.Strings(children)
			if len(children) > 12 {
				children = append(children[:12], fmt.Sprintf("...(+%d more)", len(children)-12))
			}
			if len(children) == 0 {
				lines = append(lines, fmt.Sprintf("- %s/", name))
			} else {
				lines = append(lines, fmt.Sprintf("- %s/ [%s]", name, strings.Join(children, ", ")))
			}
		} else {
			lines = append(lines, fmt.Sprintf("- %s", name))
		}
	}

	sort.Strings(lines)
	if len(lines) == 0 {
		return "(empty workspace)", nil
	}
	return strings.Join(lines, "\n"), nil
}

func (l *Loader) readOptionalFeatureMap() string {
	path := filepath.Join(l.WorkspaceRoot, "docs", "feature-map.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func shouldIgnoreEntry(name string) bool {
	switch name {
	case ".git", ".agentrt", "bin", "vendor", "node_modules", ".DS_Store":
		return true
	default:
		return false
	}
}
