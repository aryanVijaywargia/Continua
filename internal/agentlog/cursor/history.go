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
	"hash/crc32"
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
	// projects has what the transcripts say about each project of Cursor, by its folder there.
	projects map[string]*project
	// listed has the files of the last look, and summaries what Cursor says about the sessions.
	listed    map[string]agentlog.File
	summaries map[string]summary
	// summarized is the state of the database when they were read.
	summarized string
}

// project says where the user has a project.
type project struct {
	in string
	// searched has the size of each transcript that does not name the folder of a call.
	searched map[string]int64
}

// summary is what Cursor keeps about a session beside its count of the lines that agents wrote.
type summary struct{ title, model string }

var (
	_ agentlog.History = (*History)(nil)
	_ folder.Opener    = (*History)(nil)
)

// NewHistory returns the history in the folder of the projects.
func NewHistory(root string) *History {
	h := &History{projects: map[string]*project{}}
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
	for i := range look.Found {
		if filepath.Dir(look.Found[i].Path) != look.Root {
			sessions = append(sessions, look.Found[i])
		}
	}
	sessions = whole.Newest(sessions)
	for i := range sessions {
		sessions[i].Source = whole.SourceOf(agentlog.Cursor, sessions[i].Source.SessionID, parents)
	}
	return sessions
}

// Files implements agentlog.History. What the reader finds in a session depends on more than its transcript,
// so the size of a file has a part that changes with the rest: then the session is read again.
func (h *History) Files(all bool) ([]agentlog.File, error) {
	files, err := h.Tree.Files(all)
	byProject := map[string][]string{}
	for i := range files {
		in, _ := place(files[i].Path)
		byProject[in] = append(byProject[in], files[i].Path)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readSummaries()
	h.listed = make(map[string]agentlog.File, len(files))
	for in, paths := range byProject {
		h.search(in, paths)
	}
	for i := range files {
		in, id := place(files[i].Path)
		about := h.summaries[id]
		sum := crc32.ChecksumIEEE([]byte(h.projects[in].in + "\n" + about.title + "\n" + about.model))
		files[i].Size += int64(sum % 1024)
		h.listed[files[i].Path] = files[i]
	}
	return files, err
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
	in, id := place(path)
	h.mu.Lock()
	file, about := h.listed[path], h.summaries[id]
	h.mu.Unlock()
	session, err := read(path, h.folderOf(in, path), about)
	if err != nil {
		return nil, err
	}
	return whole.NewFile(session, file.Size, file.ModTime)
}

// Where implements agentlog.History.
func (h *History) Where(file *agentlog.File) (string, error) {
	in, _ := place(file.Path)
	return h.folderOf(in, file.Path), nil
}

// place returns the folder that Cursor has for the project of a transcript, and the id of the session.
func place(path string) (in, id string) {
	in = filepath.Dir(path)
	for filepath.Base(in) != transcripts && filepath.Dir(in) != in {
		in = filepath.Dir(in)
	}
	return filepath.Dir(in), strings.TrimSuffix(filepath.Base(path), suffix)
}

// folderOf returns the folder of the user in which a session was, or "".
func (h *History) folderOf(in, path string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.projects[in] == nil {
		h.search(in, []string{path})
	}
	return h.projects[in].in
}

// search finds the folder of the user for a project. Cursor writes it only as a name in which each other
// character is a hyphen, so it is the one with this name that a call of any session of the project has.
func (h *History) search(in string, paths []string) {
	p := h.projects[in]
	if p == nil {
		p = &project{searched: map[string]int64{}}
		h.projects[in] = p
	}
	slices.Sort(paths)
	for _, path := range paths {
		if p.in != "" {
			return
		}
		info, err := os.Stat(path)
		if err != nil || p.searched[path] == info.Size() {
			continue // It is gone, or it did not say it before.
		}
		p.searched[path] = info.Size()
		p.in = folderIn(path, filepath.Base(in))
	}
}

// readSummaries reads what Cursor says about the sessions when that changed. Most sessions are not there, and
// all are worth reading without it.
func (h *History) readSummaries() {
	name := filepath.Join(filepath.Dir(h.Root), "ai-tracking", "ai-code-tracking.db")
	state := ""
	for _, file := range []string{name, name + "-wal"} {
		if info, err := os.Stat(file); err == nil {
			state += fmt.Sprint(info.Size(), info.ModTime().UnixNano(), " ")
		}
	}
	if state == h.summarized {
		return
	}
	var found map[string]summary
	err := whole.ReadDatabase(name, func(db *whole.Database) error {
		found = map[string]summary{}
		if ok, err := db.Has("conversation_summaries", "conversationId", "title", "model"); err != nil || !ok {
			return err
		}
		return db.Each(func(rows *sql.Rows) error {
			var id string
			var s summary
			err := rows.Scan(&id, &s.title, &s.model)
			found[id] = s
			return err
		}, `SELECT conversationId, coalesce(title, ''), coalesce(model, '') FROM conversation_summaries WHERE conversationId IS NOT NULL`)
	})
	if err == nil || state == "" {
		h.summaries, h.summarized = found, state
	}
}

// literal makes a path a pattern that only this path matches.
var literal = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// changed is when the file of a session changed, for one that does not have the time of any prompt.
func changed(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
