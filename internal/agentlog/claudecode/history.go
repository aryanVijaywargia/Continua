package claudecode

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// readerVersion is the version of the Reader. A change of what it finds in the same file
// needs a new one, and then every file is read again. So does a new shell.CheckVersion.
const readerVersion = 1

// liveFor is how long after its last change a file is looked at in every round.
const liveFor = 24 * time.Hour

// History is a history folder of Claude Code. It has a folder per working folder, with a file
// <session>.jsonl per session, and next to it the files of the session's subagents,
// <session>/subagents/**/agent-<id>.jsonl, each with an agent-<id>.meta.json.
type History struct {
	folder string

	mu sync.Mutex
	// last is what the last look found in each folder, by its path.
	last map[string]listing
	// counted is the same for Count.
	counted map[string]listing
}

// listing is what is in one folder.
type listing struct {
	modTime time.Time
	folders []string
	files   []agentlog.File
}

// meta is the content of a .meta.json. Old versions wrote none.
type meta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	ToolUseID   string `json:"toolUseId"`
}

var _ agentlog.History = (*History)(nil)

// NewHistory returns the history in this folder.
func NewHistory(folder string) *History {
	return &History{folder: folder}
}

// DefaultFolder returns where Claude Code keeps its history on this machine.
func DefaultFolder() (string, error) {
	if config := os.Getenv("CLAUDE_CONFIG_DIR"); config != "" {
		return filepath.Join(config, "projects"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the history of Claude Code: %w", err)
	}
	return filepath.Join(home, ".claude", "projects"), nil
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.ClaudeCode }

// Folder implements agentlog.History.
func (h *History) Folder() string { return h.folder }

// checkedVersions are the versions whose real files the reader was compared with.
var checkedVersions []string

// Checked implements agentlog.History.
func (h *History) Checked(version string) bool { return slices.Contains(checkedVersions, version) }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return readerVersion*1000 + shell.CheckVersion }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, state string, stored agentlog.Stored) (agentlog.Reader, error) {
	return newReader(source, state, stored)
}

// Files implements agentlog.History. A folder that does not exist has no files.
func (h *History) Files(all bool) ([]agentlog.File, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &look{all: all, last: h.last}
	h.last = look.files(h.folder)
	return look.found, errors.Join(look.failed...)
}

// Count implements agentlog.History.
func (h *History) Count() (files int, bytes int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &look{last: h.counted, onlyCount: true}
	h.counted = look.files(h.folder)
	for i := range look.found {
		bytes += look.found[i].Size
	}
	return len(look.found), bytes
}

// files finds the files of all sessions in the history folder root, and returns what is in
// each folder, for the next look.
func (l *look) files(root string) map[string]listing {
	l.root, l.now = root, make(map[string]listing, len(l.last))
	for _, project := range l.folder(nil, noSource) {
		sessions := l.folder([]string{project}, func(name string) (agentlog.Source, bool) {
			session, ok := strings.CutSuffix(name, ".jsonl")
			key := keyOf(project, name)
			return agentlog.Source{Agent: agentlog.ClaudeCode, SessionID: session, Key: key, MainKey: key}, ok
		})
		for _, session := range sessions {
			l.subagents([]string{project, session, "subagents"}, agentlog.Source{
				Agent: agentlog.ClaudeCode, SessionID: session, MainKey: keyOf(project, session+".jsonl"),
			})
		}
	}
	return l.now
}

func noSource(string) (agentlog.Source, bool) { return agentlog.Source{}, false }

// look is one look at the history. It takes over what the last one found where nothing can
// have changed.
type look struct {
	root      string
	all       bool
	last, now map[string]listing
	// onlyCount leaves the files closed. The sources have no Subagent then.
	onlyCount bool
	found     []agentlog.File
	// failed has what could not be read. The rest of the history does not depend on it.
	failed []error
}

// subagents finds the files of the subagents of a session in the folder at place, and in
// those below it.
func (l *look) subagents(place []string, session agentlog.Source) {
	folders := l.folder(place, func(name string) (agentlog.Source, bool) {
		id, isAgent := strings.CutPrefix(name, "agent-")
		id, isFile := strings.CutSuffix(id, ".jsonl")
		if !isAgent || !isFile {
			return agentlog.Source{}, false
		}
		if l.onlyCount {
			return session, true
		}
		about := l.meta(append(slices.Clone(place), "agent-"+id+".meta.json"))
		source := session
		source.Key = keyOf(append(slices.Clone(place), name)...)
		source.Subagent = &agentlog.Subagent{ID: id, Name: about.AgentType, Task: about.Description, StartedBy: about.ToolUseID}
		return source, true
	})
	for _, folder := range folders {
		l.subagents(append(slices.Clone(place), folder), session)
	}
}

// folder finds the files in the folder at place that sourceOf knows by their name, and
// returns the folders in it. A new file changes the time of its folder, so an unchanged
// folder is not listed again, and only its live files are looked at.
func (l *look) folder(place []string, sourceOf func(name string) (agentlog.Source, bool)) []string {
	path := l.path(place)
	info, err := os.Stat(path)
	if err != nil {
		l.fail(err)
		return nil
	}
	if !info.IsDir() {
		return nil
	}
	now, ok := l.last[path]
	if !l.all && ok && now.modTime.Equal(info.ModTime()) {
		now.files = slices.Clone(now.files)
		for i := range now.files {
			if file := &now.files[i]; time.Since(file.ModTime) < liveFor {
				l.stat(file)
			}
		}
	} else {
		entries, err := os.ReadDir(path)
		if err != nil {
			l.fail(err)
			return nil
		}
		now = listing{modTime: info.ModTime()}
		for _, entry := range entries {
			source, ok := sourceOf(entry.Name())
			if !ok {
				if !entry.Type().IsRegular() {
					now.folders = append(now.folders, entry.Name())
				}
				continue
			}
			file := agentlog.File{Source: source, Path: filepath.Join(path, entry.Name())}
			if l.stat(&file) {
				now.files = append(now.files, file)
			}
		}
	}
	l.now[path] = now
	l.found = append(l.found, now.files...)
	return now.folders
}

func (l *look) path(place []string) string {
	return filepath.Join(append([]string{l.root}, place...)...)
}

// stat notes the size and the time of a file. It reports false when there is no such file.
func (l *look) stat(file *agentlog.File) bool {
	info, err := os.Stat(file.Path)
	if err != nil {
		l.fail(err)
		return false
	}
	file.Size, file.ModTime = info.Size(), info.ModTime()
	return info.Mode().IsRegular()
}

// meta reads a .meta.json. One that is not valid says nothing.
func (l *look) meta(place []string) (about meta) {
	data, err := os.ReadFile(l.path(place))
	if err != nil {
		l.fail(err)
		return meta{}
	}
	_ = json.Unmarshal(data, &about)
	return about
}

// fail notes an error, but not that of a file that is not there: the agent deletes old ones.
func (l *look) fail(err error) {
	if !isGone(err) {
		l.failed = append(l.failed, err)
	}
}

func isGone(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) }

// keyOf names a file by its place below the history folder, which holds private names.
func keyOf(place ...string) string {
	sum := sha256.Sum256([]byte(string(agentlog.ClaudeCode) + "/" + strings.Join(place, "/")))
	return hex.EncodeToString(sum[:16])
}
