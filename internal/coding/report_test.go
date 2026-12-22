package coding

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Nothing that a history says is in the report, wherever it says it.
func TestWriteReport(t *testing.T) {
	db := openTestDB(t)
	batch := privateBatch()
	batch.Version, batch.Versions = "canary", []string{"canary", "2.1.0"}
	batch.Unknowns = []agentlog.Unknown{{Level: "record_type", Name: "canary-record", Count: 3, Version: "canary"}}
	batch.Listed = []agentlog.Extension{{Kind: agentlog.Skill, Name: "canary-skill"}}
	batch.Steps[0].Name, batch.Steps[1].Skill = "canary-model", "canary-skill"
	store(t, db, mainFile("canary-session"), batch)
	storeAll(t, db,
		day(9, "canary").sh("go test ./canary | tail", failOutput+" canary", agentlog.OK),
		day(8, "canary").sh("go test ./canary | tail", failOutput, agentlog.OK),
		day(7, "canary").sh("go test ./canary | tail", failOutput, agentlog.OK))

	var out strings.Builder
	require.NoError(t, db.WriteReport(context.Background(), &out))
	report := out.String()
	assert.NotContains(t, report, "canary")
	assert.NotContains(t, report, "/home")
	assert.Contains(t, report, "Sessions: 4,")
	assert.Contains(t, report, "  version 2.1.0: 1 sessions\n")
	assert.Contains(t, report, "  unknown key (record_type): 3 times, first in another version\n")
	assert.Contains(t, report, "check go test: 3 understood, 0 unknown, 3 failed, 3 of them without a mark\n")
	assert.Contains(t, report, "finding unmarked_failures (not reviewed): 1\n")
}
