package samplekit

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // The driver.
)

// NeverStored is in the thinking of the model and in the secrets of each sample that a tale makes. No
// stored byte may contain it.
const NeverStored = "barnacle-7f3a"

// tale is a made-up session. The writers of the agents whose history Continua reads whole tell the same
// tales, each in the records of its agent. Their shapes are those that the agents write with a made-up
// model, or for Antigravity and Cursor what is known about their files.
type tale struct {
	name, folder, title string
	// before is how long before Options.End it starts.
	before time.Duration
	turns  []taleTurn
	// goesOn is the tale whose first turn this one starts with, as a fork of it.
	goesOn string
}

type taleTurn struct {
	prompt  string
	answers []taleAnswer
}

type taleAnswer struct {
	text   string
	tokens Tokens
	calls  []taleCall
}

// taleCall is a call of a tool. Each writer has its own names for what it does.
type taleCall struct {
	do action
	// target is the file, the command, the name of the MCP tool, the skill, or the task of the subagent.
	target string
	// server is that of an MCP tool, old and changed are the texts of an edit, and to is what a subagent does.
	server, old, changed string
	arguments            record
	to                   *tale
	output               string
	exit                 int
	took                 time.Duration
	refused, failed      bool
	// open is true for a call without a result.
	open bool
}

type action int

const (
	reads action = iota
	runs
	edits
	asks
	learns
	delegates
)

const (
	tideFolder = "/home/dev/projects/tide-clock"
	taleModel  = "made-up-1"
	taleSkill  = "release-notes"
	skillText  = "---\nname: release-notes\ndescription: Write the release notes.\n---\nGroup the changes by harbor."
)

// skillFile is where the skill of the tales is, below a folder that each agent has its own name for.
func skillFile(agentFolder string) string {
	return tideFolder + "/" + agentFolder + "/skills/" + taleSkill + "/SKILL.md"
}

// tales returns the sample sessions.
func tales() []tale {
	const failure = "--- FAIL: TestWinter (0.00s)\n    clock_test.go:21: got 14:00, want 13:00\nFAIL\nFAIL\ttide-clock\t0.012s\nFAIL\n"
	second := func(n int) time.Duration { return time.Duration(n) * time.Second }
	count := &tale{
		name: "count", folder: tideFolder, title: "Count the callers", turns: []taleTurn{{
			prompt: "Count the callers of Offset.",
			answers: []taleAnswer{
				{text: "I search for them.", tokens: tokens(60, 0, 900, 12), calls: []taleCall{
					{do: runs, target: "grep -rn 'Offset(' .", output: "./clock.go:9: Offset(now)\n./dial.go:4: Offset(t)\n", took: second(1)},
				}},
				{text: "There are two callers.", tokens: tokens(40, 0, 960, 8)},
			},
		}},
	}
	winter := tale{
		name: "winter", folder: tideFolder, title: "Tide clock is late in winter", before: 26 * time.Hour, turns: []taleTurn{
			{prompt: "The tide clock is one hour late in winter. Find out why and fix it.", answers: []taleAnswer{
				{text: "I look at the clock first.", tokens: tokens(1200, 0, 0, 40), calls: []taleCall{
					{do: reads, target: tideFolder + "/clock.go", output: "package tide\n\nconst offset = 1\n", took: second(1)},
					{do: runs, target: "git log --oneline -2", output: "a41c9d0 Add the dial\n77be012 First clock\n", took: second(1)},
				}},
				{text: "The offset never changes. I run the tests.", tokens: tokens(180, 0, 1200, 30), calls: []taleCall{
					{do: runs, target: "go test ./...", output: failure, exit: 1, took: second(4)},
				}},
				{text: "One helper can count the callers.", tokens: tokens(150, 0, 1380, 35), calls: []taleCall{
					{do: delegates, target: "Count the callers", to: count, output: "There are two callers.", took: second(9)},
				}},
				{text: "The offset has to come from the harbor.", tokens: tokens(120, 0, 1530, 60), calls: []taleCall{
					{do: edits, target: tideFolder + "/clock.go", old: "const offset = 1", changed: "var offset = harbor.Offset()", took: second(1)},
					{do: runs, target: "go test ./...", output: "ok  \ttide-clock\t0.011s\n", took: second(4)},
				}},
				{text: "I check the issue and push.", tokens: tokens(140, 0, 1650, 45), calls: []taleCall{
					{do: asks, server: "tracker", target: "get_issue", arguments: record{"id": 41}, output: "Issue 41: late in winter", took: second(2)},
					{do: asks, server: "tracker", target: "close_issue", arguments: record{"id": 41}, output: "the tracker is closed", failed: true, took: second(1)},
					{do: runs, target: "git push", refused: true, took: second(3)},
				}},
				{text: "The clock is right in winter now. The push still needs you.", tokens: tokens(90, 0, 1790, 25)},
			}},
			{prompt: "Write the release notes.", answers: []taleAnswer{
				{tokens: tokens(70, 0, 1880, 15), calls: []taleCall{{do: learns, target: taleSkill, output: skillText, took: second(1)}}},
				{text: "North harbor: the clock is right in winter.", tokens: tokens(60, 0, 1950, 20)},
			}},
		},
	}
	flag := tale{
		name: "flag", folder: parserFolder, title: "Rename the flag", before: 3 * time.Hour, turns: []taleTurn{
			{prompt: "Rename the flag to --strict.", answers: []taleAnswer{
				{text: "I change it and run the linter.", tokens: tokens(800, 0, 0, 50), calls: []taleCall{
					{do: edits, target: parserFolder + "/cli.ts", old: "--exact", changed: "--strict", took: second(1)},
					{do: runs, target: "npx eslint .", output: "\n/home/dev/projects/quill-parser/cli.ts\n  3:7  error  'exact' is not defined  no-undef\n\n✖ 1 problem (1 error, 0 warnings)\n", exit: 1, took: second(3)},
				}},
				{text: "I serve the docs to look at them.", tokens: tokens(90, 0, 850, 20), calls: []taleCall{
					{do: runs, target: "npm run docs", open: true},
				}},
			}},
		},
	}
	summer := tale{
		name: "summer", folder: tideFolder, title: "And in summer?", before: 5 * time.Hour, goesOn: winter.name, turns: []taleTurn{
			winter.turns[0],
			{prompt: "Is it right in summer too?", answers: []taleAnswer{{text: "Yes, the harbor knows both.", tokens: tokens(75, 0, 1880, 12)}}},
		},
	}
	return []tale{winter, summer, flag}
}

// told is a tale with its times, as a writer needs it.
type told struct {
	*tale
	clock time.Time
	// forked is when a fork began, and copies is true in the turn that it has from the other session.
	forked time.Time
	copies bool
}

// turn begins the turn with this index.
func (t *told) turn(i int) {
	t.copies = t.goesOn != "" && i == 0
	if t.goesOn != "" && i == 1 {
		t.clock = t.forked
	}
	t.wait(20 * time.Second)
}

func (t *told) wait(d time.Duration) time.Time {
	t.clock = t.clock.Add(d)
	return t.clock
}

// tell calls write for each tale that the agent can tell. An agent that lacks an action leaves out the calls.
func tell(options Options, lacks []action, forks bool, write func(*told) error) error {
	end := options.End
	if end.IsZero() {
		end = DefaultEnd
	}
	starts := map[string]time.Time{}
	for _, t := range tales() {
		if t.goesOn != "" && !forks {
			continue
		}
		starts[t.name] = end.Add(-t.before).Truncate(time.Millisecond)
		clock := starts[t.name]
		if t.goesOn != "" { // The copy has the times of the first one.
			clock = starts[t.goesOn]
		}
		for i := range t.turns {
			answers := slices.Clone(t.turns[i].answers)
			for j := range answers {
				answers[j].calls = slices.DeleteFunc(slices.Clone(answers[j].calls), func(c taleCall) bool { return slices.Contains(lacks, c.do) })
			}
			t.turns[i].answers = answers
		}
		if err := write(&told{tale: &t, clock: clock, forked: starts[t.name]}); err != nil {
			return fmt.Errorf("write the sample %s: %w", t.name, err)
		}
	}
	return nil
}

// jsonl returns the records as lines.
func jsonl(records []record) []byte {
	lines := make([][]byte, len(records))
	for i, r := range records {
		lines[i] = encode(r)
	}
	return bytes.Join(lines, nil)
}

// makeDatabase makes a SQLite database in dir and calls fill with a function that runs a statement.
func makeDatabase(dir, name, schema string, fill func(run func(query string, arguments ...any)) error) (err error) {
	file := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("create the folder of %s: %w", name, err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		return fmt.Errorf("make %s: %w", name, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("make %s: %w", name, err)
	}
	var failed error
	run := func(query string, arguments ...any) {
		if _, err := tx.ExecContext(ctx, query, arguments...); err != nil {
			failed = errors.Join(failed, fmt.Errorf("write %s: %w", name, err))
		}
	}
	for _, statement := range strings.Split(strings.TrimSpace(schema), ";\n") {
		run(statement)
	}
	return errors.Join(fill(run), failed, tx.Commit())
}
