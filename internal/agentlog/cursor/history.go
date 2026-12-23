// Package cursor reads the sessions of Cursor: those of its editor and of its agent for the terminal.
//
// A session is a file of transcript lines, and so is each subagent. Cursor writes the prompts, the answers and
// the calls, but no result of a call, no tokens and no model, and of the times only that of each prompt.
//
// The databases of the editor have more, and a sign-in too, so this package never opens them.
package cursor

import (
	"cmp"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// readerVersion is the version of what this package finds in a session. A change needs a new one, and
// then every session is read again.
const readerVersion = 1

const (
	transcripts   = "agent-transcripts"
	subagentsName = "subagents"
	suffix        = ".jsonl"
)

// History is the folder with the projects of Cursor.
type History struct {
	whole.Tree

	mu sync.Mutex
	// folders has where the user has the project of each folder of Cursor, and searched has the size of the
	// transcripts that do not say it.
	folders  map[string]string
	searched map[string]int64
}

var (
	_ agentlog.History = (*History)(nil)
	_ folder.Opener    = (*History)(nil)
)

// NewHistory returns the history in the folder of the projects.
func NewHistory(root string) *History {
	h := &History{folders: map[string]string{}, searched: map[string]int64{}}
	h.Root, h.Find = root, find
	return h
}

// DefaultFolder returns where Cursor keeps the transcripts on this machine.
func DefaultFolder() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the history of Cursor: %w", err)
	}
	return filepath.Join(cmp.Or(os.Getenv("CURSOR_DATA_DIR"), filepath.Join(home, ".cursor")), "projects"), nil
}

func find(look *folder.Look) []agentlog.File {
	transcript := func(name string) (agentlog.Source, bool) {
		id, ok := strings.CutSuffix(name, suffix)
		return agentlog.Source{SessionID: id}, ok
	}
	parents := map[string]string{} // Of each subagent.
	for _, project := range look.In(nil, transcript) {
		if project == transcripts {
			continue // A session without a project.
		}
		// An older version has the files here, and a newer one has a folder for each session.
		for _, session := range look.In([]string{project, transcripts}, transcript) {
			if !slices.Contains(look.In([]string{project, transcripts, session}, transcript), subagentsName) {
				continue
			}
			before := len(look.Found)
			look.In([]string{project, transcripts, session, subagentsName}, transcript)
			for i := range look.Found[before:] {
				parents[look.Found[before+i].Source.SessionID] = session
			}
		}
	}
	sessions := make([]agentlog.File, 0, len(look.Found))
	seen := map[string]bool{}
	for i := range look.Found {
		file := look.Found[i]
		id := file.Source.SessionID
		if filepath.Dir(file.Path) == look.Root || seen[id] {
			continue
		}
		seen[id] = true
		file.Source = whole.SourceOf(agentlog.Cursor, id, parents)
		sessions = append(sessions, file)
	}
	return sessions
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.Cursor }

// Checked implements agentlog.History. The files do not say which version wrote them.
func (h *History) Checked(string) bool { return false }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return whole.Version(readerVersion) }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, _ string, _ agentlog.Stored) (agentlog.Reader, error) {
	return whole.NewReader(source), nil
}

// Open implements folder.Opener.
func (h *History) Open(path string) (folder.File, error) {
	in, err := h.folderOf(path)
	if err != nil {
		return nil, err
	}
	session, err := read(path, in, h.summaryOf(path))
	if err != nil {
		return nil, err
	}
	return h.Packed(path, session)
}

// Where implements agentlog.History.
func (h *History) Where(file *agentlog.File) (string, error) { return h.folderOf(file.Path) }

// place returns the folder that Cursor has for the project of a transcript, and the id of the session.
func place(path string) (project, id string) {
	project = filepath.Dir(path)
	for filepath.Base(project) != transcripts && filepath.Dir(project) != project {
		project = filepath.Dir(project)
	}
	return filepath.Dir(project), strings.TrimSuffix(filepath.Base(path), suffix)
}

// folderOf returns the folder of the user in which a session was, or "". Cursor writes it only as a name in
// which each other character is a hyphen, so the folder is the one with this name that a call has in it:
// a call of the session, or one of another session of the same project.
func (h *History) folderOf(path string) (string, error) {
	project, _ := place(path)
	h.mu.Lock()
	defer h.mu.Unlock()
	if in := h.folders[project]; in != "" {
		return in, nil
	}
	others, err := filepath.Glob(filepath.Join(literal.Replace(project), transcripts, "*", "*"+suffix))
	if err != nil {
		return "", fmt.Errorf("find the folder of a session: %w", err)
	}
	name := filepath.Base(project)
	for _, file := range append([]string{path}, others...) {
		info, err := os.Stat(file)
		if err != nil || h.searched[file] == info.Size() {
			continue // It is gone, or it did not say it before.
		}
		in, err := folderIn(file, name)
		if err != nil {
			return "", err
		}
		if in != "" {
			h.folders[project] = in
			return in, nil
		}
		h.searched[file] = info.Size()
	}
	return existing(name), nil
}

// literal makes a path a pattern that only this path matches.
var literal = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// existing returns the only folder of this machine whose name for Cursor this is, or "". It looks only at
// folders with hyphens, because it does not list what the user has.
func existing(name string) string {
	var found []string
	var look func(in string, words []string)
	look = func(in string, words []string) {
		if len(words) == 0 {
			found = append(found, in)
			return
		}
		for n := 1; n <= len(words) && len(found) < 2; n++ {
			next := filepath.Join(in, strings.Join(words[:n], "-"))
			if info, err := os.Stat(next); err == nil && info.IsDir() {
				look(next, words[n:])
			}
		}
	}
	look(string(filepath.Separator), strings.Split(name, "-"))
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

// summary is what Cursor keeps about a session beside its count of the lines that agents wrote.
type summary struct{ title, model string }

// summaryOf returns the summary of a session. Most sessions have none, and are worth reading without it.
func (h *History) summaryOf(path string) (s summary) {
	_, id := place(path)
	name := filepath.Join(filepath.Dir(h.Root), "ai-tracking", "ai-code-tracking.db")
	_ = whole.ReadDatabase(name, func(db *whole.Database) error {
		if ok, err := db.Has("conversation_summaries", "conversationId", "title", "model"); err != nil || !ok {
			return err
		}
		return db.Each(func(rows *sql.Rows) error { return rows.Scan(&s.title, &s.model) },
			`SELECT coalesce(title, ''), coalesce(model, '') FROM conversation_summaries WHERE conversationId = ?`, id)
	})
	return s
}

// changed is when the file of a session changed, for one that does not have the time of any prompt.
func changed(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
