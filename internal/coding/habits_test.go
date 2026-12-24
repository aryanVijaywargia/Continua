package coding

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func TestTruth(t *testing.T) {
	// Twelve sessions, one each day. A letter is one of them: x had the failure, o used the
	// command without it, and . did neither.
	for days, want := range map[string]Truth{
		"xxx.........": NotKnown,
		"........xxx.": StillTrue,
		".......xxxo.": NotKnown,
		"xxx......ooo": NoLonger,
		"xxx.......oo": NotKnown,
		"xx.oo.o.x...": StillTrue,
		"xx.oo.x.....": NotKnown,
	} {
		var sessions []*Session
		var cases, uses []*run
		for i, day := range days {
			s := &Session{ID: fmt.Sprint(i), StartedAt: time.Unix(int64(i)*86400, 0)}
			sessions = append(sessions, s)
			r := &run{session: s, at: s.StartedAt.Add(time.Hour)}
			if day == 'x' {
				cases = append(cases, r)
			}
			if day != '.' {
				uses = append(uses, r)
			}
		}
		assert.Equal(t, want, truth(sessions, cases, uses), days)
	}
}

func habitsOf(t *testing.T, db *DB, kind HabitKind) (found []Habit) {
	t.Helper()
	habits, err := db.Habits(context.Background(), &Filter{})
	require.NoError(t, err)
	for i := range habits {
		if habits[i].Kind == kind {
			found = append(found, habits[i])
		}
	}
	return found
}

func TestHabits_NoFailingCommand(t *testing.T) {
	rare := make([]*history, 0, 15)
	for i := range 3 {
		rare = append(rare, day(9-i, "x").sh("make preview", "make: *** No rule to make target 'preview'.  Stop.", agentlog.Failed))
	}
	for i := range 12 {
		rare = append(rare, day(20+i, "x").sh("make preview", "", agentlog.OK))
	}
	each := func(command, output string, mark agentlog.Mark) (histories []*history) {
		for i := range 4 {
			histories = append(histories, day(9-i, "x").sh(command, output, mark))
		}
		return histories
	}
	for name, histories := range map[string][]*history{
		"one that nearly always works": rare,
		"a look at a missing file":     each("cat a.txt", "cat: a.txt: No such file or directory", agentlog.Failed),
		"a search without a match":     each("rg pattern", "", agentlog.Failed),
		"no permission":                each("make deploy", "make: Permission denied", agentlog.Failed),
		"a failed check":               each("go test ./...", failOutput, agentlog.Failed),
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, histories...)
			assert.Empty(t, habitsOf(t, db, HabitFailing))
		})
	}
}

// What another command solved is a finding, and not a habit too.
func TestHabits_AFindingSaysMore(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, append(quietDays(),
		failThen(9, missingScript, agentlog.Failed, "pnpm --filter web check"),
		failThen(8, missingScript, agentlog.Failed, "pnpm --filter web check"),
		failThen(7, missingScript, agentlog.Failed, "pnpm --filter web check"))...)
	theFinding(t, db, FindingWorkedInstead)
	assert.Empty(t, habitsOf(t, db, HabitFailing))
}

func theHabit(t *testing.T, db *DB, kind HabitKind) *Habit {
	t.Helper()
	found := habitsOf(t, db, kind)
	require.Len(t, found, 1)
	return &found[0]
}

func rejected(t *testing.T, db *DB, id string) {
	t.Helper()
	require.NoError(t, db.Decide(context.Background(), []string{id}, &Decision{State: DecisionRejected, Reason: "I need it"}))
}

// What the user said about a skill that nobody uses stays when another project has it too.
func TestHabits_AnUnusedSkillOfASecondProject(t *testing.T) {
	db := openTestDB(t)
	with := func(folder string, daysAgo int) *history {
		h := newHistory(folder, time.Now().AddDate(0, 0, -daysAgo)).prompt("x").answer(1)
		h.Listed = []agentlog.Extension{{Kind: agentlog.Skill, Name: "deploy"}}
		return h
	}
	histories := make([]*history, 0, unusedSessions+1)
	for i := range unusedSessions + 1 {
		histories = append(histories, with("/home/dev/shop", 2*i+1))
	}
	storeAll(t, db, histories...)
	before := theHabit(t, db, HabitUnused)
	assert.NotEmpty(t, before.Repository.ID)
	rejected(t, db, before.ID)
	store(t, db, mainFile("other"), &with("/home/dev/blog", 0).Batch)
	after := theHabit(t, db, HabitUnused)
	assert.Empty(t, after.Repository.ID)
	assert.True(t, after.Decided())
}

// What the last sessions do not list any more is gone already. Those of another project say nothing.
func TestHabits_GoneIsNotUnused(t *testing.T) {
	for name, tt := range map[string]struct {
		folder string
		newer  int
		want   int
	}{
		"two sessions without it":            {"/home/dev/shop", 2, 1},
		"three sessions without it":          {"/home/dev/shop", 3, 0},
		"three sessions of another project":  {"/home/dev/blog", 3, 1},
		"a session that lists no skill also": {"", 5, 1},
	} {
		db := openTestDB(t)
		storeAll(t, db, daily(60, 40, func(_ int, h *history) { h.lists(agentlog.Skill, "forms") })...)
		for i := range tt.newer {
			h := day(5-i, "x").answer(1)
			if tt.folder != "" {
				h.Folder = tt.folder
				h.lists(agentlog.Skill, "tides")
			}
			store(t, db, mainFile(fmt.Sprint("newer", i)), &h.Batch)
		}
		assert.Len(t, habitsOf(t, db, HabitUnused), tt.want, name)
	}
}

// When the last server is gone, no session lists one, but the skills are still there.
func TestHabits_TheLastServerIsGone(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(60, 40, func(i int, h *history) {
		if h.lists(agentlog.Skill, "forms"); i < 37 {
			h.lists(agentlog.MCPServer, "claude_ai_Calendar")
		}
	})...)
	habits := habitsOf(t, db, HabitUnused)
	require.Len(t, habits, 1)
	assert.Equal(t, "forms", habits[0].Name)
}

// The sessions of a third project say nothing about what two others have.
func TestHabits_UnusedInTwoProjects(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(60, 45, func(i int, h *history) {
		if i >= 40 {
			h.Folder = "/home/dev/third"
			h.lists(agentlog.MCPServer, "other")
			return
		}
		if i%2 == 0 {
			h.Folder = "/home/dev/blog"
		}
		h.lists(agentlog.MCPServer, "postgres")
	})...)
	habits := habitsOf(t, db, HabitUnused)
	require.Len(t, habits, 1)
	assert.Equal(t, "postgres", habits[0].Name)
}

// Of a plugin also the commands and the subagents count, which are no skills.
func TestClaudeUses(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	h := day(1, "/kit:draw a poster").answer(1).call("mcp__plugin_kit_board__list", agentlog.OK)
	h.Invoked = []agentlog.Invoked{{Skill: "kit:icons", At: h.at}}
	store(t, db, mainFile("a"), &h.Batch)
	store(t, db, mainFile("b"), &day(1, "x").answer(1).tool("ReadMcpResourceTool", `{"server":"plugin:kit:files","uri":"x://a"}`, "x").Batch)
	used, isKnown, err := db.ClaudeUses(ctx, time.Time{})
	require.NoError(t, err)
	assert.True(t, isKnown)
	assert.ElementsMatch(t, []string{"kit:draw", "kit:icons"}, used[agentlog.Skill])
	assert.ElementsMatch(t, []string{"plugin_kit_board", "plugin_kit_files"}, used[agentlog.MCPServer])
}

// An agent can also only read what a server has. When the history does not say which server, it can be any.
func TestHabits_ReadServerIsUsed(t *testing.T) {
	for input, want := range map[string]int{`{"server":"claude.ai Calendar"}`: 1, `{"server":"other"}`: 2, `{"server":"cut`: 0} {
		db := openTestDB(t)
		storeAll(t, db, daily(60, 40, func(i int, h *history) {
			if h.lists(agentlog.MCPServer, "claude_ai_Calendar", "postgres"); i == 3 {
				h.tool("ReadMcpResourceTool", input, "x")
			}
		})...)
		assert.Len(t, habitsOf(t, db, HabitUnused), want, input)
	}
}

// An MCP server that a call can be from is no server to switch off.
func TestHabits_NoUsedServerIsUnused(t *testing.T) {
	const boards, mail = "codex_apps__boards", "codex_apps__mail"
	for call, want := range map[string][]string{
		"mcp__codex_apps__boards__list_cards":         {mail, "music_studio"},
		"mcp__codex_apps__boards_list_cards":          {mail, "music_studio"},
		"mcp__codex_apps__boards.list_cards":          {mail, "music_studio"},
		"mcp__codex_apps__other.look":                 {"music_studio"},
		"mcp__codex_apps__search":                     {"music_studio"}, // Of one of the apps.
		"mcp__music-studio__play":                     {"codex_apps", boards, mail},
		"mcp__codex_apps__boards_enterprise__look_up": {mail, "music_studio"},
	} {
		db := openTestDB(t)
		histories := make([]*history, 0, unusedSessions+1)
		for i := range unusedSessions + 1 {
			h := day(2*i+1, "x")
			for _, name := range []string{"codex_apps", boards, mail, "music_studio"} {
				h.Listed = append(h.Listed, agentlog.Extension{Kind: agentlog.MCPServer, Name: name})
			}
			histories = append(histories, h)
		}
		// A session of an older version, with one name for all apps.
		histories[0].Listed = histories[0].Listed[:1]
		histories[0].call(call, agentlog.OK)
		for i, h := range histories {
			store(t, db, codexFile(fmt.Sprint(i)), &h.Batch)
		}
		habits := habitsOf(t, db, HabitUnused)
		unused := make([]string, 0, len(habits))
		for i := range habits {
			unused = append(unused, habits[i].Name)
		}
		assert.ElementsMatch(t, want, unused, call)
	}
}

// A history can have only a part of the name of a skill that a plugin has.
func TestHabits_NoUsedSkillOfAPluginIsUnused(t *testing.T) {
	for used, want := range map[string]struct{ unused, counted []string }{
		"tidy":       {[]string{"mine:notes", "shop:notes"}, []string{"tidy"}},
		"shop:tidy":  {[]string{"mine:notes", "shop:notes"}, []string{"shop:tidy"}},
		"notes":      {[]string{"shop:tidy"}, []string{"notes"}}, // Of one of the plugins.
		"mine:notes": {[]string{"shop:notes", "shop:tidy"}, []string{"mine:notes"}},
		"y":          {[]string{"mine:notes", "shop:notes", "shop:tidy"}, []string{"y"}},
	} {
		for _, invoked := range []bool{false, true} {
			db := openTestDB(t)
			histories := make([]*history, 0, unusedSessions+1)
			for i := range unusedSessions + 1 {
				h := day(2*i+1, "x").answer(1)
				for _, name := range []string{"shop:tidy", "shop:notes", "mine:notes"} {
					h.Listed = append(h.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: name})
				}
				histories = append(histories, h)
			}
			if last := histories[0]; invoked {
				last.Invoked = []agentlog.Invoked{{Skill: used, At: last.at}}
			} else {
				last.Steps[len(last.Steps)-1].Skill = used
			}
			storeAll(t, db, histories...)
			habits := habitsOf(t, db, HabitUnused)
			unused := make([]string, 0, len(habits))
			for i := range habits {
				unused = append(unused, habits[i].Name)
			}
			assert.ElementsMatch(t, want.unused, unused, used)
			extensions, _, err := db.Extensions(context.Background(), &Filter{})
			require.NoError(t, err)
			var counted []string
			for i := range extensions {
				if extensions[i].Uses > 0 {
					counted = append(counted, extensions[i].Name)
				}
			}
			assert.Equal(t, want.counted, counted, used)
		}
	}
}

// What the user said about a habit stays when its folder becomes a part of a project.
func TestHabits_OfAFolderThatGetsAProject(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	writeTree(t, root, map[string]string{"shop/web/": ""})
	for i := range 3 {
		h := day(9-i, "x").sh("make preview", "make: *** No rule to make target 'preview'.  Stop.", agentlog.Failed)
		h.Folder = filepath.Join(root, "shop/web")
		store(t, db, mainFile(fmt.Sprintf("s%d", i)), &h.Batch)
	}
	before := theHabit(t, db, HabitFailing)
	rejected(t, db, before.ID)
	writeTree(t, root, map[string]string{"shop/.git/": ""})
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	after := theHabit(t, db, HabitFailing)
	assert.NotEqual(t, before.ID, after.ID)
	assert.True(t, after.Decided())

	require.NoError(t, db.Decide(ctx, []string{after.ID}, &Decision{State: DecisionOpen}))
	answers, err := db.q.ListAnswers(ctx)
	require.NoError(t, err)
	require.Len(t, answers, 1, "it moved to the new id")
	assert.Equal(t, after.ID, answers[0].Finding)
}

// A session that goes on after the change has not filled its context again.
func TestHabits_CompactionsAfterAChange(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	full := func(daysAgo int) *history {
		return day(daysAgo, "x").step(agentlog.Compaction, "auto", time.Second, nil).step(agentlog.Compaction, "auto", time.Second, nil)
	}
	last := full(1)
	storeAll(t, db, full(3), full(2), last)
	h := theHabit(t, db, HabitCompactions)
	assert.Equal(t, last.at.Add(-time.Second), h.LastSeen)
	require.NoError(t, db.Decide(ctx, []string{h.ID}, &Decision{State: DecisionApplied}))

	last.at = time.Now().Add(time.Minute)
	last.prompt("Go on").answer(1)
	store(t, db, mainFile("s2"), &last.Batch)
	assert.True(t, theHabit(t, db, HabitCompactions).Decided())
	last.step(agentlog.Compaction, "auto", time.Second, nil)
	store(t, db, mainFile("s2"), &last.Batch)
	assert.False(t, theHabit(t, db, HabitCompactions).Decided())
}

// What is left out of the answer about one project is not what is left out of another one.
func TestLimits_OfAProject(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mine, other := day(3, "x").sh("make a", "", agentlog.OK), newHistory("/home/dev/blog", time.Now().AddDate(0, 0, -200)).prompt("y").answer(1)
	mine.SkippedLines, other.SkippedLines = 2, 5
	storeAll(t, db, mine, other, day(1, "z"))
	copied := *mine
	store(t, db, mainFile("s9"), &copied.Batch)

	all, err := db.allSessions(ctx)
	require.NoError(t, err)
	var shop string
	for i := range all {
		if s := &all[i]; s.ID == "s0" {
			shop = s.Repository.ID
		}
		assert.Equal(t, all[i].ID == "s9", all[i].OnlyInherited(), all[i].ID)
	}
	limits, err := db.Limits(ctx, &Filter{Projects: []string{shop}, From: time.Now().AddDate(0, 0, -2)})
	require.NoError(t, err)
	assert.Equal(t, int64(4), limits.SkippedLines)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -3), limits.Oldest, 25*time.Hour)
	limits, err = db.Limits(ctx, &Filter{})
	require.NoError(t, err)
	assert.Equal(t, int64(9), limits.SkippedLines)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -200), limits.Oldest, time.Hour)
}

// The user cannot take away what came with the agent.
func TestHabits_BuiltInSkillsAreNotUnused(t *testing.T) {
	db := openTestDB(t)
	histories := make([]*history, 0, unusedSessions+1)
	for i := range unusedSessions + 1 {
		h := newHistory("/home/dev/shop", time.Now().AddDate(0, 0, -2*i-1)).prompt("x").answer(1)
		for _, name := range []string{"init", "simplify", "security-review", "deploy"} {
			h.Listed = append(h.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: name})
		}
		h.Listed = append(h.Listed, agentlog.Extension{Kind: agentlog.MCPServer, Name: "init"})
		histories = append(histories, h)
	}
	storeAll(t, db, histories...)
	habits, err := db.Habits(context.Background(), &Filter{})
	require.NoError(t, err)
	names := make([]string, 0, len(habits))
	for i := range habits {
		names = append(names, string(habits[i].Extension)+" "+habits[i].Name)
	}
	assert.ElementsMatch(t, []string{"skill deploy", "mcp_server init"}, names)
}

func TestHabits_RefusedNamesWhatItDoes(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "x").sh("fly deploy --app shop-old", "", agentlog.Denied), day(8, "x").sh("fly deploy --app shop-prod", "", agentlog.Denied),
		day(7, "x").sh("fly deploy --app shop-prod --now", "", agentlog.Denied))
	h := theHabit(t, db, HabitRefused)
	assert.Equal(t, []string{"fly deploy", "fly deploy --app shop-prod --now"}, []string{h.Name, h.Last})
	store(t, db, mainFile("more"), &day(6, "x").sh("fly secrets set A=1", "", agentlog.Denied).Batch)
	assert.Equal(t, "fly", theHabit(t, db, HabitRefused).Name)
}

// A hook that says the same again and again has a rule that agents can know before.
func TestHabits_WhatTheHookSays(t *testing.T) {
	const guard = "PreToolUse:Bash hook error: [./hooks/guard.sh]: "
	push := func(daysAgo int, output string, mark agentlog.Mark) *history {
		return day(daysAgo, "x").sh("git push --force", output, mark)
	}
	for name, test := range map[string]struct {
		cases  []*history
		says   string
		byHook bool
	}{
		"a rule": {
			[]*history{push(9, guard+"force push is off", agentlog.HookBlocked), push(8, guard+"force push is off", agentlog.HookBlocked), push(7, guard+"force push is off", agentlog.HookBlocked)},
			"force push is off", true,
		},
		"a new rule, not yet often": {
			[]*history{push(9, guard+"ask first", agentlog.HookBlocked), push(8, guard+"ask first", agentlog.HookBlocked), push(6, guard+"force push is off", agentlog.HookBlocked), push(5, guard+"force push is off", agentlog.HookBlocked)},
			"force push is off", true,
		},
		"another sentence each time": {
			[]*history{push(9, guard+"no curl", agentlog.HookBlocked), push(8, guard+"no wget", agentlog.HookBlocked), push(7, guard+"no ssh", agentlog.HookBlocked)}, "", true,
		},
		"the user too": {
			[]*history{push(9, guard+"force push is off", agentlog.HookBlocked), push(8, "The user doesn't want to proceed", agentlog.Denied), push(7, guard+"force push is off", agentlog.HookBlocked)},
			"force push is off", false,
		},
		"only the user": {
			[]*history{push(9, "no", agentlog.Denied), push(8, "no", agentlog.Denied), push(7, "no", agentlog.Denied)}, "", false,
		},
	} {
		db := openTestDB(t)
		storeAll(t, db, test.cases...)
		h := theHabit(t, db, HabitRefused)
		assert.Equal(t, test.says, h.HookSays, name)
		assert.Equal(t, test.byHook, h.ByHook, name)
		if h.ByHook {
			assert.Equal(t, "./hooks/guard.sh", h.HookCommand, name)
		}
	}
}

func TestBlockOf(t *testing.T) {
	for output, want := range map[string]string{
		"PreToolUse:Bash hook error: [guard.sh]: use rg, not grep":                   "use rg, not grep",
		"PreToolUse:Bash hook error: use rg, not grep":                               "use rg, not grep",
		"Command blocked by PreToolUse hook: use rg, not grep. Command: grep -r x .": "use rg, not grep",
		"BLOCKED\n\nReason: use rg, not grep":                                        "BLOCKED Reason: use rg, not grep",
		"PreToolUse:Bash hook error: [guard.sh]: No stderr output":                   "",
		"": "",
	} {
		assert.Equal(t, want, blockOf(output).says, output)
		if want != "" && strings.Contains(output, "]: ") {
			assert.Equal(t, "guard.sh", blockOf(output).command, output)
		}
	}
	newer := blockOf("PreToolUse:Bash hook error: [command hook]: use rg, not grep") // Claude Code 2.1.358 names no hook.
	assert.Equal(t, blockOf("PreToolUse:Bash hook error: use rg, not grep"), newer)
	const guard, other = "PreToolUse:Bash hook error: [guard.sh]: ", "PreToolUse:Bash hook error: [other.sh]: "
	long := strings.Repeat("this command writes to a device ", 4)
	const end = " is off in this repository, use the edit tool so that the change is formatted, and ask the user first"
	for name, test := range map[string]struct {
		one, other string
		want       bool
	}{
		"another file":             {guard + "no write to /dev/disk1 is allowed", guard + "no write to '/dev/disk2' is allowed", false},
		"the same quotes":          {guard + "no write to '/dev/disk1' is allowed", guard + "no write to '/dev/disk2' is allowed", true},
		"a longer path":            {guard + "to write to /home/dev/a.go" + end, guard + "to write to /home/dev/shop/internal/coding/answers/b.go" + end, true},
		"another time":             {guard + "blocked at 9:01 by the guard", guard + "blocked at 11:30 by the guard", true},
		"another day":              {guard + "blocked at 2026-12-01T10:00:00Z by the guard", guard + "blocked at 2026-12-02T11:30:10Z by the guard", true},
		"another end":              {guard + long + "one", guard + long + "two", true},
		"another path of the hook": {guard + "never push to main", other + "never push to main", true},
		"two programs":             {guard + "do not use cat here", guard + "do not use find here", false},
		"two scripts":              {guard + "do not run bin/deploy here", guard + "do not run bin/seed here", false},
		"two numbers of a rule":    {guard + "rule 7, see docs/rules.md", guard + "rule 12, see docs/rules.md", false},
		"another second line":      {guard + "BLOCKED\nno reset", guard + "BLOCKED\nno delete", false},
	} {
		assert.Equal(t, test.want, blockOf(test.one).rule == blockOf(test.other).rule, name)
	}
}

func TestLineOf(t *testing.T) {
	for line, want := range map[string]string{
		"cd /home/dev/a-long-folder && mkdir -p out": "mkdir -p out",
		`cd "/home/dev/my shop"; git push`:           "git push",
		`cd /home/dev/my\ shop && git push`:          "git push",
		"cd web && export A=1 && cat .env && npm t":  "export A=1 && cat .env && npm t",
		"cd web":                   "cd web",
		"cd web || exit 1":         "cd web || exit 1",
		"cat .env && npm t":        "cat .env && npm t",
		"cd web && \\\n  cat .env": "cat .env",
		"# read it\ncd web && # now\ncat .env # all": "cat .env # all",
	} {
		assert.Equal(t, want, lineOf(line), line)
	}
}

// A rule of a hook is over when the same commands run again, or the hook says something else.
func TestHabits_ARuleOfAHookEnds(t *testing.T) {
	const yarn, pnpm = "PreToolUse:Bash hook error: [guard.sh]: use yarn", "PreToolUse:Bash hook error: [guard.sh]: use pnpm"
	for name, test := range map[string]struct {
		output string
		mark   agentlog.Mark
		want   map[string]Truth
	}{
		"it runs":     {"added 3 packages", agentlog.OK, map[string]Truth{"use yarn": NoLonger}},
		"another one": {pnpm, agentlog.HookBlocked, map[string]Truth{"use yarn": NoLonger, "use pnpm": StillTrue}},
	} {
		db := openTestDB(t)
		for daysAgo := 20; daysAgo > 8; daysAgo-- {
			output, mark := yarn, agentlog.HookBlocked
			if daysAgo <= 16 {
				output, mark = test.output, test.mark
			}
			store(t, db, mainFile(fmt.Sprint(daysAgo)), &day(daysAgo, "x").sh("npm install", output, mark).Batch)
		}
		habits, err := db.Habits(context.Background(), &Filter{})
		require.NoError(t, err)
		got := map[string]Truth{}
		for i := range habits {
			if habits[i].Kind == HabitRefused {
				got[habits[i].HookSays] = habits[i].StillTrue
			}
		}
		assert.Equal(t, test.want, got, name)
	}
}

// A program that ran between its refusals was not the reason for them. One that the user began to
// refuse can be, however often it ran before.
func TestMostlyAllowed(t *testing.T) {
	runs := func(marks string) (tried, refused []*run) {
		for i, mark := range marks {
			r := &run{session: &Session{}, at: time.Unix(int64(i)*86400, 0), mark: map[rune]agentlog.Mark{'o': agentlog.OK, 'f': agentlog.Failed, 'x': agentlog.Denied, 'i': agentlog.Interrupted}[mark]}
			if tried = append(tried, r); mark == 'x' {
				refused = append(refused, r)
			}
		}
		return tried, refused
	}
	for marks, want := range map[string]bool{
		"xxx":             false,
		"oooooooxxx":      false,
		"xoooooooxxx":     false,
		"xoxox":           false,
		"xoofxoox":        true,
		"xooooxoooox":     true,
		"xiiiixiiiix":     false,
		"xxxoooo":         true,
		"oxoooxoooxxoxoo": false,
	} {
		assert.Equal(t, want, mostlyAllowed(runs(marks)), marks)
	}
}

// Of a program that mostly runs, only a line that was refused again and again is a habit.
func TestHabits_ALineOfAnAllowedProgram(t *testing.T) {
	refused := func(line func(daysAgo int) string) []Habit {
		db := openTestDB(t)
		for _, daysAgo := range []int{9, 7, 5} {
			h := day(daysAgo, "x").sh(line(daysAgo), "", agentlog.Denied)
			for i := range 3 {
				h = h.sh(fmt.Sprintf("cat %d-%d.go", daysAgo, i), "", agentlog.OK)
			}
			store(t, db, mainFile(fmt.Sprint(daysAgo)), &h.Batch)
		}
		habits, err := db.Habits(context.Background(), &Filter{})
		require.NoError(t, err)
		return slices.DeleteFunc(habits, func(h Habit) bool { return h.Kind != HabitRefused })
	}
	assert.Empty(t, refused(func(daysAgo int) string { return fmt.Sprintf("cat notes-%d.txt", daysAgo) }))
	assert.Empty(t, refused(func(int) string { return "cat <<E\nnotes\nE" }), "it has no name to show")
	assert.Equal(t, "cat notes.txt", refused(func(int) string { return "cd /home/dev/shop && \\\n  cat notes.txt" })[0].Name)
	same := refused(func(daysAgo int) string { return fmt.Sprintf("cd /home/dev/%d && cat notes.txt", daysAgo) })
	require.Len(t, same, 1)
	assert.Equal(t, []any{"cat notes.txt", "cat notes.txt", 3, 3}, []any{same[0].Name, same[0].Last, same[0].Times, same[0].OfTimes})
}

// What the user said about a program is about its lines too, and each line has an answer of its own.
func TestHabits_AnswersAboutRefusedLines(t *testing.T) {
	refused := func(db *DB) map[string]Habit {
		habits, err := db.Habits(context.Background(), &Filter{})
		require.NoError(t, err)
		found := map[string]Habit{}
		for i := range habits {
			if habits[i].Kind == HabitRefused {
				found[habits[i].Name] = habits[i]
			}
		}
		return found
	}
	push := func(t *testing.T, db *DB, line string, mark agentlog.Mark, days ...int) {
		for _, daysAgo := range days {
			store(t, db, mainFile(fmt.Sprint(line, daysAgo)), &day(daysAgo, "x").sh(line, "", mark).Batch)
		}
	}
	for _, state := range []DecisionState{DecisionRejected, DecisionApplied} {
		db := openTestDB(t)
		push(t, db, "git push origin main", agentlog.Denied, 20, 19, 18)
		require.NoError(t, db.Decide(context.Background(), []string{refused(db)["git push"].ID}, &Decision{State: state}))
		push(t, db, "git push origin feature", agentlog.OK, 9, 8, 7, 6)
		assert.Empty(t, refused(db), "it is answered and mostly runs now")
	}

	db := openTestDB(t)
	push(t, db, "cat a.go", agentlog.OK, 12, 11, 10, 9, 8, 7)
	push(t, db, "cat .env", agentlog.Denied, 19, 17, 15, 13)
	push(t, db, "cat secrets.txt", agentlog.Denied, 18, 16, 14)
	both := refused(db)
	require.Len(t, both, 2)
	require.NoError(t, db.Decide(context.Background(), []string{both["cat .env"].ID}, &Decision{State: DecisionRejected}))
	after := refused(db)
	assert.Equal(t, []DecisionState{DecisionRejected, ""}, []DecisionState{after["cat .env"].Decision.State, after["cat secrets.txt"].Decision.State})
	assert.Equal(t, []int{4, 4, 4}, []int{after["cat .env"].Times, after["cat .env"].OfTimes, after["cat .env"].OfSessions})
}

// A hook has one rule for many programs, so it is one habit, and what a person refused is another one.
func TestHabits_OneForEachRuleOfAHook(t *testing.T) {
	const devices, secrets = "PreToolUse:Bash hook error: [guard.sh]: no device files", "PreToolUse:Bash hook error: [guard.sh]: no secrets"
	db := openTestDB(t)
	storeAll(t, db,
		day(9, "x").sh("cat /dev/disk1", devices, agentlog.HookBlocked).sh("cat .env", secrets, agentlog.HookBlocked).sh("cat a.go", "", agentlog.OK).sh("cat b.go", "", agentlog.OK),
		day(8, "x").sh("cd /home/dev/shop && mkdir /dev/x", devices, agentlog.HookBlocked).sh("cat .env", secrets, agentlog.HookBlocked).sh("cat c.go", "", agentlog.OK),
		day(7, "x").sh("cat /dev/disk2", devices, agentlog.HookBlocked).sh("cp .env x", secrets, agentlog.HookBlocked).sh("cat d.go", "", agentlog.OK),
		day(6, "x").sh("cat notes.txt", "no", agentlog.Denied).sh("cat e.go", "", agentlog.OK).sh("cat f.go", "", agentlog.OK).sh("cat g.go", "", agentlog.OK),
		day(5, "x").sh("cat notes.txt", "no", agentlog.Denied).sh("cat h.go", "", agentlog.OK).sh("cat i.go", "", agentlog.OK).sh("cat j.go", "", agentlog.OK),
		day(4, "x").sh("cat notes.txt", "no", agentlog.Denied).sh("cp .env x", "no", agentlog.Denied).sh("cat k.go", "", agentlog.OK).sh("cat l.go", "", agentlog.OK).sh("cat m.go", "", agentlog.OK).sh("cat n.go", "", agentlog.OK),
	)
	habits, err := db.Habits(context.Background(), &Filter{})
	require.NoError(t, err)
	found := map[string]Habit{}
	for i := range habits {
		if habits[i].Kind == HabitRefused {
			found[habits[i].HookSays] = habits[i]
		}
	}
	require.Len(t, found, 3)
	assert.Equal(t, []string{"cat", "mkdir"}, found["no device files"].Programs)
	assert.Equal(t, 3, found["no device files"].Times)
	assert.Equal(t, []string{"cat", "cp"}, found["no secrets"].Programs)
	assert.Equal(t, "cp .env x", found["no secrets"].Last)
	assert.Equal(t, []bool{false, true}, []bool{found["no device files"].AlsoDenied, found["no secrets"].AlsoDenied})
	user := found[""]
	assert.Equal(t, []any{"cat notes.txt", 3, false}, []any{user.Name, user.Times, user.ByHook})
}

// A server that failed and is not there any more is nothing to repair.
func TestHabits_AFailingServerThatIsGone(t *testing.T) {
	for name, tt := range map[string]struct {
		folder  string
		lists   agentlog.ExtensionKind
		without int
		isThere bool
		want    Truth
	}{
		"two sessions without it":             {"/home/dev/shop", agentlog.MCPServer, 2, true, StillTrue},
		"three sessions without it":           {"/home/dev/shop", agentlog.MCPServer, 3, true, NoLonger},
		"three sessions of another project":   {"/home/dev/blog", agentlog.MCPServer, 3, true, StillTrue},
		"three sessions that list no server":  {"/home/dev/shop", agentlog.Skill, 3, true, StillTrue},
		"a server that no session ever lists": {"/home/dev/shop", agentlog.MCPServer, 3, false, StillTrue},
	} {
		db := openTestDB(t)
		storeAll(t, db, daily(10, 5, func(_ int, h *history) {
			if tt.isThere {
				h.lists(agentlog.MCPServer, "tracker")
			}
			h.answer(1).call("mcp__tracker__get_issue", agentlog.Failed)
		})...)
		for i := range tt.without {
			h := day(3-i, "x").answer(1)
			h.Folder = tt.folder
			h.lists(tt.lists, "tides")
			store(t, db, mainFile(fmt.Sprint("newer", i)), &h.Batch)
		}
		assert.Equal(t, tt.want, theHabit(t, db, HabitFailingExtension).StillTrue, name)
	}
}

// What fails only in a temporary folder is nothing to repair in the project that it is joined with.
func TestHabits_AFailingServerOfAJoinedTemporaryFolder(t *testing.T) {
	for _, isAlsoInShop := range []bool{false, true} {
		db := openTestDB(t)
		storeAll(t, db, daily(10, 5, func(i int, h *history) {
			if i > 0 || !isAlsoInShop {
				h.Folder = "/tmp/try"
			}
			h.lists(agentlog.MCPServer, "tracker").answer(1).call("mcp__tracker__get_issue", agentlog.Failed)
		})...)
		store(t, db, mainFile("shop"), &day(1, "x").Batch)
		require.NoError(t, db.AnswerSame(context.Background(), repositoryID("/tmp/try"), repositoryID("/home/dev/shop"), true))
		h := theHabit(t, db, HabitFailingExtension)
		assert.Equal(t, []any{"shop", !isAlsoInShop}, []any{h.Repository.Name, h.Repository.Temporary})
	}
}

// An agent can ask a tool for less only with an argument, and the histories show which ones it has. That is also in
// the calls with a small result.
func TestHabits_ArgumentsOfAToolWithALargeResult(t *testing.T) {
	db := openTestDB(t)
	keepText(t, db)
	large := strings.Repeat("x", largeOutput+1)
	histories := make([]*history, 0, 3)
	for i := range 3 {
		histories = append(histories, day(9-i, "x").
			tool("mcp__wiki__get_page", `{"title":"Home"}`, large).
			tool("mcp__wiki__get_page", `{"title":"Home","limit":20}`, "short").
			tool("mcp__wiki__other", `{"offset":1}`, "short").
			tool("mcp__screen__click", `not an object`, large).
			tool("mcp__wiki__get_page", `{"max_tokens":20}`, "I don't know max_tokens."))
		histories[i].Steps[len(histories[i].Steps)-1].Mark = agentlog.Failed
	}
	storeAll(t, db, histories...)
	habits, err := db.Habits(context.Background(), &Filter{})
	require.NoError(t, err)
	got := map[string][]string{}
	for i := range habits {
		if habits[i].Kind == HabitLargeOutput {
			got[habits[i].Name] = habits[i].Arguments
		}
	}
	assert.Equal(t, map[string][]string{"mcp__wiki__get_page": {"title", "limit"}, "mcp__screen__click": nil}, got)
}
