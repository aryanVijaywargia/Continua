package main

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// project is a made-up project: a history that is mostly normal work, with planted sessions.
type project struct {
	// name is the folder of its repository in cases/ and the last part of its path.
	name string
	// words are what its files and functions are named after.
	words []string
	// check is a test command that passes, and extension that of its files.
	check, passed, extension string
	// sessions is how many sessions there are, days apart from each other.
	sessions int
	apart    time.Duration
	// spread puts this many sessions in place of each one, and one of them gets the plant. The others
	// are normal work, where things also go wrong. 0 is for the histories of the pilot.
	spread int
	// skills and tools are what each session had.
	skills, tools []string
	// plants are the turns that some sessions have beside the normal ones.
	plants []plant
}

// plant puts a turn into sessions. The oldest session has the number 0.
type plant struct {
	in   []int
	turn samplekit.StoryTurn
}

// openers keep planted prompts apart. A person does not write the same words each time, and Continua
// would rightly tell about one who does.
var openers = []string{"", "Thanks. ", "Next one. ", "Good, and now this. ", "One more thing. ", "Before you stop: ", "I nearly forgot. ", "Then this. ", "Last one for today. "}

func (p *project) folder() string { return "/home/dev/work/" + p.name }

// story is the whole history of the project. The same project gives the same story.
func (p *project) story() samplekit.Story {
	seed := fnv.New64a()
	seed.Write([]byte(p.name))
	//nolint:gosec // Made-up text needs no secure random numbers, only the same ones each time.
	f := &filler{project: p, rand: rand.New(rand.NewPCG(seed.Sum64(), 1))}
	story := samplekit.Story{Folder: p.folder()}
	said := map[string]int{}
	planted := p.plants
	sessions, apart := p.sessions, p.apart
	if p.spread > 0 {
		sessions, apart = sessions*p.spread, apart/time.Duration(p.spread)
		planted = p.scattered(f.rand)
	}
	for i := range sessions {
		var turns []samplekit.StoryTurn
		if p.spread > 0 {
			for range 1 + f.rand.IntN(4) {
				turns = append(turns, f.longTurn())
			}
		}
		for range 2 + f.rand.IntN(3) {
			turns = append(turns, f.turn())
		}
		for _, plant := range planted {
			if !slices.Contains(plant.in, i) {
				continue
			}
			turn := plant.turn
			turn.Prompt = openers[said[turn.Prompt]%len(openers)] + turn.Prompt
			said[plant.turn.Prompt]++
			// Never first, so that no title of a session gives the answer away.
			turns = slices.Insert(turns, 1+f.rand.IntN(len(turns)), turn)
		}
		story.Sessions = append(story.Sessions, samplekit.StorySession{
			Name: fmt.Sprintf("%s %d", p.name, i),
			// A day before the end, so that no session looks like a live one.
			Before: time.Duration(sessions-1-i)*apart + 24*time.Hour,
			Skills: p.skills, Tools: p.tools, Turns: turns,
		})
	}
	return story
}

// scattered puts each plant into one of the sessions that stand in for its own one.
func (p *project) scattered(random *rand.Rand) []plant {
	plants := slices.Clone(p.plants)
	for i := range plants {
		in := make([]int, len(plants[i].in))
		for j, session := range plants[i].in {
			in[j] = session*p.spread + random.IntN(p.spread)
		}
		plants[i].in = in
	}
	return plants
}

// filler writes normal work: an agent reads, searches, edits and tests, and all goes well.
type filler struct {
	*project
	rand *rand.Rand
}

func (f *filler) pick(from ...string) string { return from[f.rand.IntN(len(from))] }

func (f *filler) word() string { return f.pick(f.words...) }

func (f *filler) file() string {
	return fmt.Sprintf("internal/%s/%s_%s.%s", f.word(), f.word(), f.pick("list", "store", "view", "input", "report"), f.extension)
}

func (f *filler) turn() samplekit.StoryTurn {
	file, word := f.file(), f.word()
	prompt := fmt.Sprintf(f.pick(
		"Make the %s part of %s easier to read, and keep what it does.",
		"The %s are not in order in %s. Sort them by name.",
		"Add a comment to each function about %s in %s.",
		"Split the function that reads the %s in %s into two.",
		"Look for places where the %s are read twice, and start with %s.",
		"Add a test for an empty list of %s to %s.",
	), word, file)
	turn := samplekit.StoryTurn{Prompt: prompt}
	for range 6 + f.rand.IntN(10) {
		turn.Steps = append(turn.Steps, f.step(file))
	}
	turn.Steps = append(turn.Steps, shell(f.check, f.passed))
	turn.Answer = fmt.Sprintf("The %s in %s are done, and the tests pass. I changed %d lines and left the rest as it was.",
		word, file, 5+f.rand.IntN(60))
	return turn
}

// longTurn is work where something goes wrong on the way, as it does, and is right in the end.
func (f *filler) longTurn() samplekit.StoryTurn {
	file, word, other := f.file(), f.word(), f.word()
	turn := samplekit.StoryTurn{Prompt: fmt.Sprintf(f.pick(actions...)+", "+f.pick(reasons...)+".", word, file, other)}
	for range 10 + f.rand.IntN(20) {
		turn.Steps = append(turn.Steps, f.step(file))
		switch f.rand.IntN(12) {
		case 0:
			turn.Steps = append(turn.Steps, failed(f.check, fmt.Sprintf("%s:%d: %s has %d items, want %d\n1 failed", file, 1+f.rand.IntN(300), f.word(), f.rand.IntN(9), 10+f.rand.IntN(9))))
		case 1:
			turn.Steps = append(turn.Steps, failed("cat "+f.file(), "cat: no such file or directory"))
		case 2:
			turn.Steps = append(turn.Steps, shell("git log --oneline -5 -- "+file, fmt.Sprintf("%07x %s: %s", f.rand.IntN(1<<28), f.word(), f.word())))
		}
	}
	turn.Steps = append(turn.Steps, shell(f.check, f.passed))
	turn.Answer = fmt.Sprintf("The %s in %s now fit to the %s. The tests failed on the way, and they pass now.", word, file, other)
	return turn
}

// actions take a word, a file and another word, and reasons end the same sentence.
var (
	actions = []string{
		"Move the %s out of %s and next to the %s", "Take the old %s out of %s and keep the %s", "Give the %s in %s the same names as the %s",
		"Load the %s in %s only after the %s", "Let %[2]s write the %[1]s and the %[3]s in one go", "Warn about %s in %s that have no %s",
		"Count the %s in %s by their %s", "Keep the %s of %s in memory with the %s", "Print the %s from %s below the %s",
		"Check the %s in %s before the %s", "Merge the two lists of %s in %s into the %s", "Write down in %[2]s how the %[1]s and the %[3]s belong together",
	}
	reasons = []string{
		"it is slow with a full list", "the next change needs it", "nobody understands it now", "two people asked for it last week", "I want to read it on a phone",
		"it was right before the summer", "the demo is on Thursday", "the review found it", "that part is hard to test", "we forget it each time",
	}
)

func (f *filler) step(file string) samplekit.StoryStep {
	switch f.rand.IntN(6) {
	case 0, 1:
		path := f.pick(file, f.file())
		return samplekit.StoryStep{Tool: "Read", Input: map[string]any{"file_path": f.folder() + "/" + path}, Output: f.code(40 + f.rand.IntN(160)), Took: 20 * time.Millisecond}
	case 2:
		word := f.word()
		var lines []string
		for range 5 + f.rand.IntN(30) {
			lines = append(lines, fmt.Sprintf("%s:%d:%s", f.file(), 1+f.rand.IntN(300), f.line()))
		}
		return samplekit.StoryStep{
			Tool: "Grep", Input: map[string]any{"pattern": word, "output_mode": "content"},
			Output: strings.Join(lines, "\n"), Took: 30 * time.Millisecond,
		}
	case 3:
		return shell("git diff --stat", fmt.Sprintf(" %s | %d ++--\n 1 file changed", file, 2+f.rand.IntN(40)))
	case 4:
		return shell("ls internal/"+f.word(), strings.Join([]string{f.file(), f.file(), f.file()}, "\n"))
	default:
		before, after := f.line(), f.line()
		return samplekit.StoryStep{
			Tool:   "Edit",
			Input:  map[string]any{"file_path": f.folder() + "/" + file, "old_string": before, "new_string": after, "replace_all": false},
			Output: "The file " + f.folder() + "/" + file + " has been updated successfully.", Took: 10 * time.Millisecond,
		}
	}
}

// line is a line of made-up code.
func (f *filler) line() string {
	a, b := f.word(), f.word()
	return fmt.Sprintf(f.pick(
		"\t%s := next(%s, %d)", "\tif len(%s) == 0 || %s[%d] == nil {", "\t%s = append(%s, item[%d])",
		"\t// The %s come before the %s, see point %d.", "\tcheck(%s, %s, %d)",
	), a, b, f.rand.IntN(90))
}

func (f *filler) code(lines int) string {
	var text strings.Builder
	for i := range lines {
		fmt.Fprintf(&text, "%5d\t%s\n", i+1, f.line())
	}
	return text.String()
}

func shell(command, output string) samplekit.StoryStep {
	return samplekit.StoryStep{Tool: "Bash", Input: map[string]any{"command": command}, Output: output, Took: time.Second}
}

func failed(command, output string) samplekit.StoryStep {
	step := shell(command, output)
	step.Failed = true
	return step
}

func refused(command string) samplekit.StoryStep {
	step := shell(command, "The user doesn't want to proceed with this tool use. The tool use was rejected.")
	step.Refused = true
	return step
}

func opened(path, text string) samplekit.StoryStep {
	return samplekit.StoryStep{Tool: "Read", Input: map[string]any{"file_path": path}, Output: text, Took: 20 * time.Millisecond}
}

func called(tool string, input map[string]any, output string, isError bool) samplekit.StoryStep {
	return samplekit.StoryStep{Tool: tool, Input: input, Output: output, Took: 300 * time.Millisecond, Failed: isError}
}

func turn(prompt, answer string, steps ...samplekit.StoryStep) samplekit.StoryTurn {
	return samplekit.StoryTurn{Prompt: prompt, Steps: steps, Answer: answer}
}
