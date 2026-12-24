package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/changetest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// GetCodingChangeTest handles GET /api/coding/changes/{id}/test.
func (s *Server) GetCodingChangeTest(w http.ResponseWriter, r *http.Request, id string) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		change, err := db.SetupChange(r.Context(), id)
		if err != nil {
			return nil, err
		}
		answer := CodingChangeTest{Requests: []CodingChangeTestRequest{}}
		last, err := changetest.Last(s.coding.Folder(), change)
		if err != nil {
			return nil, err
		}
		if last != nil {
			answer.Result = codingChangeTestResult(last)
		}
		noStart, err := changetest.NoStart(s.coding.Folder(), change)
		if err != nil {
			return nil, err
		}
		answer.NoStart = present(noStart)
		offer, err := changetest.Look(r.Context(), db, changetest.PlaceOf(s.coding.Folder()), change)
		if errors.Is(err, changetest.ErrNoTest) {
			answer.WhyNot = present(homePaths(changetest.WhyNot(err)))
			return answer, nil
		}
		if err != nil {
			return nil, err
		}
		command := changetest.Command(change)
		if last != nil {
			command += " --again"
		}
		usual, most := verdict.ChangeRuns(len(offer.Requests))
		answer.Command, answer.UsualRuns, answer.MostRuns, answer.ShowsProblem = &command, &usual, &most, offer.Unseen == ""
		answer.Unseen = present(offer.Unseen)
		answer.Requests = mapAll(offer.Requests, func(request *changetest.Request) CodingChangeTestRequest {
			one := CodingChangeTestRequest{SessionId: present(request.Session), At: request.At}
			if request.Change != "" {
				one.Commit, one.Title = present(request.ID()), present(request.Title())
			}
			return one
		})
		return answer, nil
	})
}

func codingChangeTestResult(r *changetest.Report) *CodingChangeTestResult {
	return &CodingChangeTestResult{
		Answer: *codingChangeTestAnswer(r), Says: r.Says(), RightMeans: changetest.RightMeans, Model: r.Model, Runs: r.Runs,
		Requests: mapAll(r.Requests, func(request *changetest.RequestResult) CodingChangeTestRow {
			return CodingChangeTestRow{
				SessionId: present(request.Session), Commit: present(changetest.ShortID(request.Change)), At: request.At,
				Without: CodingChangeTestWord(request.Without.Word), With: CodingChangeTestWord(request.With.Word),
			}
		}),
	}
}

func codingChangeTestAnswer(r *changetest.Report) *CodingChangeTestAnswer {
	headline, tone := r.Headline()
	return &CodingChangeTestAnswer{Headline: headline, Tone: CodingChangeTestAnswerTone(tone), FinishedAt: r.FinishedAt}
}

// codingTested gives each added line the answer of its last test, or why there can be none.
func (s *Server) codingTested(ctx context.Context, db *coding.DB, items []answers.SetupItem) ([]CodingSetupItem, error) {
	mapped, place := mapAll(items, codingSetupItem), changetest.PlaceOf(s.coding.Folder())
	for i := range items {
		change := items[i].Added()
		if change == nil {
			continue
		}
		last, err := changetest.Last(s.coding.Folder(), change)
		if err != nil {
			return nil, err
		}
		if last != nil {
			mapped[i].Test = codingChangeTestAnswer(last)
		}
		if err := changetest.CanTest(ctx, db, place, change); errors.Is(err, changetest.ErrNoTest) {
			mapped[i].NoTest = present(homePaths(changetest.WhyNot(err)))
		} else if err != nil {
			return nil, err
		}
	}
	return mapped, nil
}
