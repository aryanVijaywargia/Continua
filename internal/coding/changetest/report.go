package changetest

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// Report is what a test came to. It is a file, with the ids of the sessions and commits and none of their text.
type Report struct {
	// Line is the one of the change, whose id can come back for another one after the user deleted all.
	Line       string    `json:"line"`
	Model      string    `json:"model"`
	Versions   []string  `json:"versions"`
	FinishedAt time.Time `json:"finished_at"`

	Verdict *verdict.ChangeVerdict `json:"verdict"`
	// Kinds are what the runs were searched for.
	Kinds    []string        `json:"kinds"`
	Requests []RequestResult `json:"requests"`
	// LeftOut are the tasks that were tried before the start and could not pass.
	LeftOut []LeftOut `json:"left_out,omitempty"`

	Runs    int     `json:"runs"`
	Dollars float64 `json:"dollars"`
	// ReadWithout and ReadWith are the tokens that the agent read in the first run of each request.
	ReadWithout int64 `json:"read_without"`
	ReadWith    int64 `json:"read_with"`
}

// RequestResult is how a request went, in its first run on each side.
type RequestResult struct {
	Session string    `json:"session,omitempty"`
	Change  string    `json:"change,omitempty"`
	At      time.Time `json:"at"`
	Without Went      `json:"without"`
	With    Went      `json:"with"`
	// Worse is true when it was right without the line and wrong with it each time.
	Worse bool `json:"worse"`
}

// Name says what the task was.
func (r *RequestResult) Name() string {
	if r.Change != "" {
		return "commit " + ShortID(r.Change)
	}
	return "request"
}

// Went is how a run went.
type Went struct {
	Word   Word `json:"word"`
	CameUp bool `json:"came_up"`
}

// Word says if a run did its work.
type Word string

// The words.
const (
	Right   Word = "right"
	Wrong   Word = "wrong"
	Unclear Word = "unclear"
)

func wentOf(runs []verdict.ChangeRun) Went {
	went := Went{Word: Unclear}
	if len(runs) == 0 {
		return went
	}
	went.CameUp = runs[0].CameUp()
	switch {
	case runs[0].Right:
		went.Word = Right
	case runs[0].Wrong:
		went.Word = Wrong
	}
	return went
}

func (t *Test) report(results []skilltest.Result) *Report {
	r := &Report{Line: t.line(), Model: t.Model, FinishedAt: time.Now().UTC(), Runs: len(results), Versions: []string{}, Kinds: []string{}, LeftOut: t.leftOut}
	for i := range results {
		one := &results[i]
		r.Dollars += one.Dollars
		if one.Version != "" && !slices.Contains(r.Versions, one.Version) {
			r.Versions = append(r.Versions, one.Version)
		}
		switch {
		case one.Broken != "" || one.Number != 1:
		case one.With:
			r.ReadWith += one.Read
		default:
			r.ReadWithout += one.Read
		}
	}
	for _, fault := range t.Faults {
		if !slices.Contains(r.Kinds, fault.Kind) {
			r.Kinds = append(r.Kinds, fault.Kind)
		}
	}
	pairs := pairsOf(len(t.Requests), results)
	r.Verdict, _ = verdict.Change(pairs, len(t.Faults) > 0)
	for i := range t.Requests {
		r.Requests = append(r.Requests, RequestResult{
			Session: t.Requests[i].Session, Change: t.Requests[i].Change, At: t.Requests[i].At, Without: wentOf(pairs[i].Without), With: wentOf(pairs[i].With),
			Worse: slices.Contains(r.Verdict.Worse, i),
		})
	}
	return r
}

// Tone is what a result asks of the person.
type Tone string

// The tones.
const (
	Good   Tone = "good"
	Bad    Tone = "bad"
	NotYet Tone = "not_sure"
)

// Headline says the result in one line.
func (r *Report) Headline() (string, Tone) {
	v := r.Verdict
	works := v.Kept >= verdict.FewestRequests && !slices.ContainsFunc(r.Requests, func(one RequestResult) bool {
		return one.Without.Word == Right && one.With.Word != Right
	})
	switch {
	case len(v.Worse) == 1:
		return "With this line, one of the earlier tasks does not work any more", Bad
	case len(v.Worse) > 1:
		return fmt.Sprintf("With this line, %d of the earlier tasks do not work any more", len(v.Worse)), Bad
	case v.Problem == verdict.Gone && works:
		return "The line works: the problem was gone, and the earlier tasks still work", Good
	case v.Problem == verdict.Gone:
		return "The problem was gone with the line. It is not clear if the earlier tasks still work", NotYet
	case v.Problem == verdict.NoFewer:
		return "The problem did not get smaller with the line in these runs", NotYet
	case works && v.Problem == verdict.NotAsked:
		return "The earlier tasks still work with the line", Good
	case works:
		return "The earlier tasks still work. It is not clear yet if the line helps", NotYet
	}
	return fmt.Sprintf("Not sure: %d runs do not say enough", r.Runs), NotYet
}

// problemNames say what came up, for the kinds that a run can show.
var problemNames = map[string]string{
	string(coding.FindingUnmarked):      "A check ran in a way that can hide its error",
	string(coding.FindingWorkedInstead): "The command that fails was tried again",
	string(coding.HabitLargeOutput):     "The large result was read whole",
}

// Says are the sentences below the headline.
func (r *Report) Says() []string {
	v, n := r.Verdict, len(r.Requests)
	says := []string{}
	if v.Problem == verdict.NotAsked {
		says = append(says, "These runs can't show the problem itself, because it needs something that a copy of your project does not have, or no rule of Continua sees it.")
	} else {
		name := "The problem came up"
		if len(r.Kinds) == 1 && problemNames[r.Kinds[0]] != "" {
			name = problemNames[r.Kinds[0]]
		}
		text := fmt.Sprintf("%s in %d of %d tasks without the line, and in %d with it.", name, v.Without, v.Seen, v.With)
		switch {
		case v.Seen == 0:
			text = "No task had runs that could show the problem on both sides."
		case v.Problem == verdict.Fewer:
			text += " With so few runs that can be chance."
		case v.Problem == verdict.NotSeen:
			text += " So nobody can say if the line helps."
		}
		if left := n - v.Seen; left > 0 && v.Seen > 0 {
			text += fmt.Sprintf(" The runs of the other %d could not show it.", left)
		}
		says = append(says, text)
	}
	text := fmt.Sprintf("%d of %d tasks came out right both with the line and without it.", v.Kept, n)
	switch len(v.Worse) {
	case 0:
	case 1:
		text += " One was right without the line and wrong with it, 3 times in a row."
	default:
		text += fmt.Sprintf(" %d were right without the line and wrong with it, 3 times in a row.", len(v.Worse))
	}
	switch v.OnceWorse {
	case 0:
	case 1:
		text += " One went wrong only with the line at first, but not each time it ran again, so that can be chance."
	default:
		text += fmt.Sprintf(" %d went wrong only with the line at first, but not each time they ran again, so that can be chance.", v.OnceWorse)
	}
	says = append(says, text)
	if r.ReadWithout > 0 && r.ReadWith > 0 {
		share := 100 * (float64(r.ReadWith)/float64(r.ReadWithout) - 1)
		switch {
		case math.Abs(share) < 5:
			says = append(says, "The agent read about as many tokens with the line.")
		case share < 0:
			says = append(says, fmt.Sprintf("The agent read %.0f%% fewer tokens with the line. In so few runs that can be chance.", -share))
		default:
			says = append(says, fmt.Sprintf("The agent read %.0f%% more tokens with the line. In so few runs that can be chance.", share))
		}
	}
	if text := leftOutText(r.LeftOut); text != "" {
		says = append(says, text)
	}
	return says
}

// RightMeans says how the runs are judged.
const RightMeans = "Right means: Claude Code came to its end, changed files, and its last test, build or lint after that passed. Whether the result is what you wanted, nobody looked at."

// Text is the whole result for a terminal.
func (r *Report) Text() string {
	var text strings.Builder
	headline, _ := r.Headline()
	fmt.Fprintf(&text, "%s.\n\n", headline)
	for _, line := range r.Says() {
		fmt.Fprintf(&text, "%s\n", line)
	}
	fmt.Fprintf(&text, "\n  task            of            without the line   with it\n")
	for i := range r.Requests {
		one := &r.Requests[i]
		fmt.Fprintf(&text, "  %-15s %-13s %-18s %s\n", one.Name(), one.At.Local().Format("2 Jan 2006"), one.Without.Word, one.With.Word)
	}
	fmt.Fprintf(&text, "\n%s\n%d runs with %s.\n", RightMeans, r.Runs, r.Model)
	return text.String()
}

// Last is the report of the last finished test of a change, or nil.
func Last(data string, change *coding.SetupChange) (*Report, error) {
	folder := folderOf(data, change)
	last, err := lastStart(folder)
	if err != nil {
		return nil, err
	}
	for ; last > 0; last-- {
		report, _, err := endOf(filepath.Join(folder, strconv.Itoa(last)))
		if err != nil || report != nil && report.Line == lineOf(change) {
			return report, err
		}
	}
	return nil, nil //nolint:nilnil // There was none yet.
}
