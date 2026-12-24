package coding

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// shows lists a skill for the session as the agent saw it.
func (h *history) shows(name string, description bool) *history {
	h.Listed = append(h.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: name})
	h.Shown = append(h.Shown, agentlog.Shown{Skill: name, Description: description})
	return h
}

// opens opens a skill as the agent does, or as the user does with its name.
func (h *history) opens(name string, byUser bool) *history {
	kind := agentlog.Tool
	if byUser {
		kind = agentlog.Answer
	}
	return h.step(kind, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = name })
}

func skillsSeen(t *testing.T, db *DB) map[string]*SkillSeen {
	t.Helper()
	skills, err := db.SkillsSeen(context.Background(), &Filter{})
	require.NoError(t, err)
	byName := map[string]*SkillSeen{}
	for i := range skills {
		byName[string(skills[i].Agent)+" "+skills[i].Name] = &skills[i]
	}
	return byName
}

func TestSkillsSeen_Counts(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db,
		day(9, "a").shows("notes", true).shows("quiet", true).opens("notes", false).opens("notes", false),
		day(8, "b").shows("notes", true).shows("quiet", true).opens("notes", true),
		day(7, "c").shows("notes", false).shows("quiet", true),
		day(6, "d").shows("shop:notes", true).opens("notes", false))
	store(t, db, codexFile("x"), &day(5, "e").shows("notes", false).Batch)
	skills := skillsSeen(t, db)
	require.Len(t, skills, 4)
	notes := skills["claude_code notes"]
	// The last one can be the skill of the plugin or the own one, so both count.
	assert.Equal(t, []int{4, 3, 1, 2, 2}, []int{notes.Listed, notes.Opened, notes.ByUser, notes.ByAgent, notes.Described})
	assert.Equal(t, 1, skills["claude_code shop:notes"].ByAgent)
	assert.Equal(t, day(6, "").at.Day(), notes.LastOpened.Day())
	assert.True(t, notes.Lately)
	assert.Zero(t, skills["claude_code quiet"].Opened)
	assert.True(t, skills["claude_code quiet"].LastOpened.IsZero())
	assert.Equal(t, 1, skills["codex notes"].Listed)
	assert.Equal(t, []SkillOnModel{{Model: "model", Sessions: 4, Opened: 3}}, notes.Models)
}

func TestSkillsSeen_Projects(t *testing.T) {
	db := openTestDB(t)
	elsewhere := newHistory("/home/dev/harbor", day(5, "").at).prompt("d").answer(1).shows("notes", true).opens("notes", false)
	storeAll(t, db,
		day(9, "a").shows("notes", true).opens("notes", false).opens("notes", false),
		day(8, "b").shows("notes", true).opens("notes", true),
		day(7, "c").shows("notes", true).shows("quiet", true),
		elsewhere)
	skills := skillsSeen(t, db)
	in := skills["claude_code notes"].Projects
	require.Len(t, in, 2)
	assert.Equal(t, []any{"shop", 2, "harbor", 1}, []any{in[0].Repository.Name, in[0].Opened, in[1].Repository.Name, in[1].Opened})
	assert.Empty(t, skills["claude_code quiet"].Projects)
}

// Of a session that is longer than the period, only the uses in it count. Without a period, the counts are
// those of SkillsSeen.
func TestSkillUses(t *testing.T) {
	db := openTestDB(t)
	long := day(9, "a").shows("notes", true).shows("quiet", true).opens("notes", false)
	long.at = day(2, "").at
	long.prompt("more").answer(1).opens("notes", true).opens("notes", true)
	storeAll(t, db, long, day(8, "b").shows("notes", true).opens("notes", false))

	all, sessions, err := db.SkillUses(context.Background(), &Filter{})
	require.NoError(t, err)
	assert.Equal(t, 2, sessions)
	seen := skillsSeen(t, db)
	require.Len(t, all, len(seen))
	for i := range all {
		use := &all[i]
		was := seen["claude_code "+use.Name]
		assert.Equal(t, []any{was.Listed, was.Opened, was.ByUser, was.ByAgent, was.Models, was.Projects, was.LastOpened},
			[]any{use.Listed, use.Opened, use.ByUser, use.ByAgent, use.Models, use.Projects, use.LastOpened}, use.Name)
	}

	lately, sessions, err := db.SkillUses(context.Background(), &Filter{From: day(3, "").at})
	require.NoError(t, err)
	assert.Equal(t, 1, sessions)
	require.Len(t, lately, 2)
	notes, quiet := lately[0], lately[1]
	assert.Equal(t, []any{"notes", 1, 1, 1, 0}, []any{notes.Name, notes.Listed, notes.Opened, notes.ByUser, notes.ByAgent})
	uses := int64(0)
	for _, at := range notes.OverTime {
		uses += at.Uses
	}
	assert.EqualValues(t, 2, uses)
	assert.Equal(t, []any{"quiet", 1, 0}, []any{quiet.Name, quiet.Listed, quiet.Opened})
	assert.Empty(t, quiet.OverTime)
}

// A session in which no model answered, only Claude Code itself, counts for the skill but for no model.
func TestSkillsSeen_NoModel(t *testing.T) {
	db := openTestDB(t)
	h := newHistory("/home/dev/shop", day(9, "").at).prompt("x").answerOf(noModel, agentlog.Tokens{}).shows("notes", true)
	store(t, db, mainFile("a"), &h.Batch)
	notes := skillsSeen(t, db)["claude_code notes"]
	assert.Equal(t, 1, notes.Listed)
	assert.Empty(t, notes.Models)
}

// An agent that shows only the name in each of its last sessions does so for all models, or for one.
func TestSkillsSeen_OnlyName(t *testing.T) {
	db := openTestDB(t)
	add := func(id string, daysAgo int, model string, change func(*history)) {
		h := newHistory("/home/dev/shop", day(daysAgo, "").at.Add(time.Duration(len(model))*time.Minute)).prompt("x").answerOf(model, agentlog.Tokens{Output: 10})
		change(h)
		store(t, db, mainFile(id), &h.Batch)
	}
	for i := range 6 {
		add(fmt.Sprintf("old-%d", i), 30-i, "large", func(h *history) {
			h.shows("lost", true).shows("small", true).shows("fine", true).shows("four", true).opens("lost", false)
		})
		add(fmt.Sprintf("new-%d", i), 10-i, "large", func(h *history) {
			h.shows("lost", false).shows("small", true).shows("fine", i > 4).shows("four", i < 2)
		})
		add(fmt.Sprintf("small-%d", i), 10-i, "little", func(h *history) { h.shows("small", false) })
	}
	skills := skillsSeen(t, db)
	require.Len(t, skills["claude_code lost"].OnlyName, 1)
	lost := skills["claude_code lost"].OnlyName[0]
	assert.Equal(t, []any{"", 6, 6, day(10, "").at.Day()}, []any{lost.Model, lost.Sessions, lost.OpenedBefore, lost.Since.Day()})
	assert.Empty(t, skills["claude_code fine"].OnlyName)
	assert.Empty(t, skills["claude_code four"].OnlyName, "four sessions are too few")
	require.Len(t, skills["claude_code small"].OnlyName, 1)
	assert.Equal(t, "little", skills["claude_code small"].OnlyName[0].Model)
}

func TestSkillSeen_Fails(t *testing.T) {
	db := openTestDB(t)
	run := func(h *history, command, class string, mark agentlog.Mark) {
		h.command(&agentlog.Command{Text: command, ErrorClass: class}, mark, time.Second)
	}
	const notFound, unknownFlag = "not_found", "unknown_flag"
	first := day(9, "a").shows("notes", true).opens("notes", false)
	run(first, "make notes", notFound, agentlog.Failed)
	run(first, "npm run a --all", unknownFlag, agentlog.Failed)
	run(first, "npm test", "", agentlog.Failed)
	run(first, "make once", notFound, agentlog.Failed)
	run(first, "make later", notFound, agentlog.Failed)
	second := day(8, "b").shows("notes", true).opens("notes", false)
	run(second, "cd web && make  notes 2>&1 | tail -3", notFound, agentlog.Failed)
	run(second, "npm run a --all --now", unknownFlag, agentlog.Failed)
	run(second, "npm test", "", agentlog.Failed)
	run(second, "make later", "", agentlog.OK)
	// Not after the skill, so nothing says that the skill is the reason.
	other := day(7, "c").shows("notes", true)
	run(other, "make once", notFound, agentlog.Failed)
	for _, h := range []*history{first, second} {
		run(h, "make data | jq .", notFound, agentlog.Failed)
		run(h, "cd /gone && make all", "no_such_file", agentlog.Failed)
		run(h, "make all > out/all.txt", "no_such_file", agentlog.Failed)
	}
	storeAll(t, db, first, second, other)

	notes := skillsSeen(t, db)["claude_code notes"]
	texts := []string{"make notes", "npm run a --all", "npm test", "make once", "make later", "make", "make data", "make all"}
	commands := make([]SkillCommand, 0, len(texts))
	for _, text := range texts {
		commands = append(commands, SkillCommand{Text: text})
	}
	failures := notes.Fails(commands, time.Now())
	require.Len(t, failures, 1)
	assert.Equal(t, "make notes", failures[0].Text)
	assert.Equal(t, 2, failures[0].Sessions)
	require.Len(t, failures[0].Proof, 2)
	assert.True(t, failures[0].Proof[0].At.After(failures[0].Proof[1].At))

	assert.Empty(t, notes.Fails(commands, time.Now().Add(skillFailedFor)), "it is long ago")
	assert.Empty(t, notes.Fails([]SkillCommand{{Text: "make notes", MayBeThere: true}}, time.Now()), "it was repaired")
	assert.Empty(t, notes.Fails([]SkillCommand{{Text: "make notes", Project: "another"}}, time.Now()))
}

func TestMissedOpenings(t *testing.T) {
	db := openTestDB(t)
	const about = "Writes release notes from the commits since the last version, grouped for customers"
	histories := make([]*history, 0, 18)
	histories = append(histories,
		day(5, "Please write the release notes for customers from the last commits").shows("release-notes", true),
		day(6, "Group the commits for the release").shows("release-notes", true).opens("release-notes", false),
		day(7, "Use release-notes here").shows("release-notes", true),
		day(8, "/other release notes for customers from commits").shows("release-notes", true),
		day(9, "Release notes for customers from the commits"), // It did not have the skill.
		day(90, "Release notes for customers from the commits").shows("release-notes", true),
	)
	for i := range 12 {
		histories = append(histories, day(10+i, fmt.Sprintf("Fix the button %d", i)).shows("release-notes", true))
	}
	storeAll(t, db, histories...)
	missed, looked, err := db.MissedOpenings(context.Background(), "release-notes", about, &Filter{}, 5, time.Now())
	require.NoError(t, err)
	assert.Equal(t, 15, looked)
	require.Len(t, missed, 2)
	assert.Contains(t, missed[0].Prompt, "for customers")
	assert.Subset(t, missed[0].Words, []string{"commits", "customers", "release"})
	assert.Equal(t, "Use release-notes here", missed[1].Prompt)

	missed, _, err = db.MissedOpenings(context.Background(), "release-notes", about, &Filter{}, 1, time.Now())
	require.NoError(t, err)
	assert.Len(t, missed, 1)
	missed, looked, err = db.MissedOpenings(context.Background(), "unknown", about, &Filter{}, 5, time.Now())
	require.NoError(t, err)
	assert.Zero(t, looked+len(missed))
}

// A session that goes on from another one has the text of its skills already.
func TestMissedOpenings_InheritedSkill(t *testing.T) {
	db := openTestDB(t)
	first := func() *history {
		return newHistory("/home/dev/shop", day(5, "").at).prompt("Start").shows("release-notes", true).opens("release-notes", false)
	}
	store(t, db, mainFile("a"), &first().Batch)
	store(t, db, mainFile("b"), &first().prompt("Group the release notes for customers by commits").Batch)
	missed, looked, err := db.MissedOpenings(context.Background(), "release-notes", "Groups commits for customers", &Filter{}, 5, time.Now())
	require.NoError(t, err)
	assert.Zero(t, looked+len(missed))
}
