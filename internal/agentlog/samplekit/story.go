package samplekit

import (
	"fmt"
	"strings"
	"time"
)

// Story is the history of one made-up project, for a test that needs its own one.
type Story struct {
	// Folder is where the sessions worked.
	Folder   string
	Sessions []StorySession
}

// StorySession is one session of Claude Code. Its Name is unique in the project.
type StorySession struct {
	Name string
	// Before is how long before Options.End it started.
	Before time.Duration
	// Skills has the lines of the list of skills that the agent got, such as "tides: Read them".
	Skills []string
	// Tools has the full names of the MCP tools that it had, such as "mcp__tracker__get_issue".
	Tools []string
	Turns []StoryTurn
}

// StoryTurn is one prompt with the steps after it, and what the agent said at the end.
type StoryTurn struct {
	Prompt string
	Steps  []StoryStep
	Answer string
}

// StoryStep is one tool call.
type StoryStep struct {
	Tool   string
	Input  map[string]any
	Output string
	Took   time.Duration
	// Failed is true for a call that the history marks as failed, and Refused for one that the
	// user did not allow.
	Failed, Refused bool
}

// WriteStories writes the sessions to dir, which it creates. The history folder of Claude Code is
// dir/claude/projects.
func WriteStories(dir string, options Options, stories ...Story) error {
	b := &builder{end: options.End, answers: &Answers{}}
	if b.end.IsZero() {
		b.end = DefaultEnd
	}
	for i := range stories {
		for j := range stories[i].Sessions {
			b.story(stories[i].Folder, &stories[i].Sessions[j])
		}
	}
	return writeFiles(dir, b.files)
}

func (b *builder) story(folder string, session *StorySession) {
	_, t := b.session(folder+" "+session.Name, folder, "main", session.Before)
	var context int64 = 18_000
	for i, turn := range session.Turns {
		t.prompt(turn.Prompt)
		if i == 0 {
			t.setup(session)
		}
		for _, step := range turn.Steps {
			c := call{name: step.Tool, input: step.Input, result: step.Output, took: step.Took}
			switch {
			case step.Refused:
				c.mark, c.details = "denied", "User rejected tool use"
			case step.Failed:
				c.mark = "error"
				if step.Tool == "Bash" {
					c.result = "Exit code 1\n" + step.Output
				}
			case step.Tool == "Bash":
				c.details = record{"stdout": step.Output, "stderr": "", "interrupted": false, "isImage": false}
			case step.Tool == "Skill":
				c.details = record{"success": true, "commandName": step.Input["skill"]}
			}
			added := int64(len(step.Output)/4 + 150)
			t.answer(&answer{tokens: tokens(3, added, context, 90), calls: []call{c}})
			context += added
		}
		t.answer(&answer{text: turn.Answer, tokens: tokens(3, 200, context, int64(len(turn.Answer)/4+20))})
	}
	b.add(t)
}

// setup adds the records that say which skills and tools the agent had.
func (t *transcript) setup(session *StorySession) {
	if len(session.Skills) > 0 {
		t.chained("attachment", t.clock, record{"attachment": record{
			"type": "skill_listing", "content": "- " + strings.Join(session.Skills, "\n- "),
			"skillCount": len(session.Skills), "isInitial": true,
		}})
	}
	if len(session.Tools) > 0 {
		t.chained("attachment", t.clock, record{"attachment": record{
			"type": "deferred_tools_delta", "addedNames": session.Tools,
		}})
	}
}

// StoryFile is the path of the history file of a session, below the folder of WriteStories.
func StoryFile(folder, session string) string {
	return mainFile(folder, uuidOf(fmt.Sprintf("session %s %s", folder, session)))
}
