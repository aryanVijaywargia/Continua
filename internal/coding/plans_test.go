package coding

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each answer to an agent looks for text that is too old and for large results. In a history of a
// year the texts are gigabytes, so neither may read them. The steps are fewer, but the pages about
// skills and tools need only some of them.
func TestSlowQueriesUseAnIndex(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, t.TempDir()+"/coding.db")
	require.NoError(t, err)
	defer db.Close()
	var source []byte
	for _, name := range []string{"answers", "read"} {
		queries, err := os.ReadFile("../../db/platform/queries/coding/" + name + ".sql")
		require.NoError(t, err)
		source = append(source, queries...)
	}
	for name, wants := range map[string][]string{
		"HasTextBefore :one":     {"SEARCH texts USING COVERING INDEX idx_texts_stored_at"},
		"ListLargeOutputs :many": {"SEARCH texts USING COVERING INDEX idx_texts_output_bytes"},
		"ListArguments :many":    {"SCAN steps USING INDEX idx_steps_extensions", "SEARCH texts USING INDEX sqlite_autoindex_texts_1"},
		// Not every step of the session for each call.
		"ListExtensionUses :many": {
			"SEARCH steps USING INDEX idx_steps_extensions", "SEARCH answer USING PRIMARY KEY (source=? AND seq<?)",
		},
		"ListFailedExtensionCalls :many": {"SCAN steps USING INDEX idx_steps_extensions"},
		"ListSkillOpenings :many":        {"SCAN steps USING INDEX idx_steps_extensions"},
		"ListCommandsAfterSkills :many": {
			"SCAN opened USING INDEX idx_steps_extensions", "SEARCH commands USING INDEX sqlite_autoindex_commands_1 (source=? AND seq>? AND seq<?)",
		},
		// Once, and not again for each skill.
		"ListInvokedSkills :many": {"LIST SUBQUERY 1\nSCAN steps USING INDEX idx_steps_extensions"},
	} {
		_, query, found := strings.Cut(string(source), "-- name: "+name+"\n")
		require.True(t, found, name)
		query, _, _ = strings.Cut(query, ";\n")
		argument := regexp.MustCompile(`sqlc\.\w+\(\w+\)`)
		values := make([]any, len(argument.FindAllString(query, -1)))
		rows, err := db.file.ReadDB().QueryContext(ctx, "EXPLAIN QUERY PLAN "+argument.ReplaceAllString(query, "?"), values...)
		require.NoError(t, err)
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			plan = append(plan, detail)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		for _, want := range wants {
			assert.Contains(t, strings.Join(plan, "\n"), want, name)
		}
	}
}
