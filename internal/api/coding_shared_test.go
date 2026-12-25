package api

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/madeup"
)

// storeWork stores a session of an agent in a folder.
func storeWork(t *testing.T, section *coding.Service, agent agentlog.Agent, folder, id string, at time.Time) {
	t.Helper()
	source := &agentlog.Source{Agent: agent, Key: "key-" + id, SessionID: id, MainKey: "key-" + id}
	batch := &agentlog.Batch{
		Folder: folder, Version: "2.0.0", Versions: []string{"2.0.0"}, Records: 2, KnownRecords: 2,
		Requests: []agentlog.Request{{Number: 1, RecordID: "p" + id, CopyKey: "p" + id, Typed: true, Start: at, End: at.Add(time.Second), FirstSeq: 1}},
		Steps:    []agentlog.Step{{Seq: 1, Request: 1, SourceID: "a" + id, Kind: agentlog.Answer, Name: "a-model", Message: "a" + id, Start: at, End: at.Add(time.Second)}},
		Texts:    []agentlog.Text{{Role: agentlog.Prompt, N: 1, At: at, Text: "Work"}},
	}
	require.NoError(t, section.View(func(db *coding.DB) error {
		return db.Import(t.Context(), source, func(update *coding.Update) error {
			return update.Apply(batch, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
		})
	}))
}

func TestCodingSharedSetup(t *testing.T) {
	const target = "/api/coding/shared-setup"
	router, section := newCodingRouter(t)
	home := madeup.Home(t, ".") // A project in the folder for temporary files is none.
	t.Setenv("HOME", home)
	section.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude"), CodexFolder: filepath.Join(home, ".codex")})
	assert.Equal(t, http.StatusConflict, codingRequestTo(router, http.MethodGet, target, "").Code)
	require.NoError(t, section.Consent(t.Context(), []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex}, coding.SettingsChange{}))

	project := filepath.Join(home, "shop")
	file := func(name string) string { return filepath.Join(project, name) }
	read := func(name string) string {
		data, err := os.ReadFile(file(name))
		require.NoError(t, err)
		return string(data)
	}
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	const before = "# Shop\n\n- Run the tests before each commit.\n- Ask a subagent to look at it.\n- The key is ghp_abcdefghijklmnopqrstuvwxyz0123456789.\n"
	require.NoError(t, os.WriteFile(file("CLAUDE.md"), []byte(before), 0o600))
	now := time.Now().UTC()
	storeWork(t, section, agentlog.ClaudeCode, project, "c1", now.Add(-3*time.Hour))
	storeWork(t, section, agentlog.ClaudeCode, project, "c2", now.Add(-2*time.Hour))
	storeWork(t, section, agentlog.Codex, project, "x1", now.Add(-time.Hour))
	assert.Empty(t, getCoding[CodingSharedSetupList](t, router, target).Projects, "one session is no use of an agent")
	storeWork(t, section, agentlog.Codex, project, "x2", now.Add(-time.Hour))

	list := getCoding[CodingSharedSetupList](t, router, target).Projects
	require.Len(t, list, 1)
	one := list[0]
	assert.Equal(t, []any{CodingSharedSetupStateOnlyClaude, true, "CLAUDE.md", 0, 3, 0}, []any{one.State, one.IsOpen, one.ClaudeFile, one.All, one.OnlyClaude, one.OnlyOthers})
	assert.Len(t, one.Agents, 2)
	assert.Nil(t, one.Rules)

	target1 := target + "/" + one.Repository.Id
	setup := getCoding[CodingSharedSetup](t, router, target1)
	require.Len(t, *setup.Rules, 3)
	rules := *setup.Rules
	assert.Equal(t, []CodingRulePlace{CodingRulePlaceAll, CodingRulePlaceClaude, CodingRulePlaceClaude}, []CodingRulePlace{rules[0].Place, rules[1].Place, rules[2].Place})
	assert.NotContains(t, rules[2].Text, "ghp_")
	assert.True(t, rules[2].IsFixed)
	assert.Equal(t, []bool{false, true, false}, []bool{rules[0].InDoubt, rules[1].InDoubt, rules[2].InDoubt}, "Codex has subagents too")
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodGet, target+"/none", "").Code)

	plan := func(choices string) CodingSharedPlan {
		rec := codingRequestTo(router, http.MethodPost, target1+"/plan", choices)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "ghp_")
		return decodeJSONBody[CodingSharedPlan](t, rec)
	}
	change := func(body string) CodingSetupResult {
		rec := codingRequestTo(router, http.MethodPut, target1, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[CodingSetupResult](t, rec)
	}
	bringBack := func(id string) {
		rec := codingRequestTo(router, http.MethodPut, "/api/coding/clean-up", `{"action":"bring_back","ids":["`+id+`"]}`)
		require.Equal(t, http.StatusOK, rec.Code)
		require.True(t, decodeJSONBody[CodingSetupResults](t, rec).Results[0].Done, rec.Body.String())
	}

	kept := change(`{"action":"keep"}`)
	require.True(t, kept.Done)
	one = getCoding[CodingSharedSetupList](t, router, target).Projects[0]
	assert.False(t, one.IsOpen)
	assert.Equal(t, kept.Change, one.Kept)

	planned := plan(`{}`)
	require.Len(t, planned.Files, 2)
	assert.Equal(t, []any{1, 2, 1, false, 0}, []any{planned.All, planned.OnlyClaude, planned.Moved, planned.TooLong, planned.Twice})
	assert.Equal(t, []string{rules[1].Id}, planned.Open)
	assert.Contains(t, *change(`{"action":"save","token":"` + planned.Token + `"}`).Problem, "First choose")
	assert.Equal(t, "AGENTS.md", planned.Files[0].Path)
	assert.Nil(t, planned.Files[0].Before)
	assert.False(t, *planned.Files[1].InGit)
	choices, err := json.Marshal(map[string]any{"places": map[string]string{rules[1].Id: "all"}})
	require.NoError(t, err)
	assert.NotEqual(t, planned.Token, plan(string(choices)).Token)

	// Another choice, or another file, is not what the user saw.
	assert.False(t, change(`{"action":"save","token":"`+planned.Token+`","choices":`+string(choices)+`}`).Done)
	assert.Equal(t, before, read("CLAUDE.md"))
	saved := change(`{"action":"save","token":"` + planned.Token + `","choices":{"places":{"` + rules[1].Id + `":"claude"}}}`)
	require.True(t, saved.Done, saved.Problem)
	assert.Equal(t, "# Shop\n\n- Run the tests before each commit.\n", read("AGENTS.md"))
	assert.Equal(t, "## Only for Claude Code\n\n- Ask a subagent to look at it.\n- The key is ghp_abcdefghijklmnopqrstuvwxyz0123456789.\n\n## For all agents\n\n@AGENTS.md\n", read("CLAUDE.md"))
	setup = getCoding[CodingSharedSetup](t, router, target1)
	assert.Equal(t, []any{CodingSharedSetupStateShared, false, 1, 2}, []any{setup.State, setup.IsOpen, setup.All, setup.OnlyClaude})
	assert.Nil(t, setup.Kept)
	require.NotNil(t, setup.Saved)
	assert.Equal(t, *saved.Change, setup.Saved.Change)
	assert.Empty(t, plan(`{}`).Files)
	assert.False(t, change(`{"action":"save","token":"`+plan(`{}`).Token+`"}`).Done, "there is nothing to change")

	// An agent writes a rule into the wrong file, and the page says so.
	now2 := "- Never push to main.\n\n"
	require.NoError(t, os.WriteFile(file("CLAUDE.md"), []byte(now2+read("CLAUDE.md")), 0o600))
	setup = getCoding[CodingSharedSetup](t, router, target1)
	assert.Equal(t, []any{CodingSharedSetupStateDrifted, true}, []any{setup.State, setup.IsOpen})
	again := change(`{"action":"save","token":"` + plan(`{}`).Token + `"}`)
	require.True(t, again.Done, again.Problem)
	assert.Contains(t, read("AGENTS.md"), "- Never push to main.\n")
	assert.NotContains(t, read("CLAUDE.md"), "Never push")

	done := getCoding[CodingCleanUp](t, router, "/api/coding/clean-up").Done
	require.Len(t, done, 2)
	assert.Equal(t, CodingSetupItemKindSharedRules, done[0].Kind)
	assert.Contains(t, done[0].Says, "into `~/shop/AGENTS.md` on ")
	assert.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodGet, "/api/coding/changes", "").Code)

	// The first one has the same files, so it has to wait. Without AGENTS.md, both can still be undone.
	rec := codingRequestTo(router, http.MethodPut, "/api/coding/clean-up", `{"action":"bring_back","ids":["`+*saved.Change+`"]}`)
	assert.Contains(t, rec.Body.String(), "Undo that one first.")
	shared := read("AGENTS.md")
	require.NoError(t, os.Remove(file("AGENTS.md")))
	setup = getCoding[CodingSharedSetup](t, router, target1)
	assert.Equal(t, []any{CodingSharedSetupStateGone, true, *again.Change}, []any{setup.State, setup.IsOpen, setup.Saved.Change})
	require.NoError(t, os.WriteFile(file("AGENTS.md"), []byte(shared), 0o600))

	bringBack(*again.Change)
	require.NoError(t, os.WriteFile(file("CLAUDE.md"), []byte(read("CLAUDE.md")[len(now2):]), 0o600))
	bringBack(*saved.Change)
	assert.Equal(t, before, read("CLAUDE.md"))
	assert.NoFileExists(t, file("AGENTS.md"))

	// The value stands below its name, and neither is shown nor moved.
	require.NoError(t, os.WriteFile(file("CLAUDE.md"), []byte("- a rule\n\nPassword:\n\n    hunter2hunter2\n"), 0o600))
	assert.NotContains(t, codingRequestTo(router, http.MethodGet, target1, "").Body.String(), "hunter2")
	assert.NotContains(t, codingRequestTo(router, http.MethodPost, target1+"/plan", "{}").Body.String(), "hunter2")
	require.NoError(t, os.WriteFile(file("CLAUDE.md"), []byte(before), 0o600))

	// Another tool has these files.
	require.NoError(t, os.MkdirAll(file(".agents"), 0o700))
	require.NoError(t, os.WriteFile(file(".agents/agentsync.toml"), nil, 0o600))
	setup = getCoding[CodingSharedSetup](t, router, target1)
	assert.Equal(t, []any{CodingSharedSetupStateTool, false}, []any{setup.State, setup.IsOpen})
	assert.Equal(t, http.StatusConflict, codingRequestTo(router, http.MethodPost, target1+"/plan", `{}`).Code)
	assert.False(t, change(`{"action":"save","token":"x"}`).Done)
	for _, body := range []string{`{"action":"delete"}`, `{"action":"save"}`, `{"action":"keep","choices":{"places":{"a":"b"}}}`, `{"action":"keep","choices":{"picks":{"a":"b"}}}`} {
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPut, target1, body).Code, body)
	}
}

func TestCodingSharedSkills(t *testing.T) {
	const target = "/api/coding/shared-setup"
	router, section := newCodingRouter(t)
	home := madeup.Home(t, ".")
	t.Setenv("HOME", home)
	section.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude"), CodexFolder: filepath.Join(home, ".codex")})
	require.NoError(t, section.Consent(t.Context(), []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex}, coding.SettingsChange{}))
	project := filepath.Join(home, "shop")
	file := func(name string) string { return filepath.Join(project, name) }
	write := func(name, text string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(file(name)), 0o700))
		require.NoError(t, os.WriteFile(file(name), []byte(text), 0o600))
	}
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	now := time.Now().UTC()
	for _, id := range []string{"1", "2"} {
		storeWork(t, section, agentlog.ClaudeCode, project, "c"+id, now.Add(-2*time.Hour))
		storeWork(t, section, agentlog.Codex, project, "x"+id, now.Add(-time.Hour))
	}
	assert.Empty(t, getCoding[CodingSharedSetupList](t, router, target).Projects, "it has no rules and no skills")

	text := func(name, more string) string {
		return "---\nname: " + name + "\ndescription: Does it.\n---\n\nDo it. " + more + "\n"
	}
	write(".claude/skills/check/SKILL.md", text("check", ""))
	write(".claude/skills/notes/SKILL.md", text("notes", ""))
	write(".claude/skills/other/SKILL.md", text("other", "One."))
	write(".agents/skills/other/SKILL.md", text("other", "The key is ghp_abcdefghijklmnopqrstuvwxyz0123456789."))
	write(".claude/skills/now/SKILL.md", text("now", "Today: !`date`"))
	write(".claude/skills/own/SKILL.md", text("own", "Do it.")) // Codex has one with this name.
	write(".codex/skills/own/SKILL.md", text("own", "Do it in Codex."))
	write(".gitignore", ".claude/skills\n")
	write(".claude/settings.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a"}]}]}}`)
	write(".mcp.json", `{"mcpServers":{"docs":{"command":"docs"}}}`)

	one := getCoding[CodingSharedSetupList](t, router, target).Projects[0]
	assert.Equal(t, []any{CodingSharedSetupStateNoRules, true, false, 3}, []any{one.State, one.IsOpen, one.HasOpenRules, one.OpenSkills})
	target1 := target + "/" + one.Repository.Id
	read := func() CodingSharedSetup {
		setup := getCoding[CodingSharedSetup](t, router, target1)
		require.NotNil(t, setup.Skills)
		return setup
	}
	change := func(body map[string]any) CodingSetupResult {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		rec := codingRequestTo(router, http.MethodPut, target1, string(data))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[CodingSetupResult](t, rec)
	}
	bringBack := func(id string) {
		rec := codingRequestTo(router, http.MethodPut, "/api/coding/clean-up", `{"action":"bring_back","ids":["`+id+`"]}`)
		require.True(t, decodeJSONBody[CodingSetupResults](t, rec).Results[0].Done, rec.Body.String())
	}
	states := func(setup *CodingSharedSetup) map[string]CodingSharedSkillState {
		all := map[string]CodingSharedSkillState{}
		for i := range setup.Skills.Items {
			all[setup.Skills.Items[i].Name] = setup.Skills.Items[i].State
		}
		return all
	}

	setup := read()
	assert.Equal(t, []any{1, []string{".claude/settings.json"}, []string{"docs"}, []string{}},
		[]any{setup.Nearby.Hooks, setup.Nearby.HookFiles, setup.Nearby.ClaudeServers, setup.Nearby.CodexServers})
	assert.Equal(t, map[string]CodingSharedSkillState{
		"check": CodingSharedSkillStateAlone, "notes": CodingSharedSkillStateAlone, "now": CodingSharedSkillStateStays, "other": CodingSharedSkillStateDiffers, "own": CodingSharedSkillStateStays,
	}, states(&setup))
	own := setup.Skills.Items[4]
	assert.Equal(t, []any{CodingSharedSkillBecauseInCodex, true, true, false}, []any{*own.Because, own.InCodex, own.InClaude, own.InShared})
	assert.Equal(t, []string{".claude/skills"}, *setup.Skills.IgnoredByGit)
	other := setup.Skills.Items[3]
	assert.NotContains(t, other.Texts.Shared, "ghp_")
	assert.Equal(t, []bool{false, true}, []bool{other.Texts.CanTakeClaude, other.Texts.CanTakeShared}, "a text with a key does not go into the store")

	left := change(map[string]any{"action": "keep_skills", "skills": []string{"notes", "check"}})
	require.True(t, left.Done, left.Problem)
	setup = read()
	assert.Equal(t, 1, setup.OpenSkills)
	assert.Equal(t, left.Change, setup.Skills.Kept)

	share := map[string]any{"action": "share_skills", "skills": []string{"check", "other"}, "skill_picks": map[string]string{"other": "claude"}, "token": setup.Skills.Token}
	assert.False(t, change(share).Done, "that one can't go")
	share["skill_picks"] = map[string]string{"other": "shared"}
	share["token"] = "old"
	assert.False(t, change(share).Done)
	assert.NoDirExists(t, file(".agents/skills/check"))
	share["token"] = setup.Skills.Token
	saved := change(share)
	require.True(t, saved.Done, saved.Problem)
	setup = read()
	assert.Equal(t, []any{false, 0, *saved.Change}, []any{setup.IsOpen, setup.OpenSkills, setup.Skills.Saved.Change})
	assert.Equal(t, CodingSharedSkillStateShared, states(&setup)["check"])
	assert.Equal(t, CodingSharedSkillStateShared, states(&setup)["other"])
	assert.FileExists(t, file(".agents/skills/check/SKILL.md"))
	assert.Equal(t, []bool{false, true}, []bool{setup.Skills.Items[0].IsLeft, setup.Skills.Items[1].IsLeft}, "the user shared it after all")

	done := getCoding[CodingCleanUp](t, router, "/api/coding/clean-up").Done
	require.Len(t, done, 2)
	assert.Equal(t, []string{"notes", "check, other"}, []string{done[0].Name, done[1].Name})
	assert.Equal(t, CodingSetupItemKindSharedSkills, done[1].Kind)
	assert.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodGet, "/api/coding/changes", "").Code)

	bringBack(*saved.Change)
	bringBack(*setup.Skills.Kept)
	setup = read()
	assert.Equal(t, 3, setup.OpenSkills)
	assert.Nil(t, setup.Skills.Saved)
	assert.NoDirExists(t, file(".agents/skills/check"))
	for _, body := range []string{`{"action":"share_skills","token":"x"}`, `{"action":"share_skills","skills":["check"]}`, `{"action":"keep_skills"}`} {
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPut, target1, body).Code, body)
	}
}
