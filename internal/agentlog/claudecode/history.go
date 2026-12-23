package claudecode

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// readerVersion is the version of the Reader. A change of what it finds in the same file
// needs a new one, and then every file is read again. So does a new shell.CheckVersion.
const readerVersion = 11

// History is a history folder of Claude Code. It has a folder per working folder, with a file
// <session>.jsonl per session, and next to it the files of the session's subagents,
// <session>/subagents/**/agent-<id>.jsonl, each with an agent-<id>.meta.json.
type History struct {
	folder string

	mu sync.Mutex
	// last is what the last look of Files found, and counted that of Count.
	last, counted folder.Seen
}

// meta is the content of a .meta.json. Old versions wrote none.
type meta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	ToolUseID   string `json:"toolUseId"`
}

var _ agentlog.History = (*History)(nil)

// NewHistory returns the history in this folder.
func NewHistory(root string) *History {
	return &History{folder: root}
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

// checkedVersions are the versions whose real files the reader was compared with. 2.1.278, 2.1.283 and
// 2.1.292 are not here, though the reader shows what their files say: most answers of subagents have no
// stop_reason there and only the output count from their start, so the output is too low.
var checkedVersions = []string{
	"2.1.209", "2.1.229", "2.1.246", "2.1.280", "2.1.281", "2.1.282", "2.1.302",
	"2.1.332", "2.1.341", "2.1.347", "2.1.350", "2.1.354", "2.1.355",
}

// maxWhere is how much of a file Where reads. The first records can be without a folder, such as
// the title.
const maxWhere = 4 << 20

// Where implements agentlog.History.
func (h *History) Where(file *agentlog.File) (string, error) {
	f, err := os.Open(file.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	lines := bufio.NewReader(io.LimitReader(f, maxWhere))
	for {
		line, err := lines.ReadBytes('\n')
		var record struct {
			Cwd        string    `json:"cwd"`
			ForkedFrom *struct{} `json:"forkedFrom"`
		}
		if json.Unmarshal(line, &record) == nil && record.Cwd != "" && record.ForkedFrom == nil {
			return record.Cwd, nil
		}
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
	}
}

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
	look := &look{Look: folder.Look{Root: h.folder, All: all, Last: h.last}}
	look.files()
	h.last = look.Now
	return look.Found, look.Err()
}

// Count implements agentlog.History.
func (h *History) Count() (files int, bytes int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	look := &look{Look: folder.Look{Root: h.folder, Last: h.counted}, onlyCount: true}
	look.files()
	h.counted = look.Now
	for i := range look.Found {
		bytes += look.Found[i].Size
	}
	return len(look.Found), bytes
}

// look is one look at the history.
type look struct {
	folder.Look
	// onlyCount leaves the files closed. The sources have no Subagent then.
	onlyCount bool
}

// files finds the files of all sessions.
func (l *look) files() {
	for _, project := range l.In(nil, noSource) {
		sessions := l.In([]string{project}, func(name string) (agentlog.Source, bool) {
			session, ok := strings.CutSuffix(name, ".jsonl")
			key := keyOf(project, name)
			return agentlog.Source{Agent: agentlog.ClaudeCode, SessionID: session, Key: key, MainKey: key}, ok
		})
		for _, session := range sessions {
			l.subagents([]string{project, session, "subagents"}, &agentlog.Source{
				Agent: agentlog.ClaudeCode, SessionID: session, MainKey: keyOf(project, session+".jsonl"),
			})
		}
	}
}

func noSource(string) (agentlog.Source, bool) { return agentlog.Source{}, false }

// subagents finds the files of the subagents of a session in the folder at place, and in
// those below it.
func (l *look) subagents(place []string, session *agentlog.Source) {
	folders := l.In(place, func(name string) (agentlog.Source, bool) {
		id, isAgent := strings.CutPrefix(name, "agent-")
		id, isFile := strings.CutSuffix(id, ".jsonl")
		if !isAgent || !isFile {
			return agentlog.Source{}, false
		}
		if l.onlyCount {
			return *session, true
		}
		about := l.meta(append(slices.Clone(place), "agent-"+id+".meta.json"))
		source := *session
		source.Key = keyOf(append(slices.Clone(place), name)...)
		source.Subagent = &agentlog.Subagent{ID: id, Name: about.AgentType, Task: about.Description, StartedBy: about.ToolUseID}
		return source, true
	})
	for _, folder := range folders {
		l.subagents(append(slices.Clone(place), folder), session)
	}
}

// meta reads a .meta.json. One that is not valid says nothing.
func (l *look) meta(place []string) (about meta) {
	data, err := os.ReadFile(l.Path(place...))
	if err != nil {
		l.Fail(err)
		return meta{}
	}
	_ = json.Unmarshal(data, &about)
	return about
}

// keyOf names a file by its place below the history folder, which holds private names.
func keyOf(place ...string) string {
	sum := sha256.Sum256([]byte(string(agentlog.ClaudeCode) + "/" + strings.Join(place, "/")))
	return hex.EncodeToString(sum[:16])
}
