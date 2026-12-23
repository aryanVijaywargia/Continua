package codex

import (
	"bufio"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// readerVersion is the version of the Reader. A change of what it finds in the same file
// needs a new one, and then every file is read again. So does a new shell.CheckVersion.
const readerVersion = 6

// maxHeader is the longest first line that is read to see which session a file belongs to. It
// has the agent's own instructions in it.
const maxHeader = 4 << 20

// History is the home folder of Codex. It has a file per thread below sessions/<year>/<month>/
// <day>, and in archived_sessions the threads that the user put away. A thread is a session, or
// the work of a subagent. Codex compresses old files.
type History struct {
	folder string

	mu sync.Mutex
	// last is what the last look of Files found, and counted that of Count.
	last, counted folder.Seen
	// headers has the first record of each file, by its path. It changes only when somebody
	// repairs a damaged one.
	headers map[string]header
}

var _ agentlog.History = (*History)(nil)

// NewHistory returns the history in this home folder of Codex.
func NewHistory(home string) *History {
	return &History{folder: home, headers: map[string]header{}}
}

// DefaultFolder returns where Codex keeps its files on this machine.
func DefaultFolder() (string, error) {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the history of Codex: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.Codex }

// Folder implements agentlog.History.
func (h *History) Folder() string { return filepath.Join(h.folder, "sessions") }

// checkedVersions are the versions whose real files the reader was compared with.
var checkedVersions = []string{"0.115.0", "0.135.0", "0.146.0", "0.179.0"}

// Where implements agentlog.History.
func (h *History) Where(file *agentlog.File) (string, error) {
	about, err := readHeader(file.Path)
	return about.Cwd, err
}

// Checked implements agentlog.History.
func (h *History) Checked(version string) bool { return slices.Contains(checkedVersions, version) }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return readerVersion*1000 + shell.CheckVersion }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, state string, stored agentlog.Stored) (agentlog.Reader, error) {
	return newReader(source, state, stored)
}

// Count implements agentlog.History.
func (h *History) Count() (files int, bytes int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &folder.Look{Root: h.folder, Last: h.counted}
	h.counted = find(look)
	found := unique(look.Found)
	for i := range found {
		bytes += found[i].Size
	}
	return len(found), bytes
}

// Files implements agentlog.History. A folder that does not exist has no files.
func (h *History) Files(all bool) ([]agentlog.File, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &folder.Look{Root: h.folder, All: all, Last: h.last}
	h.last = find(look)
	found := unique(look.Found)
	headers := make(map[string]header, len(found))
	threads := make(map[string]header, len(found))
	damaged := map[string]string{}
	files := found[:0]
	for i := range found {
		name := found[i].Path
		about, ok := h.headers[name]
		if !ok || about.ID == "" && (about.size != found[i].Size || !about.modTime.Equal(found[i].ModTime)) {
			var err error
			if about, err = readHeader(name); errors.Is(err, fs.ErrNotExist) {
				continue // Codex has moved or deleted it.
			} else if err != nil {
				found[i].Err = err
				damaged[name] = threadOf(name)
				files = append(files, found[i])
				continue
			}
			if about.ID == "" && !about.complete {
				continue // The agent is writing the line.
			}
			about.size, about.modTime = found[i].Size, found[i].ModTime
		}
		headers[name] = about
		if about.ID == "" {
			continue // The first versions had another format.
		}
		if _, ok := threads[about.ID]; !ok {
			threads[about.ID] = about
		}
		files = append(files, found[i])
	}
	h.headers = headers
	keys := make(map[string]bool, len(files))
	for i := range files {
		about, name := headers[files[i].Path], threadFile(files[i].Path)
		if id, ok := damaged[files[i].Path]; ok {
			about.ID = id
		}
		source := about.source(name, threads)
		if keys[source.Key] { // Some versions wrote a new file when the user went on with a thread.
			source.Key = keyOf(name)
			if source.Subagent == nil {
				source.MainKey, source.GoesOnFrom = source.Key, keyOf(about.ID)
			}
		}
		keys[source.Key] = true
		files[i].Source = source
	}
	return files, look.Err()
}

// find finds the files of all threads, and returns what is in each folder.
func find(look *folder.Look) folder.Seen {
	threads := func(name string) (agentlog.Source, bool) {
		plain := strings.TrimSuffix(name, folder.PackedSuffix)
		return agentlog.Source{}, strings.HasPrefix(plain, "rollout-") && strings.HasSuffix(plain, ".jsonl")
	}
	look.In([]string{"archived_sessions"}, threads)
	// Below sessions are the year, the month and the day.
	var below func(place []string, depth int)
	below = func(place []string, depth int) {
		for _, name := range look.In(place, threads) {
			if depth > 0 {
				below(append(slices.Clone(place), name), depth-1)
			}
		}
	}
	below([]string{"sessions"}, 3)
	return look.Now
}

// threadFile returns the name of a file as it is before Codex compresses it.
func threadFile(file string) string {
	return strings.TrimSuffix(filepath.Base(file), folder.PackedSuffix)
}

// nameOfThread is the end of the name of a file.
var nameOfThread = regexp.MustCompile(`-([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.jsonl$`)

// threadOf returns the thread of a file that cannot be read, by its name.
func threadOf(file string) string {
	name := threadFile(file)
	if id := nameOfThread.FindStringSubmatch(name); id != nil {
		return id[1]
	}
	return name
}

// unique leaves out a file that is there a second time: Codex can stop while it compresses a
// file or moves it. The one that is not compressed wins, and then the longer one.
func unique(files []agentlog.File) []agentlog.File {
	files = slices.Clone(files)
	slices.SortStableFunc(files, func(a, b agentlog.File) int {
		return cmp.Or(cmp.Compare(threadFile(a.Path), threadFile(b.Path)), cmp.Compare(len(filepath.Ext(b.Path)), len(filepath.Ext(a.Path))), cmp.Compare(b.Size, a.Size))
	})
	return slices.CompactFunc(files, func(a, b agentlog.File) bool { return threadFile(a.Path) == threadFile(b.Path) })
}

// header is what the first record of a file says about the thread. It has no private text but
// the names that the parent agent gave to a subagent.
type header struct {
	ID       string `json:"id"`
	ForkedOf string `json:"forked_from_id"`
	ParentID string `json:"parent_thread_id"`
	Nickname string `json:"agent_nickname"`
	Role     string `json:"agent_role"`
	Path     string `json:"agent_path"`
	Cwd      string `json:"cwd"`
	// ThreadSource is user, subagent or guardian_review.
	ThreadSource string `json:"thread_source"`
	// Source is a name such as cli, or an object for a subagent.
	Source json.RawMessage `json:"source"`
	// HistoryBase is there when the file has only what is new in the thread.
	HistoryBase *struct {
		ThreadID string `json:"thread_id"`
	} `json:"history_base"`

	// complete is false when the end of the line was not there yet.
	complete bool
	// size and modTime are those of the file when it was read.
	size    int64
	modTime time.Time
}

type subagentSource struct {
	Subagent struct {
		Other       string `json:"other"`
		ThreadSpawn *struct {
			ParentID string `json:"parent_thread_id"`
			Path     string `json:"agent_path"`
			Nickname string `json:"agent_nickname"`
			Role     string `json:"agent_role"`
		} `json:"thread_spawn"`
	} `json:"subagent"`
}

func readHeader(name string) (header, error) {
	file, err := folder.Open(name)
	if err != nil {
		return header{}, err
	}
	defer file.Close()
	line, err := bufio.NewReader(io.NewSectionReader(file, 0, maxHeader)).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return header{}, err
	}
	return parseHeader(line, err == nil || len(line) == maxHeader), nil
}

func parseHeader(line []byte, complete bool) header {
	var first struct {
		Type    string `json:"type"`
		Payload header `json:"payload"`
	}
	if err := json.Unmarshal(line, &first); err != nil || first.Type != "session_meta" {
		return header{complete: complete}
	}
	about := first.Payload
	about.complete = complete
	var from subagentSource
	_ = json.Unmarshal(about.Source, &from) // A name says nothing about a subagent.
	if spawn := from.Subagent.ThreadSpawn; spawn != nil {
		about.ParentID = cmp.Or(about.ParentID, spawn.ParentID)
		about.Path, about.Nickname = cmp.Or(about.Path, spawn.Path), cmp.Or(about.Nickname, spawn.Nickname)
		about.Role = cmp.Or(about.Role, spawn.Role)
	}
	about.Role = cmp.Or(about.Role, from.Subagent.Other)
	return about
}

// goesOnItself reports whether the file is a later part of its own thread.
func (h *header) goesOnItself() bool { return h.HistoryBase != nil && h.HistoryBase.ThreadID == h.ID }

// source says which session the file belongs to. Its key does not depend on the folder, because
// Codex moves and compresses files.
func (h *header) source(file string, threads map[string]header) agentlog.Source {
	key := keyOf(h.ID)
	if h.goesOnItself() {
		key = keyOf(file)
	}
	source := agentlog.Source{Agent: agentlog.Codex, SessionID: h.ID, Key: key, MainKey: key}
	if h.ParentID == "" || h.ParentID == h.ID {
		switch {
		case h.goesOnItself():
			source.GoesOnFrom = keyOf(h.ID)
		case h.ForkedOf != "":
			source.GoesOnFrom = keyOf(h.ForkedOf)
		}
		return source
	}
	// A subagent can start others. All belong to the session that started the first one.
	root, parents := h.ParentID, []string(nil)
	for range len(threads) {
		parent, ok := threads[root]
		if !ok || parent.ParentID == "" {
			break
		}
		parents = append(parents, keyOf(root))
		root = parent.ParentID
	}
	source.Parents = parents
	source.SessionID, source.MainKey = root, keyOf(root)
	source.Subagent = &agentlog.Subagent{
		ID: h.ID, Name: cmp.Or(h.Role, reviewer(h.ThreadSource)), Task: strings.ReplaceAll(path.Base("/"+h.Path), "_", " "),
	}
	if h.Path == "" {
		source.Subagent.Task = ""
	}
	return source
}

// reviewer names a thread in which Codex itself checks what another one wants to do.
func reviewer(threadSource string) string {
	if threadSource == "guardian_review" {
		return threadSource
	}
	return ""
}

// keyOf names a file by its thread.
func keyOf(name string) string {
	sum := sha256.Sum256([]byte(string(agentlog.Codex) + "/" + name))
	return hex.EncodeToString(sum[:16])
}
