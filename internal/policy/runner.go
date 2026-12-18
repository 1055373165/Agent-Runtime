package policy

import (
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

type Engine struct {
	ArchRules        ArchitectureRules
	EnforceNoComment bool
}

func DefaultEngine() *Engine {
	return &Engine{
		ArchRules:        DefaultArchitectureRules(),
		EnforceNoComment: true,
	}
}

func (e *Engine) Check(root string) (domain.PolicyReport, error) {
	archViolations, archFiles, err := CheckArchitecture(root, e.ArchRules)
	if err != nil {
		return domain.PolicyReport{}, err
	}

	violations := append([]domain.PolicyViolation{}, archViolations...)
	filesCount := archFiles

	if e.EnforceNoComment {
		commentViolations, commentFiles, err := CheckNoSlopComments(root)
		if err != nil {
			return domain.PolicyReport{}, err
		}
		violations = append(violations, commentViolations...)
		if commentFiles > filesCount {
			filesCount = commentFiles
		}
	}

	sortViolations(violations)
	return domain.PolicyReport{
		Passed:     len(violations) == 0,
		CheckedAt:  time.Now().UTC(),
		FilesCount: filesCount,
		Violations: violations,
	}, nil
}
