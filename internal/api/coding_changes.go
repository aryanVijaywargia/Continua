package api

import (
	"net/http"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

// ListCodingEffects handles GET /api/coding/changes.
func (s *Server) ListCodingEffects(w http.ResponseWriter, r *http.Request, params ListCodingEffectsParams) {
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		outdated := db.IsOutdated()
		effects, err := answers.Effects(r.Context(), db, &filter)
		return CodingEffects{Changes: mapAll(effects, codingEffect), Advice: present(answers.Advice(effects)), Outdated: outdated}, err
	})
}

func codingEffect(e *answers.Effect) CodingEffect {
	change := CodingEffect{
		Id: e.ID, Kind: CodingEffectKind(e.Kind), Agent: CodingAgentId(e.Agent), At: e.At, Title: homePaths(e.Title), Scope: CodingEffectScope(e.Scope),
		Verdict: CodingEffectVerdict(e.Verdict), Says: e.Says, SessionsBefore: e.Before, SessionsAfter: e.After, Open: e.Open,
		Numbers: mapAll(e.Numbers, func(n *answers.Number) CodingEffectNumber {
			return CodingEffectNumber{
				Kind: CodingEffectNumberKind(n.Kind), Says: homePaths(n.Says), Before: n.Before, After: n.After, Trend: CodingEffectNumberTrend(n.Trend),
			}
		}),
		Beside: present(homePaths(e.Beside)),
	}
	if len(e.Parts) > 0 {
		parts := make([]string, len(e.Parts))
		for i, part := range e.Parts {
			parts[i] = homePaths(part)
		}
		change.Parts = &parts
	}
	if e.Repository.ID != "" {
		repository := codingRepository(&e.Repository)
		change.Repository = &repository
	}
	if !e.Until.IsZero() {
		change.Until = &e.Until
	}
	return change
}
