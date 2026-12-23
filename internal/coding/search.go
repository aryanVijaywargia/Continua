package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

const (
	// maxBefore and maxAfter are how many bytes of a text a Match shows around the place.
	maxBefore = 60
	maxAfter  = 160
)

// Found says where the text of a search is in a session.
type Found struct {
	// Total is how many prompts, answers, inputs and outputs contain the text.
	Total int
	Best  Match
}

// Match is one text that contains the text of a search.
type Match struct {
	Role agentlog.Role
	// Kind and Name are those of the step, or "" for a prompt.
	Kind agentlog.Kind
	Name string
	// Request is the number of the request for a prompt, and Step is nil then.
	Request int64
	Step    *StepRef
	// Before, Text and After are the first place in one line. Text is as it is written here.
	Before, Text, After string
}

// needle is the text of a search.
type needle struct {
	plain string
	// escaped is how a JSON string has it, or nil when that is the same.
	escaped *string
}

func needleOf(text string) needle {
	n := needle{plain: lower(text)}
	var escaped bytes.Buffer
	encoder := json.NewEncoder(&escaped)
	encoder.SetEscapeHTML(false)
	// A string always encodes.
	_ = encoder.Encode(n.plain)
	if inside := strings.TrimSpace(escaped.String()); inside != `"`+n.plain+`"` {
		inside = inside[1 : len(inside)-1]
		n.escaped = &inside
	}
	return n
}

// lower is what lower() of SQLite does: only the letters A to Z. So a place in the result is the
// same place in the text.
func lower(text string) string {
	in := []byte(text)
	for i, c := range in {
		if 'A' <= c && c <= 'Z' {
			in[i] = c + 'a' - 'A'
		}
	}
	return string(in)
}

// searchSessions looks for a text in the prompts and steps of all sessions.
func (db *DB) searchSessions(ctx context.Context, text string) (map[int64]*codingsqlite.SearchSessionsRow, error) {
	n := needleOf(text)
	rows, err := db.q.SearchSessions(ctx, codingsqlite.SearchSessionsParams{Plain: n.plain, Escaped: n.escaped})
	if err != nil {
		return nil, fmt.Errorf("search the texts: %w", err)
	}
	bySession := make(map[int64]*codingsqlite.SearchSessionsRow, len(rows))
	for i := range rows {
		bySession[rows[i].Session] = &rows[i]
	}
	return bySession, nil
}

// addFound says of each of these sessions where the text is.
func (db *DB) addFound(ctx context.Context, sessions []Session, text string, found map[int64]*codingsqlite.SearchSessionsRow) error {
	n := needleOf(text)
	for i := range sessions {
		row := found[sessions[i].row.ID]
		if row == nil {
			continue
		}
		best, err := db.match(ctx, sessions[i].ID, n, &codingsqlite.SearchSessionRow{
			Source: row.Source, Role: row.Role, N: row.N, Name: row.Name, Kind: row.Kind, SubagentID: row.SubagentID,
		})
		if err != nil {
			return err
		}
		if best.Text == "" {
			continue // It was removed or changed since the search.
		}
		sessions[i].Found = &Found{Total: int(row.Total), Best: best}
	}
	return nil
}

// Matches finds a text in the prompts and steps of one session, in the order of time. It
// returns the first ones, and how many there are.
func (db *DB) Matches(ctx context.Context, id, text string, limit int) ([]Match, int, error) {
	session, err := db.q.GetSessionByPublicID(ctx, id)
	if err != nil {
		return nil, 0, notFound(err)
	}
	n := needleOf(text)
	rows, err := db.q.SearchSession(ctx, codingsqlite.SearchSessionParams{Session: session.ID, Plain: n.plain, Escaped: n.escaped})
	if err != nil {
		return nil, 0, fmt.Errorf("search the texts of a session: %w", err)
	}
	total := len(rows)
	matches := make([]Match, 0, min(limit, total))
	for i := range rows {
		if len(matches) == limit {
			break
		}
		match, err := db.match(ctx, id, n, &rows[i])
		if err != nil {
			return nil, 0, err
		}
		if match.Text == "" {
			total-- // It was removed or changed since the search.
			continue
		}
		matches = append(matches, match)
	}
	return matches, total, nil
}

func (db *DB) match(ctx context.Context, session string, n needle, row *codingsqlite.SearchSessionRow) (Match, error) {
	m := Match{Role: agentlog.Role(row.Role), Kind: agentlog.Kind(row.Kind), Name: row.Name}
	if m.Kind == agentlog.Answer {
		m.Name = modelOf(m.Name)
	}
	if m.Role == agentlog.Prompt {
		m.Request = row.N
	} else {
		m.Step = &StepRef{ID: publicID(row.Source, row.N), SessionID: session, SubagentID: row.SubagentID, Seq: row.N}
	}
	text, err := db.text(ctx, row.Source, m.Role, row.N)
	if err != nil {
		return Match{}, err
	}
	m.Before, m.Text, m.After = n.around(m.Role, text.Text)
	return m, nil
}

// around returns the first place of the needle in a text, with a part of the text before and
// after it. All three are "" when the text has it no more.
func (n needle) around(role agentlog.Role, text string) (before, found, after string) {
	in, isJSON := lower(text), role == agentlog.Input && strings.HasPrefix(text, "{")
	at, size := strings.Index(in, n.plain), len(n.plain)
	// The escaped form first: the plain one can be a part of it that starts inside an escape.
	if role == agentlog.Input && n.escaped != nil {
		if i := strings.Index(in, *n.escaped); i >= 0 && (isJSON || at < 0) {
			at, size = i, len(*n.escaped)
		}
	}
	if at < 0 {
		return "", "", ""
	}
	end := at + size
	before, found, after = text[max(0, at-maxBefore):at], text[at:end], text[end:min(len(text), end+maxAfter)]
	for before != "" && !utf8.RuneStart(before[0]) {
		before = before[1:]
	}
	for after != "" && !utf8.ValidString(after) {
		after = after[:len(after)-1]
	}
	if isJSON {
		before = strings.TrimPrefix(unescape(before), `{"command":"`)
		found, after = unescape(found), unescape(after)
	}
	if at > maxBefore {
		before = "…" + before
	}
	if end+maxAfter < len(text) {
		after += "…"
	}
	return inLine(before), inLine(found), inLine(after)
}

var jsonEscapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n", `\r`, "\r", `\t`, "\t", `\/`, "/")

// unescape is for a part of a JSON text, where an escape can be cut in two.
func unescape(part string) string { return jsonEscapes.Replace(part) }

var spaces = regexp.MustCompile(`\s+`)

// inLine makes one line of a part of a text, and keeps a space at its ends.
func inLine(part string) string { return spaces.ReplaceAllString(part, " ") }
