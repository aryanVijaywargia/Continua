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
// histories do not say for certain where it began, so it is hidden in both. When only one of the
// two sessions is stored, such as when the user lets Continua read only one of the projects, the text
// shows: it is in the history of this project too, which the agent can read itself.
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
		setup = append(setup, projectOfEach, sharedMessages, sharedSources, sharedPrompts, ownExtensions)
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
			WHEN 'prompt' THEN (t.source, t.n) IN (SELECT source, number FROM temp.shared_prompts)
			WHEN 'step_title' THEN `+ofStep+` WHEN 'input' THEN `+ofStep+` WHEN 'output' THEN `+ofStep+`
			ELSE 1 END AS shared FROM main.texts AS t)`, texts)
	// With a join here SQLite would read all commands for each page of steps.
	view("commands", `(SELECT *, EXISTS (SELECT 1 FROM main.steps AS s WHERE s.source = c.source AND s.seq = c.seq
				AND `+isOld("s.started_at")+`) AS old, EXISTS (SELECT 1 FROM main.steps AS s WHERE s.source = c.source AND s.seq = c.seq
				AND `+isShared("s.message")+`) AS shared FROM main.commands AS c)`,
		none("command", "program", "subcommand", "normalized", "evidence"))
	view("command_uses", "main.command_uses WHERE (is_check = 1 OR NOT "+isOld("quarter * 900000000")+")"+
		" AND session NOT IN (SELECT session FROM main.sources WHERE "+strings.Replace(inShared, "source IN", "id IN", 1)+")", nil)
	if isOld("at") != "0" {
		view("checkups", "main.checkups", map[string]string{"summary": "iif(" + isOld("at") + ", NULL, summary)"})
	}
	if shared != 0 {
		// These names can come from the setup of the other project, when this one does not have them.
		foreign := func(kind, isIt string) string {
			return isShared("message") + ` AND NOT EXISTS (SELECT 1 FROM temp.shared_sources AS f
				JOIN temp.own_extensions AS o ON o.project IS f.project AND o.kind = '` + kind + `' AND ` + isIt + ` WHERE f.id = steps.source)`
		}
		view("steps", "main.steps", map[string]string{
			"name": "iif(substr(name, 1, 5) = 'mcp__' AND " + foreign("mcp_server", "substr(steps.name, 6, length(o.name) + 2) = o.name || '__'") +
				", 'a tool of another project', name)",
			"skill": "iif(skill IS NOT NULL AND " + foreign("skill", "o.name = steps.skill") + ", NULL, skill)",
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
	projectOfEach = `CREATE TEMP TABLE project_of_each (id TEXT NOT NULL PRIMARY KEY, project TEXT NOT NULL) WITHOUT ROWID;
		INSERT INTO temp.project_of_each
		SELECT r.id, coalesce(j.other, r.project, r.id)
		FROM main.repositories AS r
		LEFT JOIN main.joined_projects AS j ON j.project = coalesce(r.project, r.id)`
	sharedMessages = `CREATE TEMP TABLE shared_messages (id INTEGER NOT NULL PRIMARY KEY);
		INSERT INTO temp.shared_messages
		SELECT DISTINCT mine.id
		FROM main.sessions AS s
		LEFT JOIN temp.project_of_each AS r ON r.id = s.repository
		JOIN main.messages AS mine ON mine.session = s.id
		JOIN main.messages AS other ON other.key = mine.key AND other.session <> mine.session
		JOIN main.sessions AS o ON o.id = other.session
		LEFT JOIN temp.project_of_each AS q ON q.id = o.repository
		WHERE s.shares_messages = 1 AND r.project IS NOT q.project`
	sharedSources = `CREATE TEMP TABLE shared_sources (id INTEGER NOT NULL PRIMARY KEY, project TEXT);
		INSERT INTO temp.shared_sources
		SELECT sources.id, r.project
		FROM main.sources
		JOIN main.sessions AS s ON s.id = sources.session
		LEFT JOIN temp.project_of_each AS r ON r.id = s.repository
		WHERE s.id IN (SELECT m.session FROM temp.shared_messages AS f JOIN main.messages AS m ON m.id = f.id)`
	// The message of a request is its first answer, which can be a new one to an old prompt.
	sharedPrompts = `CREATE TEMP TABLE shared_prompts (source INTEGER NOT NULL, number INTEGER NOT NULL, PRIMARY KEY (source, number)) WITHOUT ROWID;
		INSERT INTO temp.shared_prompts
		SELECT source, number FROM main.requests
		WHERE source IN (SELECT id FROM temp.shared_sources) AND (message IN (SELECT id FROM temp.shared_messages)
			OR (source, started_at) IN (SELECT m.source, m.at FROM temp.shared_messages AS f JOIN main.messages AS m ON m.id = f.id))`
	// What the sessions of a project had that share nothing with another one.
	ownExtensions = `CREATE TEMP TABLE own_extensions (project TEXT, kind TEXT NOT NULL, name TEXT NOT NULL);
		INSERT INTO temp.own_extensions
		SELECT DISTINCT r.project, l.kind, l.name
		FROM main.listed_extensions AS l
		JOIN main.sources ON sources.id = l.source
		JOIN main.sessions AS s ON s.id = sources.session
		LEFT JOIN temp.project_of_each AS r ON r.id = s.repository
		WHERE l.source NOT IN (SELECT id FROM temp.shared_sources)`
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
