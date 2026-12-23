// Package antigravity reads the conversations of Antigravity: of its app, its IDE and its command agy.
//
// A conversation is a transcript with a JSON object per step, and a SQLite database beside it that has the
// model and the tokens. The app and the IDE can both have a copy of the same conversation, so its id
// decides what it is, not the folder. Conversations of old versions are in a format that is not public,
// and are left out.
//
// The folders also have files with secrets, of the terminals. This package names what it opens.
package antigravity

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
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

// readerVersion is the version of what this package finds in a conversation. A change needs a new one,
// and then every conversation is read again.
const readerVersion = 2

// apps are the folders of the app, of the command and of the IDE.
var apps = []string{"antigravity", "antigravity-cli", "antigravity-ide"}

// History is the folder of Gemini, which has one folder for each way to run Antigravity.
type History struct {
	folder string

	mu            sync.Mutex
	last, counted folder.Seen
	conversations map[string]conversation
	// about has what the lists of conversations say, and lists says when they changed.
	about map[string]about
	lists string
	// places has the folders of the conversations that had to be read for them.
	places map[string]place
}

// place is the folder of a conversation when it had this size and time.
type place struct {
	size    int64
	changed time.Time
	folder  string
}

var (
	_ agentlog.History = (*History)(nil)
	_ folder.Opener    = (*History)(nil)
)

// conversation has the files of one conversation: the best transcript and the best database of all apps.
type conversation struct {
	transcript, database agentlog.File
	about                about
}

// about is what the list of conversations of an app says about one.
type about struct {
	title   string
	folders []string
}

// NewHistory returns the history in this folder of Gemini.
func NewHistory(root string) *History { return &History{folder: root, places: map[string]place{}} }

// DefaultFolder returns where Antigravity keeps its files on this machine.
func DefaultFolder() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the history of Antigravity: %w", err)
	}
	return filepath.Join(home, ".gemini"), nil
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.Antigravity }

// Folder implements agentlog.History.
func (h *History) Folder() string { return filepath.Join(h.folder, apps[0]) }

// Checked implements agentlog.History. The files do not say which version wrote them.
func (h *History) Checked(string) bool { return false }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return whole.Version(readerVersion) }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, _ string, _ agentlog.Stored) (agentlog.Reader, error) {
	return whole.NewReader(source), nil
}

// Count implements agentlog.History.
func (h *History) Count() (files int, bytes int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &folder.Look{Root: h.folder, Last: h.counted}
	found := find(look)
	h.counted = look.Now
	for id := range found {
		c := found[id]
		bytes += c.transcript.Size + c.database.Size
	}
	return len(found), bytes
}

// Files implements agentlog.History.
func (h *History) Files(all bool) ([]agentlog.File, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &folder.Look{Root: h.folder, All: all, Last: h.last}
	found := find(look)
	h.last = look.Now
	h.readLists(look)
	files := make([]agentlog.File, 0, len(found))
	for id := range found {
		c := found[id]
		c.about = h.about[id]
		found[id] = c
		file := agentlog.File{Path: id, Size: c.size(), ModTime: c.changed()}
		key := whole.Key(agentlog.Antigravity, id)
		file.Source = agentlog.Source{Agent: agentlog.Antigravity, SessionID: id, Key: key, MainKey: key}
		files = append(files, file)
	}
	h.conversations = found
	slices.SortFunc(files, func(a, b agentlog.File) int { return strings.Compare(a.Path, b.Path) })
	return files, look.Err()
}

// size changes with the files and with what the list says: another title has to show.
func (c *conversation) size() int64 {
	return c.transcript.Size + c.database.Size + int64(len(c.about.title)+len(strings.Join(c.about.folders, "")))
}

func (c *conversation) changed() time.Time {
	if c.database.ModTime.After(c.transcript.ModTime) {
		return c.database.ModTime
	}
	return c.transcript.ModTime
}

const (
	fullTranscript  = "transcript_full.jsonl"
	shortTranscript = "transcript.jsonl"
)

// find finds the conversations that have a transcript.
func find(look *folder.Look) map[string]conversation {
	found := map[string]conversation{}
	nothing := func(string) (agentlog.Source, bool) { return agentlog.Source{}, false }
	for _, app := range apps {
		// What Found has after this place belongs to it.
		for _, id := range look.In([]string{app, "brain"}, nothing) {
			before := len(look.Found)
			look.In([]string{app, "brain", id, ".system_generated", "logs"}, func(name string) (agentlog.Source, bool) {
				return agentlog.Source{}, name == fullTranscript || name == shortTranscript
			})
			for i := range look.Found[before:] {
				file := &look.Found[before+i]
				if c := found[id]; c.transcript.Path == "" || isBetter(file, &c.transcript) {
					c.transcript = *file
					found[id] = c
				}
			}
		}
	}
	databases := map[string]agentlog.File{}
	for _, app := range apps {
		before := len(look.Found)
		look.In([]string{app, "conversations"}, func(name string) (agentlog.Source, bool) {
			return agentlog.Source{}, strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".db-wal")
		})
		// The journal counts as a part of its database.
		parts := map[string]agentlog.File{}
		for i := range look.Found[before:] {
			file := &look.Found[before+i]
			name := strings.TrimSuffix(file.Path, "-wal")
			sum := parts[name]
			sum.Path, sum.Size = name, sum.Size+file.Size
			if file.ModTime.After(sum.ModTime) {
				sum.ModTime = file.ModTime
			}
			parts[name] = sum
		}
		for name := range parts {
			id, file := strings.TrimSuffix(filepath.Base(name), ".db"), parts[name]
			if best := databases[id]; best.Path == "" || isBetter(&file, &best) {
				databases[id] = file
			}
		}
	}
	for id := range found {
		c := found[id]
		c.database = databases[id]
		found[id] = c
	}
	return found
}

// isBetter reports whether a file is the one to read: the full transcript, else the longer one.
func isBetter(a, b *agentlog.File) bool {
	isFull := func(f *agentlog.File) int {
		if filepath.Base(f.Path) == fullTranscript {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(isFull(a), isFull(b)), cmp.Compare(a.Size, b.Size), a.ModTime.Compare(b.ModTime)) > 0
}

// readLists reads the title and the folders of each conversation, when a list changed. The same databases
// have an index of all text, which stays unread.
func (h *History) readLists(look *folder.Look) {
	var stamps strings.Builder
	names := make([]string, 0, len(apps))
	for _, app := range apps {
		name := look.Path(app, "conversation_summaries.db")
		info, err := os.Stat(name)
		if err != nil {
			continue
		}
		names = append(names, name)
		fmt.Fprintln(&stamps, name, info.Size(), info.ModTime())
		if wal, err := os.Stat(name + "-wal"); err == nil {
			fmt.Fprintln(&stamps, wal.Size(), wal.ModTime())
		}
	}
	if stamps.String() == h.lists {
		return
	}
	found := map[string]about{}
	for _, name := range names {
		if err := readList(name, found); err != nil {
			look.Fail(fmt.Errorf("read the list of conversations of Antigravity: %w", err))
			return // The next look tries again.
		}
	}
	h.about, h.lists = found, stamps.String()
}

func readList(name string, found map[string]about) error {
	return whole.ReadDatabase(name, func(db *whole.Database) error { return addListed(db, found) })
}

func addListed(db *whole.Database, found map[string]about) error {
	const table = "conversation_summaries"
	if ok, err := db.Has(table, "conversation_id", "title", "workspace_uris"); !ok || err != nil {
		return err
	}
	return db.Each(func(rows *sql.Rows) error {
		var id, title, uris string
		if err := rows.Scan(&id, &title, &uris); err != nil {
			return err
		}
		a := found[id]
		a.title = cmp.Or(a.title, strings.TrimSpace(title))
		if len(a.folders) == 0 {
			var addresses []string
			_ = json.Unmarshal([]byte(uris), &addresses) // Another version has it in another way.
			for _, address := range addresses {
				if to := folderOf(address); to != "" {
					a.folders = append(a.folders, to)
				}
			}
		}
		found[id] = a
		return nil
	}, `SELECT conversation_id, coalesce(title, ''), coalesce(workspace_uris, '') FROM `+table)
}

// folderOf returns the folder of a file:// address, or "".
func folderOf(address string) string {
	to, err := url.Parse(address)
	if err != nil || to.Scheme != "file" {
		return ""
	}
	return filepath.Clean(to.Path)
}

// Where implements agentlog.History. Without one folder in the list, only the commands of the whole
// conversation say it.
func (h *History) Where(file *agentlog.File) (string, error) {
	c := h.conversation(file.Path)
	if len(c.about.folders) == 1 {
		return c.about.folders[0], nil
	}
	h.mu.Lock()
	known, ok := h.places[file.Path]
	h.mu.Unlock()
	if ok && known.size == c.size() && known.changed.Equal(c.changed()) {
		return known.folder, nil
	}
	steps, err := readTranscript(c.transcript.Path, &whole.Session{})
	if err != nil {
		return "", err
	}
	known = place{c.size(), c.changed(), c.folder(steps)}
	h.mu.Lock()
	h.places[file.Path] = known
	h.mu.Unlock()
	return known.folder, nil
}

// Open implements folder.Opener.
func (h *History) Open(id string) (folder.File, error) {
	c := h.conversation(id)
	session, err := c.read()
	if err != nil {
		return nil, err
	}
	return whole.NewFile(session, c.size(), c.changed())
}

func (h *History) conversation(id string) conversation {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conversations[id]
}
