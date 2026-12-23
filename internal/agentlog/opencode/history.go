// Package opencode reads the sessions of OpenCode from its SQLite database.
//
// The database has three layouts. OpenCode 1.x writes the tables session, message and part. OpenCode 2.x
// writes session_v2 and session_message, first with the content in the message and later in session_part,
// and copies the old sessions there. A session can be in both sets, so each one is read from the set that
// has its newest message.
//
// The database also has tables with sign-ins and secrets. This package names the tables that it reads,
// and never lists the others.
package opencode

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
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
const readerVersion = 3

// liveFor is how long after its last change a session is looked at whenever the database changed.
const liveFor = 24 * time.Hour

// History is the data folder of OpenCode.
type History struct {
	folder string
	// file is the database when the user named one, or "".
	file string
	// configs are the files that can name MCP servers.
	configs []string

	mu   sync.Mutex
	last map[string]listing
}

var (
	_ agentlog.History = (*History)(nil)
	_ folder.Opener    = (*History)(nil)
)

// listing has the sessions of one database at a look.
type listing struct {
	stamp stamp
	// quick is true when the numbers of old sessions are those of an earlier look.
	quick    bool
	sessions map[string]session
}

// stamp changes with every write to a database.
type stamp struct {
	size, walSize       int64
	modTime, walModTime time.Time
}

// Places says where OpenCode keeps its files. File is "" unless the user named the database.
type Places struct{ Data, File, Config string }

// NewHistory returns the history in these places.
func NewHistory(places Places) *History {
	h := &History{folder: places.Data, file: places.File, last: map[string]listing{}}
	if places.Config != "" {
		h.configs = configsIn(places.Config)
	}
	return h
}

// DefaultPlaces returns where OpenCode keeps its files on this machine.
func DefaultPlaces() (Places, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Places{}, fmt.Errorf("find the history of OpenCode: %w", err)
	}
	data := filepath.Join(cmp.Or(os.Getenv("XDG_DATA_HOME"), filepath.Join(home, ".local", "share")), "opencode")
	file := os.Getenv("OPENCODE_DB")
	if file != "" && !filepath.IsAbs(file) {
		file = filepath.Join(data, file)
	}
	return Places{
		Data: data, File: file,
		Config: filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "opencode"),
	}, nil
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.OpenCode }

// Folder implements agentlog.History.
func (h *History) Folder() string {
	if h.file != "" {
		return filepath.Dir(h.file)
	}
	return h.folder
}

// checkedVersions are the versions whose real databases the reader was compared with.
var checkedVersions = []string{
	"1.18.20", "1.18.21", "1.18.22", "1.18.23", "1.18.29", "1.19.5", "1.19.6", "2.0.18", "2.0.32", "2.6.7",
}

// Checked implements agentlog.History.
func (h *History) Checked(version string) bool { return slices.Contains(checkedVersions, version) }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return whole.Version(readerVersion) }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, _ string, _ agentlog.Stored) (agentlog.Reader, error) {
	return whole.NewReader(source), nil
}

// Count implements agentlog.History. It returns the databases, because only their content says how many
// sessions they have.
func (h *History) Count() (files int, bytes int64) {
	for _, name := range h.databases() {
		if now, err := stampOf(name); err == nil {
			files++
			bytes += now.size + now.walSize
		}
	}
	return files, bytes
}

// databases returns the databases that are there. Each release channel of OpenCode has its own.
func (h *History) databases() []string {
	if h.file != "" {
		return []string{h.file}
	}
	found, _ := filepath.Glob(filepath.Join(h.folder, "opencode*.db")) // Only a bad pattern is an error.
	slices.SortFunc(found, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	return found
}

func stampOf(name string) (stamp, error) {
	info, err := os.Stat(name)
	if err != nil {
		return stamp{}, err
	}
	now := stamp{size: info.Size(), modTime: info.ModTime()}
	if wal, err := os.Stat(name + "-wal"); err == nil {
		now.walSize, now.walModTime = wal.Size(), wal.ModTime()
	}
	return now, nil
}

// Files implements agentlog.History. A session is a file, whose size is the number of its rows.
func (h *History) Files(all bool) ([]agentlog.File, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var files []agentlog.File
	var failed error
	next := make(map[string]listing, len(h.last))
	seen := map[string]bool{}
	for _, name := range h.databases() {
		now, err := stampOf(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		last, ok := h.last[name]
		if err == nil && (!ok || last.stamp != now || all && last.quick) {
			before := last.sessions
			if all {
				before = nil
			}
			var sessions map[string]session
			if sessions, err = list(name, before); err == nil {
				last = listing{stamp: now, quick: before != nil, sessions: sessions}
			}
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("list the sessions of OpenCode: %w", err))
		}
		if last.sessions == nil {
			continue
		}
		next[name] = last
		for id := range last.sessions {
			if s := last.sessions[id]; !seen[id] && s.rows > 0 {
				seen[id] = true
				files = append(files, agentlog.File{
					Source: sourceOf(id, last.sessions), Path: name + separator + id, Size: s.rows, ModTime: s.changed,
				})
			}
		}
	}
	h.last = next
	slices.SortFunc(files, func(a, b agentlog.File) int { return strings.Compare(a.Path, b.Path) })
	return files, failed
}

// separator is between the database and the session in the Path of a file.
const separator = "\x00"

// sourceOf says which session a session belongs to: that of a subagent has the one that started it.
func sourceOf(id string, sessions map[string]session) agentlog.Source {
	key := whole.Key(agentlog.OpenCode, id)
	source := agentlog.Source{Agent: agentlog.OpenCode, SessionID: id, Key: key, MainKey: key}
	self := sessions[id]
	if self.parent == "" || self.parent == id {
		return source
	}
	root := self.parent
	for range len(sessions) {
		parent := sessions[root].parent
		if parent == "" || parent == root {
			break
		}
		source.Parents = append(source.Parents, whole.Key(agentlog.OpenCode, root))
		root = parent
	}
	source.SessionID, source.MainKey = root, whole.Key(agentlog.OpenCode, root)
	task, name := self.title, self.agent
	if before, after, ok := strings.Cut(task, " (@"); ok && strings.HasSuffix(after, " subagent)") {
		task, name = before, cmp.Or(name, strings.TrimSuffix(after, " subagent)"))
	}
	source.Subagent = &agentlog.Subagent{ID: id, Name: name, Task: task}
	return source
}

// Where implements agentlog.History.
func (h *History) Where(file *agentlog.File) (string, error) {
	name, id, _ := strings.Cut(file.Path, separator)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last[name].sessions[id].directory, nil
}

// Open implements folder.Opener.
func (h *History) Open(path string) (folder.File, error) {
	name, id, _ := strings.Cut(path, separator)
	var about session
	var c *converter
	err := withDatabase(name, func(d *database) (err error) {
		if about, err = d.session(id); err != nil {
			return err
		}
		c = newConverter(&about, serversOf(append(slices.Clone(h.configs), configsIn(about.directory)...)))
		if about.isNew {
			return d.readNew(c)
		}
		return d.readOld(c)
	})
	if err != nil {
		return nil, fmt.Errorf("read a session of OpenCode: %w", err)
	}
	return whole.NewFile(c.finish(), about.rows, about.changed)
}
