package coding

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Somebody can write a skill from the commands, so what the user refused in another session is not in them.
func TestRepetitions(t *testing.T) {
	db := openTestDB(t)
	const request = "Bring the shop to the test server"
	twice := doing(7, request, "make build", "make upload").prompt(request).sh("make build", "", agentlog.OK)
	storeAll(t, db,
		day(10, "x").sh("terraform apply -auto-approve", "", agentlog.Denied),
		doing(9, request, "make build", "terraform apply -auto-approve", "make smoke"),
		doing(8, request, "make build", "make upload").sh("make smoke", "", agentlog.Failed),
		twice,
	)
	times, err := db.Repetitions(t.Context(), theFinding(t, db, FindingRepeated))
	require.NoError(t, err)
	assert.Equal(t, []Repetition{
		{Request: request, Commands: []string{"make build"}},
		{Request: request, Commands: []string{"make build", "make upload", "make smoke  (this one failed)"}},
		{Request: request, Commands: []string{"make build"}},
	}, times, "one time for each session")
}

// Another session can make another part of a row the most frequent one. What an agent wrote stays with its finding.
func TestStartRepair_KeepsTheNameOfARow(t *testing.T) {
	for _, isWorkedOn := range []bool{false, true} {
		db := openTestDB(t)
		row := []string{"docker compose up -d", "make migrate", "make seed", "make serve"}
		storeAll(t, db, doing(9, "a", row...), doing(8, "b", row...), doing(7, "c", row...))
		before := theFinding(t, db, FindingRepeated).ID
		if isWorkedOn {
			_, err := db.StartRepair(t.Context(), &Repair{Kind: KindNewSkill, Subject: before, Agent: agentlog.ClaudeCode})
			require.NoError(t, err)
		}
		more := doing(6, "d", row[1:]...)
		store(t, db, mainFile("more"), &more.Batch)
		assert.Equal(t, isWorkedOn, theFinding(t, db, FindingRepeated).ID == before)
	}
}
