package coding

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// hiding returns what a connection has to run so that it does not see two kinds of text, or nil
// when there is none of them. One is too old: the server deletes it once a day, and it may not run.
// The other is in the histories of two projects, because a session went on in another folder. The
// histories do not say for certain where it began, so it is hidden in both.
func (db *DB) hiding(ctx context.Context, now time.Time) ([]string, error) {
	settings, err := db.Settings(ctx)
	if err != nil {
		return nil, err
	}
	never := func(string) string { return "0" }
	isOld, isShared, inShared := never, never, "0" // Of a time, of a message, and of a source.
	if expired := expiry(int64(settings.KeepTextDays), now); !expired.IsZero() {
		has, err := db.q.HasTextBefore(ctx, expired.UnixMicro())
		if err != nil {
			return nil, fmt.Errorf("look for old text: %w", err)
		}
		if has != 0 {
			isOld = func(at string) string { return fmt.Sprintf("%s < %d", at, expired.UnixMicro()) }
		}
	}
	shared, err := db.q.HasSharedSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("look for sessions in two projects: %w", err)
	}
	if isOld("at") == "0" && shared == 0 {
		return nil, nil
	}
	var setup []string
	if shared != 0 {
		setup = append(setup, sharedMessages, sharedSources)
		isShared = func(message string) string { return message + " IN (SELECT id FROM temp.shared_messages)" }
		inShared = "source IN (SELECT id FROM temp.shared_sources)"
	}
	// A temporary view goes before a table or a view of the file with the same name.
	view := func(table, where string, columns map[string]string) {
		names, readErr := db.columns(ctx, table)
		for i, name := range names {
			names[i] = cmp.Or(columns[name], name) + " AS " + name
		}
		err = errors.Join(err, readErr)
		setup = append(setup, "CREATE TEMP VIEW "+table+" AS SELECT "+strings.Join(names, ", ")+" FROM "+where)
	}
	none := func(columns ...string) map[string]string {
		replaced := map[string]string{}
		for _, column := range columns {
			replaced[column] = "iif(old OR shared, NULL, " + column + ")"
		}
		return replaced
	}
	texts := none("text")
	texts["state"] = "CASE WHEN old THEN 'expired' WHEN shared THEN 'hidden' ELSE state END"
	texts["cut"], texts["masked"] = "iif(old OR shared, 0, cut)", "iif(old OR shared, 0, masked)"
	ofStep := "EXISTS (SELECT 1 FROM main.steps AS s WHERE s.source = t.source AND s.seq = t.n AND " + isShared("s.message") + ")"
	view("texts", `(SELECT *, state = 'stored' AND `+isOld("at")+` AS old, state = 'stored' AND `+inShared+` AND CASE role
			WHEN 'prompt' THEN EXISTS (SELECT 1 FROM main.requests AS r WHERE r.source = t.source AND r.number = t.n AND `+isShared("r.message")+`)
			WHEN 'step_title' THEN `+ofStep+` WHEN 'input' THEN `+ofStep+` WHEN 'output' THEN `+ofStep+`
			ELSE 1 END AS shared FROM main.texts AS t)`, texts)
	view("commands", `(SELECT c.*, `+isOld("s.started_at")+` AS old, `+isShared("s.message")+` AS shared
			FROM main.commands AS c JOIN main.steps AS s ON s.source = c.source AND s.seq = c.seq)`,
		none("command", "program", "subcommand", "normalized", "evidence"))
	if shared != 0 {
		// These names can come from the setup of the other project.
		view("steps", "main.steps", map[string]string{
			"name":  "iif(substr(name, 1, 5) = 'mcp__' AND " + isShared("message") + ", 'a tool of another project', name)",
			"skill": "iif(skill IS NOT NULL AND " + isShared("message") + ", NULL, skill)",
		})
		view("sources", "main.sources", map[string]string{"subagent_name": "iif(id IN (SELECT id FROM temp.shared_sources), NULL, subagent_name)"})
		view("listed_extensions", "main.listed_extensions WHERE NOT "+inShared, nil)
	}
	if err != nil {
		return nil, err
	}
	var details string
	if err := db.file.ReadDB().QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type = 'view' AND name = 'step_details'").Scan(&details); err != nil {
		return nil, fmt.Errorf("read the view of the steps: %w", err)
	}
	return append(setup, strings.Replace(details, "CREATE VIEW", "CREATE TEMP VIEW", 1)), nil
}

const (
	sharedMessages = `CREATE TEMP TABLE shared_messages (id INTEGER NOT NULL PRIMARY KEY);
		INSERT INTO temp.shared_messages
		SELECT DISTINCT mine.id
		FROM main.sessions AS s
		LEFT JOIN main.repositories AS r ON r.id = s.repository
		JOIN main.messages AS mine ON mine.session = s.id
		JOIN main.messages AS other ON other.key = mine.key AND other.session <> mine.session
		JOIN main.sessions AS o ON o.id = other.session
		LEFT JOIN main.repositories AS q ON q.id = o.repository
		WHERE s.shares_messages = 1 AND coalesce(r.project, r.id) IS NOT coalesce(q.project, q.id)`
	sharedSources = `CREATE TEMP TABLE shared_sources (id INTEGER NOT NULL PRIMARY KEY);
		INSERT INTO temp.shared_sources
		SELECT id FROM main.sources
		WHERE session IN (SELECT m.session FROM temp.shared_messages AS f JOIN main.messages AS m ON m.id = f.id)`
)

func (db *DB) columns(ctx context.Context, table string) (names []string, err error) {
	rows, err := db.file.ReadDB().QueryContext(ctx, "SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
	if err != nil {
		return nil, fmt.Errorf("read the columns of %s: %w", table, err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
