package mcpserver_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// A change of the whole setup has numbers of all projects, and names nothing that only another one had.
func TestCoding_Changes(t *testing.T) {
	sessions := make([]*past, 0, 80)
	for i := range 40 {
		here := pastSession(fmt.Sprint("here-", i), shop, 45-i, "Look")
		other := pastSession(fmt.Sprint("other-", i), "/home/dev/other", 45-i, "Look")
		skills := []string{"tides"}
		if i < 15 {
			for range 3 {
				here.run("make cart", "", agentlog.Denied)
			}
		} else {
			skills = append(skills, "boats")
		}
		for _, p := range []*past{here, other} {
			for _, skill := range skills {
				p.Listed = append(p.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: skill})
			}
		}
		if i >= 16 {
			other.Listed = append(other.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: "heliotrope"})
		}
		if i == 20 {
			other.add(&agentlog.Step{Kind: agentlog.Tool, Name: "Edit", Mark: agentlog.OK})
			other.Texts = append(other.Texts, agentlog.Text{Role: agentlog.StepTitle, N: int64(len(other.Steps)), At: other.at, Text: "/home/dev/other/.claude/skills/heliotrope/SKILL.md"})
		}
		sessions = append(sessions, here, other)
	}
	path := pastFile(t, sessions...)
	c := newCodingClient(t, path, shop)
	answer := c.ask(t, "coding_changes", nil)
	assert.EqualValues(t, 1, answer["changes_total"])
	changes := list(answer, "changes")
	require.Len(t, changes, 1)
	assert.Equal(t, "The skill `boats` is new", changes[0]["title"])
	assert.Equal(t, "setup", changes[0]["scope"])
	assert.Equal(t, "better", changes[0]["verdict"])
	assert.Equal(t, []any{"Before, something went wrong in 15 of 30 sessions (50%), and since then in 0 of 26 (0%)."}, changes[0]["numbers"])
	assert.Nil(t, changes[0]["beside"])
	assert.NotContains(t, strings.Join(c.said, "\n"), "heliotrope")

	other := newCodingClient(t, path, "/home/dev/other").ask(t, "coding_changes", nil)
	assert.EqualValues(t, 2, other["changes_total"])
	assert.Nil(t, other["advice"], "one of them has an answer")
	several := list(other, "changes")[0]
	assert.Equal(t, "`boats` and `heliotrope` changed within 5 days", several["title"])
	assert.Equal(t, []any{"The skill `boats` is new (also judged alone)", "The skill `heliotrope` is new in other", "An agent changed the skill `heliotrope` in other"}, several["parts"])
	assert.Equal(t, "The skill `boats` is new", list(other, "changes")[1]["title"], "it has more sessions in another project")
	assert.Empty(t, newCodingClient(t, path, "/home/dev/other").ask(t, "coding_changes", map[string]any{"offset": 3})["changes"])
}
