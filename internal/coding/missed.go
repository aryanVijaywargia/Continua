package coding

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

const (
	// missedFor is how far back Continua looks for a prompt that a skill could have helped with.
	missedFor = 60 * 24 * time.Hour
	// missedWords is how many words of the skill a prompt has to have that few other prompts have.
	missedWords = 3
	// commonShare is from which share of the prompts a word is common: one in so many.
	commonShare = 10
	// promptStart is how much of a prompt counts. What comes later is often a pasted text.
	promptStart = 1_000
	// shownPrompt is how many characters of it an answer has.
	shownPrompt = 160
)

// Missed is a prompt with words of a skill, after which nobody opened the skill.
type Missed struct {
	SessionID string
	At        time.Time
	// Prompt is the start of it, and Words what it shares with the skill.
	Prompt string
	Words  []string
}

// MissedOpenings looks for prompts of the last weeks that a skill was maybe made for, in the sessions
// that had it and did not open it. Words are a weak sign, so this is a question to the user and never a
// finding. looked is how many prompts it compared.
func (db *DB) MissedOpenings(ctx context.Context, name, description string, filter *Filter, limit int, now time.Time) (missed []Missed, looked int, err error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, 0, err
	}
	listed, err := db.q.ListListed(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list the skills of the sessions: %w", err)
	}
	inUse, err := db.q.ListSkillsInSessions(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list the open skills of the sessions: %w", err)
	}
	had := map[int64]bool{}
	for _, row := range listed {
		if row.Name == name && agentlog.ExtensionKind(row.Kind) == agentlog.Skill {
			had[row.Session] = true
		}
	}
	// The folder of a skill of a plugin has only the last part of its name.
	folder := name[strings.LastIndexByte(name, ':')+1:]
	for _, row := range inUse {
		if row.Name == name || row.Name == folder {
			delete(had, row.Session)
		}
	}
	sessions := map[int64]*Session{}
	var ids []int64
	for i := range all {
		if s := &all[i]; had[s.row.ID] && filter.hasProject(s) && filter.hasAgent(s) && filter.hasMachine(s) && now.Sub(s.StartedAt) < missedFor {
			sessions[s.row.ID] = s
			ids = append(ids, s.row.ID)
		}
	}
	if len(ids) == 0 {
		return nil, 0, nil
	}
	prompts, err := inParts(ctx, "typed requests", ids, db.q.ListTypedRequests)
	if err != nil {
		return nil, 0, err
	}
	of := wordsOf(folder + " " + description)
	texts, common := make([]map[string]string, len(prompts)), map[string]int{}
	for i := range prompts {
		texts[i] = wordsOf(startOf(prompts[i].Prompt))
		for word := range texts[i] {
			common[word]++
		}
	}
	isNamed := regexp.MustCompile(`(?i)(?:^|[^\w-])` + regexp.QuoteMeta(folder) + `(?:$|[^\w-])`)
	for i := range prompts {
		m := missedIn(&prompts[i], sessions[prompts[i].Session])
		if m == nil {
			continue
		}
		for word, written := range texts[i] {
			if _, ok := of[word]; ok && common[word]*commonShare <= max(len(prompts), 3*commonShare) {
				m.Words = append(m.Words, written)
			}
		}
		// A name of one word, such as "review", is in many prompts that do not mean the skill.
		if len(m.Words) < missedWords && (!strings.Contains(folder, "-") || !isNamed.MatchString(m.Prompt)) {
			continue
		}
		slices.Sort(m.Words)
		m.Prompt = shorten(strings.Join(strings.Fields(m.Prompt), " "), shownPrompt)
		missed = append(missed, *m)
	}
	slices.SortStableFunc(missed, func(a, b Missed) int { return cmp.Or(cmp.Compare(len(b.Words), len(a.Words)), b.At.Compare(a.At)) })
	return missed[:min(limit, len(missed))], len(prompts), nil
}

func missedIn(row *codingsqlite.ListTypedRequestsRow, s *Session) *Missed {
	if s == nil || strings.HasPrefix(row.Prompt, "/") || strings.HasPrefix(row.Prompt, "$") {
		return nil // The user said what to use.
	}
	return &Missed{SessionID: s.ID, At: timeOf(row.StartedAt), Prompt: startOf(row.Prompt)}
}

func startOf(prompt string) string {
	return shorten(strings.TrimSpace(insideTags(prompt)), promptStart)
}

var (
	word     = regexp.MustCompile(`\pL[\pL\pN]{3,}`)
	emptyOne = strings.Fields("about above after again agent also always anything because been before being below code " +
		"could does done each else every file files find first from give goes have help here into just know last like look " +
		"make many more most much must need next only other over please project same should show skill some something sure task tell " +
		"than that their them then there these they thing think this those through time under until user used uses using want what " +
		"when where which while will with without work would write your")
)

// wordsOf returns the words of a text that say what it is about, each by its stem.
func wordsOf(text string) map[string]string {
	words := map[string]string{}
	for _, w := range word.FindAllString(strings.ToLower(text), -1) {
		if !slices.Contains(emptyOne, w) {
			words[stem(w)] = w
		}
	}
	return words
}

// stem takes the common endings off, so that "deploys" and "deploying" are the same word.
func stem(w string) string {
	for _, end := range []string{"ing", "ies", "ed", "es", "s", "e", "y"} {
		if rest, ok := strings.CutSuffix(w, end); ok && len(rest) >= 4 {
			return rest
		}
	}
	return w
}
