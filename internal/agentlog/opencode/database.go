package opencode

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// session is the row of a session, and what its other rows say about when it changed.
type session struct {
	id, parent, directory, title, version, agent string

	// created is when the session began. The messages that a fork has from before are older.
	created int64
	// updated is the time of the row itself. OpenCode does not change it with every part.
	updated int64
	// isNew is true when the tables of OpenCode 2.x have the newest message.
	isNew bool
	// rows counts the messages and their parts, and changed is the time of the last change of any.
	rows    int64
	changed time.Time
}

// database is a database of OpenCode.
type database struct{ *whole.Database }

func withDatabase(name string, read func(*database) error) error {
	return whole.ReadDatabase(name, func(db *whole.Database) error { return read(&database{db}) })
}

// list returns the sessions of a database. Those of before that are old and did not change are as they
// were.
func list(name string, before map[string]session) (found map[string]session, err error) {
	return found, withDatabase(name, func(d *database) (err error) {
		found, err = d.list(before)
		return err
	})
}

func (d *database) list(before map[string]session) (map[string]session, error) {
	found, err := d.all("")
	if err != nil {
		return nil, err
	}
	for id := range found {
		s := found[id]
		if last, ok := before[id]; ok && last.updated == s.updated && time.Since(last.changed) > liveFor {
			s.isNew, s.rows, s.changed = last.isNew, last.rows, last.changed
		} else if err := d.measure(&s); err != nil {
			return nil, err
		}
		found[id] = s
	}
	return found, nil
}

// session returns one session.
func (d *database) session(id string) (session, error) {
	found, err := d.all(id)
	if err != nil {
		return session{}, err
	}
	s, ok := found[id]
	if !ok {
		return s, os.ErrNotExist
	}
	err = d.measure(&s)
	return s, err
}

// all returns the rows of all sessions, or that of the one with this id. A session can be in both tables.
func (d *database) all(id string) (map[string]session, error) {
	found := map[string]session{}
	for _, table := range []string{"session", "session_v2"} {
		sessions, err := d.sessions(table, id)
		if err != nil {
			return nil, err
		}
		for i := range sessions {
			s := sessions[i]
			s.updated = max(s.updated, found[s.id].updated)
			found[s.id] = s
		}
	}
	return found, nil
}

// sessions reads the rows of a table of sessions, or the one with this id.
func (d *database) sessions(table, id string) (found []session, err error) {
	if ok, err := d.Has(table, "id", "parent_id", "directory", "title", "version", "time_created", "time_updated"); !ok || err != nil {
		return nil, err
	}
	agent := "NULL"
	if ok, err := d.Has(table, "agent"); err != nil {
		return nil, err
	} else if ok {
		agent = "agent"
	}
	err = d.Each(func(rows *sql.Rows) error {
		var s session
		err := rows.Scan(&s.id, &s.parent, &s.directory, &s.title, &s.version, &s.agent, &s.created, &s.updated)
		found = append(found, s)
		return err
	}, `SELECT id, coalesce(parent_id, ''), coalesce(directory, ''), coalesce(title, ''),
		coalesce(version, ''), coalesce(`+agent+`, ''), coalesce(time_created, 0), coalesce(time_updated, 0) FROM `+table+` WHERE ?1 = '' OR id = ?1`, id)
	return found, err
}

// measure finds which tables have the newest message of a session, and when it changed last.
func (d *database) measure(s *session) error {
	newest := map[bool]int64{}
	rows, changed := map[bool]int64{}, map[bool]int64{}
	for _, t := range []struct {
		table string
		isNew bool
		parts bool
	}{{"message", false, false}, {"part", false, true}, {"session_message", true, false}, {"session_part", true, true}} {
		if ok, err := d.Has(t.table, "session_id", "time_created", "time_updated"); err != nil {
			return err
		} else if !ok {
			continue
		}
		var n, created, updated int64
		err := d.Each(func(rows *sql.Rows) error { return rows.Scan(&n, &created, &updated) },
			`SELECT count(*), coalesce(max(time_created), 0), coalesce(max(time_updated), 0) FROM `+t.table+` WHERE session_id = ?`, s.id)
		if err != nil {
			return err
		}
		rows[t.isNew] += n
		changed[t.isNew] = max(changed[t.isNew], updated)
		if !t.parts {
			newest[t.isNew] = created
		}
	}
	s.isNew = newest[true] > 0 && newest[true] >= newest[false]
	s.rows = rows[s.isNew]
	s.changed = time.UnixMilli(max(changed[s.isNew], s.updated)).UTC()
	return nil
}

// readOld reads a session from the tables of OpenCode 1.x.
func (d *database) readOld(c *converter) error {
	parts, err := d.parts(`SELECT message_id, data, time_created FROM part WHERE session_id = ? ORDER BY message_id, id`, c.about.id)
	if err != nil {
		return err
	}
	return d.each(`SELECT id, '', data, time_created FROM message WHERE session_id = ? ORDER BY time_created, id`, c.about.id, func(m *message) {
		c.oldMessage(m, parts[m.id])
	})
}

// readNew reads a session from the tables of OpenCode 2.x.
func (d *database) readNew(c *converter) error {
	if err := d.instructions(c); err != nil {
		return err
	}
	var parts map[string][]part
	if ok, err := d.Has("session_part", "message_id", "ordinal", "data"); err != nil {
		return err
	} else if ok {
		if parts, err = d.parts(`SELECT message_id, data, time_created FROM session_part WHERE session_id = ? ORDER BY message_id, ordinal`, c.about.id); err != nil {
			return err
		}
	}
	return d.each(`SELECT id, type, data, time_created FROM session_message WHERE session_id = ? ORDER BY seq`, c.about.id, func(m *message) {
		c.newMessage(m, parts[m.id])
	})
}

// message is a row of a message, and part one of a part of it. at is in milliseconds.
type (
	message struct {
		id, kind string
		data     json.RawMessage
		at       int64
	}
	part struct {
		data json.RawMessage
		at   int64
	}
)

func (d *database) each(query, session string, do func(*message)) error {
	return d.Each(func(rows *sql.Rows) error {
		var m message
		if err := rows.Scan(&m.id, &m.kind, (*[]byte)(&m.data), &m.at); err != nil {
			return err
		}
		do(&m)
		return nil
	}, query, session)
}

func (d *database) parts(query, session string) (map[string][]part, error) {
	found := map[string][]part{}
	return found, d.Each(func(rows *sql.Rows) error {
		var id string
		var p part
		err := rows.Scan(&id, (*[]byte)(&p.data), &p.at)
		found[id] = append(found[id], p)
		return err
	}, query, session)
}

// instructions reads the list of skills that the model got. The other instructions stay unread.
func (d *database) instructions(c *converter) error {
	const list = "core/skill-guidance"
	for table, columns := range map[string][]string{"instruction_state": {"session_id", "current_values"}, "instruction_blob": {"hash", "value"}} {
		if ok, err := d.Has(table, columns...); !ok || err != nil {
			return err
		}
	}
	var value string
	err := d.Each(func(rows *sql.Rows) error { return rows.Scan(&value) }, `SELECT b.value FROM instruction_state s
		JOIN instruction_blob b ON b.hash = (SELECT value FROM json_each(s.current_values) WHERE key = ?)
		WHERE s.session_id = ?`, list, c.about.id)
	if err != nil || value == "" {
		return err
	}
	var skills []struct {
		ID          string `json:"id"`
		Description string `json:"description"`
	}
	if json.Unmarshal([]byte(value), &skills) != nil {
		return nil // Another version has it in another way.
	}
	for _, skill := range skills {
		c.out.ShowSkill(skill.ID, strings.TrimSpace(skill.Description) != "")
	}
	return nil
}
