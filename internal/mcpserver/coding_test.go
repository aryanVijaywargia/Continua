package mcpserver_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/mcpserver"
)

// codingCaps is how many bytes an answer of each tool has at most.
var codingCaps = map[string]int{
	"coding_check_command": 1536, "coding_overview": 4096, "coding_suggestions": 6144,
	"coding_extensions": 4096, "coding_search": 5120, "coding_open": 6144, "coding_checkup": 4096,
	"coding_clean_up": 6144, "coding_changes": 4096, "coding_skills": 6144, "coding_skill_test": 8192,
}

// codingFile imports the made-up history with the planted facts.
func codingFile(t *testing.T) (string, *samplekit.Facts) {
	t.Helper()
	dir := t.TempDir()
	facts, err := samplekit.WriteFacts(dir, samplekit.Options{End: time.Now()})
	require.NoError(t, err)
	return importHistory(t, dir), facts
}

// importHistory reads the made-up history in dir into a coding.db that the user allowed.
func importHistory(t *testing.T, dir string) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(dir, "coding.db")
	service := coding.NewService(path)
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	_, err = db.ReadOnce(ctx, claudecode.NewHistory(filepath.Join(dir, "claude", "projects")))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	return path
}

// codingClient connects to a server with only the tools about coding agents.
type codingClient struct {
	*mcp.ClientSession
	// said has every answer so far.
	said []string
}

func newCodingClient(t *testing.T, path, folder string) *codingClient {
	t.Helper()
	// The setup of the user has what no session of the made-up history uses.
	home := t.TempDir()
	places := agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json")}
	skill := filepath.Join(places.ClaudeFolder, "skills", "pdf-forms")
	require.NoError(t, os.MkdirAll(skill, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: pdf-forms\n---\n"), 0o600))
	require.NoError(t, os.WriteFile(places.ClaudeState, []byte(`{"mcpServers": {"calendar": {"command": "npx"}}}`), 0o600))
	server, err := mcpserver.New(&mcpserver.Options{ConsoleURL: consoleURL, Coding: &mcpserver.Coding{Path: path, Folder: folder, Places: places}})
	require.NoError(t, err)
	return &codingClient{ClientSession: connect(t, server)}
}

func (c *codingClient) call(t *testing.T, tool string, args map[string]any) (text string, failed bool) {
	t.Helper()
	result, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	require.NoError(t, err)
	text = result.Content[0].(*mcp.TextContent).Text
	assert.LessOrEqual(t, len(text), codingCaps[tool], "%s %v", tool, args)
	c.said = append(c.said, text)
	return text, result.IsError
}

func (c *codingClient) ask(t *testing.T, tool string, args map[string]any) map[string]any {
	t.Helper()
	text, failed := c.call(t, tool, args)
	require.False(t, failed, text)
	var answer map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &answer), text)
	return answer
}

func list(answer map[string]any, name string) []map[string]any {
	values, _ := answer[name].([]any)
	objects := make([]map[string]any, len(values))
	for i := range values {
		objects[i] = values[i].(map[string]any)
	}
	return objects
}

var anID = regexp.MustCompile(`"(?:claim|session|request|step)_[^"]+"`)

// Every planted fact is in the answers, and no trap, no secret and no word of another project.
// Each id in an answer opens.
func TestCoding_Facts(t *testing.T) {
	path, facts := codingFile(t)
	c := newCodingClient(t, path, facts.Folder)

	var said strings.Builder
	for _, focus := range []string{"all", "problems", "cost", "skills"} {
		for _, scope := range []string{"project", "setup"} {
			answer := c.ask(t, "coding_overview", map[string]any{"focus": focus, "scope": scope, "days": 90})
			assert.Equal(t, facts.Name, answer["project"])
			sessions := answer["done"].(map[string]any)["sessions"]
			if scope == "project" {
				assert.EqualValues(t, facts.Sessions, sessions)
			} else {
				assert.Greater(t, sessions, float64(facts.Sessions))
				assert.EqualValues(t, 1, answer["other_projects"])
			}
			assert.Equal(t, focus == "cost", answer["spent_on"] != nil, focus)
			if focus == "cost" {
				shares, last := 0.0, 1.0
				for _, part := range list(answer, "spent_on") {
					share, _ := part["share"].(float64) // It is not there when it rounds to 0.
					assert.LessOrEqual(t, share, last, "the largest part comes first")
					shares, last = shares+share, share
				}
				assert.InDelta(t, 1, shares, 0.03)
				assert.Contains(t, answer["cost_note"], "list prices")
			}
			for _, claim := range list(answer, "claims") {
				said.WriteString(claim["kind"].(string) + " " + claim["says"].(string) + "\n")
			}
		}
	}
	for _, fact := range facts.Facts {
		assert.Regexp(t, "(?m)^"+fact.Kind+" .*"+regexp.QuoteMeta(fact.About), said.String())
	}

	suggested := c.ask(t, "coding_suggestions", map[string]any{"limit": 20})
	// These are the pages of web/src/pages/coding/codingRoutes.tsx.
	assert.Regexp(t, `/agents/suggestions$`, suggested["url"])
	assert.Regexp(t, `/agents/suggestions/[0-9a-f]+$`, c.ask(t, "coding_open", map[string]any{"id": list(suggested, "suggestions")[0]["id"]})["url"])
	c.ask(t, "coding_extensions", nil)
	c.ask(t, "coding_extensions", map[string]any{"scope": "setup"})
	c.ask(t, "coding_extensions", map[string]any{"name": "tracker"})
	everywhere := list(c.ask(t, "coding_extensions", map[string]any{"name": "tracker", "scope": "setup"}), "extensions")
	require.Len(t, everywhere, 1)
	assert.Len(t, everywhere[0]["tools"], 1, "a tool of the other project has no name here")
	assert.Greater(t, everywhere[0]["uses"], float64(8))
	for _, query := range []string{"check:ports", "release notes", "orders berth", "crane slow", "accepted"} {
		assert.NotEmpty(t, list(c.ask(t, "coding_search", map[string]any{"query": query}), "sessions"), query)
	}
	opened := map[string]bool{}
	for range 2 { // The ids in what the first ones open too.
		for _, id := range anID.FindAllString(strings.Join(c.said, "\n"), -1) {
			if id = strings.Trim(id, `"`); !opened[id] && len(opened) < 150 {
				opened[id] = true
				assert.Equal(t, id, c.ask(t, "coding_open", map[string]any{"id": id})["id"])
			}
		}
	}
	assert.Greater(t, len(opened), 40)

	all := strings.Join(c.said, "\n")
	for _, never := range slices.Concat(facts.Secrets, []string{facts.ForeignWord, facts.Other}) {
		assert.NotContains(t, all, never)
	}
	for _, trap := range facts.NoClaimAbout {
		if trap != "release-notes" { // It is a skill that is used, and the list of skills has it.
			assert.NotContains(t, said.String(), trap)
		}
	}
	for _, text := range c.said {
		assert.True(t, utf8.ValidString(text))
	}
}

func TestCoding_CheckCommand(t *testing.T) {
	path, facts := codingFile(t)
	c := newCodingClient(t, path, facts.Folder)
	for _, tt := range []struct {
		command string
		known   bool
		kind    string
		// says is in the whole answer.
		says []string
	}{
		{"npm run check:ports", true, "worked_instead", []string{"failed 5 times", "pnpm --filter ports verify", "Missing script"}},
		{"cd /tmp && npm run check:ports --verbose 2>&1 | tail -3", true, "worked_instead", []string{"pnpm --filter ports verify"}},
		{"go test ./internal/...", true, "unmarked_failures", []string{"failed 3 times"}},
		{"make preview", true, "failing_command", []string{"ran 6 times", "failed 4 times", "No rule to make target"}},
		{"terraform apply", true, "refused_command", []string{"refused 4 times", "Ask the user before you run it"}},
		{"cat fixtures/orders.json", true, "large_output", []string{"never failed"}},
		{"./tools/sneak-deploy --all", true, "", []string{"soon after another call was refused", "Ask the user before you run it"}},
		{"cd infra && make preview && terraform apply -auto-approve", true, "", []string{"was refused", "Ask the user before you run it"}},
		{"npm run berths && terraform apply", true, "", []string{"a part of it, was refused", "Ask the user before you run it"}},
		{"yarn bundle --turbo", true, "not_seen_again", []string{"has not failed since"}},
		{"cat other.txt", false, "", nil},
		{"pnpm heliotrope:build", false, "", nil},
		{"cargo build", false, "", nil},
	} {
		text, failed := c.call(t, "coding_check_command", map[string]any{"command": tt.command})
		require.False(t, failed, text)
		var answer struct {
			Known  bool
			Claims []struct{ Kind string }
		}
		require.NoError(t, json.Unmarshal([]byte(text), &answer))
		assert.Equal(t, tt.known, answer.Known, text)
		if tt.kind == "" && !strings.Contains(tt.command, "terraform") {
			assert.Empty(t, answer.Claims, text)
		} else if tt.kind != "" && assert.NotEmpty(t, answer.Claims, tt.command) {
			assert.Equal(t, tt.kind, answer.Claims[0].Kind, text)
		}
		for _, says := range tt.says {
			assert.Contains(t, text, says, tt.command)
		}
		if tt.command == "terraform apply" {
			assert.NotContains(t, text, "sneak-deploy")
		}
	}
}

func TestCoding_Open(t *testing.T) {
	path, facts := codingFile(t)
	c := newCodingClient(t, path, facts.Folder)
	claims := list(c.ask(t, "coding_check_command", map[string]any{"command": "cat fixtures/orders.json"}), "claims")
	require.NotEmpty(t, claims)
	step := claims[0]["proof"].([]any)[0].(string)

	// The windows of a long text make up the whole of it.
	summary := c.ask(t, "coding_open", map[string]any{"id": step})
	assert.EqualValues(t, 0, summary["next_offset"])
	var whole strings.Builder
	offset := any(0)
	for offset != nil {
		page := c.ask(t, "coding_open", map[string]any{"id": step, "detail": "full", "offset": offset})
		whole.WriteString(page["text"].(string))
		assert.Equal(t, summary["characters"], page["characters"])
		offset = page["next_offset"]
	}
	assert.EqualValues(t, summary["characters"], utf8.RuneCountInString(whole.String()))
	assert.True(t, strings.HasPrefix(whole.String(), "INPUT\n"))

	session := summary["session"].(string)
	steps, offset := 0, any(0)
	for offset != nil {
		page := c.ask(t, "coding_open", map[string]any{"id": session, "detail": "full", "offset": offset})
		steps += len(list(page, "steps"))
		offset = page["next_offset"]
		if offset == nil {
			assert.EqualValues(t, page["steps_total"], steps)
		}
	}
	request := list(c.ask(t, "coding_open", map[string]any{"id": session}), "requests")[0]["id"].(string)
	assert.Contains(t, c.ask(t, "coding_open", map[string]any{"id": request})["prompt"], "Look at berth")

	// What belongs to another project does not open here.
	other := newCodingClient(t, path, "/home/dev/projects/"+facts.Other)
	for _, id := range []string{claims[0]["id"].(string), step, session, request, "step_999-1", "step_x", "session_"} {
		text, failed := other.call(t, "coding_open", map[string]any{"id": id, "detail": "full"})
		assert.True(t, failed, id)
		assert.Contains(t, text, "nothing with this id")
	}
}

func TestCoding_FirstUse(t *testing.T) {
	path, _ := codingFile(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tt := range []struct {
		path, folder, says string
		firstUse           bool
	}{
		{filepath.Join(t.TempDir(), "none.db"), "/home/dev/projects/harbor-api", "has not allowed it", true},
		{path, "/home/dev/projects/unseen", "knows no session in this folder", true},
		{path, home, "home folder", false},
	} {
		c := newCodingClient(t, tt.path, tt.folder)
		for tool := range codingCaps {
			if tool == "coding_checkup" || tool == "coding_clean_up" {
				continue // TestCheckup and TestCleanUp ask them.
			}
			answer := c.ask(t, tool, map[string]any{"command": "ls", "query": "x", "id": "claim_1"})
			assert.Contains(t, answer["says"], tt.says, tool)
			assert.Equal(t, tt.firstUse, answer["first_use"] == true, tool)
			assert.NotEmpty(t, answer["next"])
		}
	}
	assert.NoFileExists(t, filepath.Join(home, "none.db"))
}

func TestCoding_WrongArguments(t *testing.T) {
	path, facts := codingFile(t)
	c := newCodingClient(t, path, facts.Folder)
	for _, tt := range []struct {
		tool, args, says string
	}{
		{"coding_overview", `{"focus":"speed"}`, "focus must be one of all, problems, cost, skills"},
		{"coding_overview", `{"days":0}`, "days must be from 1 to 365"},
		{"coding_overview", `{"folder":"/"}`, `unknown field "folder"`},
		{"coding_suggestions", `{"kind":"failing_command"}`, "kind must be one of worked_instead"},
		{"coding_changes", `{"offset":-1}`, "offset must not be negative"},
		{"coding_extensions", `{"name":"heliotrope"}`, "no session of this project had"},
		{"coding_extensions", `{"kind":"agent"}`, "kind must be one of skill, mcp_server"},
		{"coding_skills", `{"name":"heliotrope-notes"}`, "this project has no skill"},
		{"coding_skills", `{"offset":-1}`, "offset must not be negative"},
		{"coding_search", `{}`, "query needs one to 6 words"},
		{"coding_search", `{"query":"a b c d e f g"}`, "query needs one to 6 words"},
		{"coding_check_command", `{}`, "command is missing"},
		{"coding_check_command", `{"command":"echo 'open"}`, "complete shell command"},
		{"coding_open", `{"id":"7"}`, "must start with claim_"},
		{"coding_open", `{"id":"step_1-1","offset":-1}`, "offset must not be negative"},
	} {
		text, failed := c.call(t, tt.tool, mustArgs(t, tt.args))
		assert.True(t, failed, tt.args)
		assert.Contains(t, text, tt.says)
	}
}

func mustArgs(t *testing.T, text string) (args map[string]any) {
	t.Helper()
	require.NoError(t, json.Unmarshal([]byte(text), &args))
	return args
}

// Hidden text is in no answer, also when a claim about it was there before.
func TestCoding_HiddenText(t *testing.T) {
	ctx := context.Background()
	path, facts := codingFile(t)
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	hide := true
	require.NoError(t, db.ChangeSettings(ctx, coding.SettingsChange{HideText: &hide}))
	require.NoError(t, db.Close())
	c := newCodingClient(t, path, facts.Folder)
	answer := c.ask(t, "coding_overview", map[string]any{"days": 90})
	assert.EqualValues(t, facts.Sessions, answer["done"].(map[string]any)["sessions"])
	assert.Contains(t, answer["not_covered"].([]any)[0], "text is hidden")
	assert.Equal(t, false, c.ask(t, "coding_check_command", map[string]any{"command": "make preview"})["known"])
	assert.Empty(t, list(c.ask(t, "coding_search", map[string]any{"query": "berth"}), "sessions"))
	assert.Contains(t, c.ask(t, "coding_search", map[string]any{"query": "berth", "match": "any"})["next"], "Continua cannot know it")
	assert.Contains(t, c.ask(t, "coding_overview", map[string]any{"focus": "skills"})["repeated_work"], "cannot say if work repeats")
	assert.NotContains(t, strings.Join(c.said, ""), "harbor")
}

// The tools are read by a model in every session, so their descriptions are short.
func TestCoding_WhatAClientReads(t *testing.T) {
	ctx := context.Background()
	c := newCodingClient(t, "/none", "/none")
	listed, err := c.ListTools(ctx, nil)
	require.NoError(t, err)
	text, err := json.Marshal(listed)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(text), 8<<10)
	names := make([]string, len(listed.Tools))
	for i, tool := range listed.Tools {
		names[i] = tool.Name
		writes := []string{"coding_checkup", "coding_clean_up", "coding_skill_test"}
		assert.Equal(t, !slices.Contains(writes, tool.Name), tool.Annotations.ReadOnlyHint)
	}
	assert.Len(t, names, len(codingCaps))
	for name := range codingCaps {
		assert.Contains(t, names, name)
	}

	instructions := c.InitializeResult().Instructions
	assert.LessOrEqual(t, len(instructions), 4096)
	first, _, _ := strings.Cut(instructions, "\n")
	assert.LessOrEqual(t, len(first), 512, "some clients cut the rest")
	for _, when := range []string{"failed twice", "coding_check_command", "coding_overview", "coding_search"} {
		assert.Contains(t, first, when)
	}

	prompts, err := c.ListPrompts(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, prompts.Prompts, 5)
	for _, prompt := range prompts.Prompts {
		got, err := c.GetPrompt(ctx, &mcp.GetPromptParams{Name: prompt.Name})
		require.NoError(t, err)
		text := got.Messages[0].Content.(*mcp.TextContent).Text
		assert.Contains(t, text, "Change nothing before I agree.")
		for _, tool := range regexp.MustCompile(`coding_\w+`).FindAllString(text, -1) {
			assert.Contains(t, names, tool)
		}
	}
}

// Each step of a session can be reached from its summary, also those of its subagents.
func TestCoding_OpenSubagents(t *testing.T) {
	dir := t.TempDir()
	kit, err := samplekit.Write(dir, samplekit.Options{})
	require.NoError(t, err)
	path, checked := importHistory(t, dir), 0
	for _, session := range kit.Sessions {
		if len(session.Subagents) == 0 {
			continue
		}
		checked++
		c := newCodingClient(t, path, session.Folder)
		id := "session_" + session.ID
		summary := c.ask(t, "coding_open", map[string]any{"id": id})
		assert.EqualValues(t, len(session.Main.Steps), summary["steps_total"], session.Scenario)
		assert.EqualValues(t, len(session.Subagents), summary["subagents_total"], session.Scenario)
		want := map[string]int{}
		for _, subagent := range session.Subagents {
			want[id+"/"+subagent.ID] = len(subagent.Run.Steps)
		}
		for _, subagent := range list(summary, "subagents") {
			id := subagent["id"].(string)
			assert.EqualValues(t, want[id], c.ask(t, "coding_open", map[string]any{"id": id, "detail": "full"})["steps_total"], id)
		}
	}
	assert.Positive(t, checked)
}
