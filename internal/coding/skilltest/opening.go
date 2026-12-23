package skilltest

import (
	"context"
	"errors"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// Opened is a finished opening check.
type Opened struct {
	*verdict.Opening
	Results []Result
}

// Openings does an opening check: runs with the skill, where the tasks of the plan are requests and kinds says for
// each what it has to do with the skill. Plan.Look is not used. A second run of each request comes only when the
// first does not say enough.
func (p *Plan) Openings(ctx context.Context, kinds map[string]verdict.RequestKind, do func(context.Context, Spec) (*Result, error)) (*Opened, error) {
	// A plan that the rule refuses must not start.
	planned := make([]verdict.Request, 0, len(p.Tasks))
	for _, task := range p.Tasks {
		planned = append(planned, verdict.Request{Kind: kinds[task], Opened: []bool{false}})
	}
	if _, err := verdict.Openings(planned, 0); err != nil {
		return nil, err
	}
	g := &game{plan: p, do: do, kinds: kinds}
	if err := g.open(); err != nil {
		return nil, err
	}
	defer func() { _ = unlockFile(g.log) }()
	for number := 1; number <= 2; number++ {
		specs := make([]Spec, 0, len(p.Tasks))
		for _, task := range p.Tasks {
			if number == 1 || kinds[task] != verdict.Far {
				specs = append(specs, Spec{Task: task, With: true, Number: number})
			}
		}
		g.of += len(specs)
		if err := g.round(ctx, number, specs); err != nil {
			return nil, err
		}
		requests, lost := g.requests(kinds, number)
		o, err := verdict.Openings(requests, lost)
		if err != nil {
			return nil, err
		}
		if o.Reach != verdict.OneMoreRun {
			return &Opened{Opening: o, Results: g.results}, nil
		}
	}
	return nil, errors.New("the rule has no answer after the last run")
}

// requests has the results up to this number, in the form of the rule.
func (g *game) requests(kinds map[string]verdict.RequestKind, number int) (requests []verdict.Request, lost int) {
	for _, task := range g.plan.Tasks {
		request := verdict.Request{Kind: kinds[task]}
		for i := range g.results {
			switch r := &g.results[i]; {
			case r.Task != task || r.Number > number || r.Broken.IsPause():
			case r.Broken != "":
				lost++
			default:
				request.Opened = append(request.Opened, r.Opened)
			}
		}
		requests = append(requests, request)
	}
	return requests, lost
}
