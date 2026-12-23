// Package grok reads the sessions of Grok Build, the coding agent of xAI for the terminal.
//
// A session is a folder. Its file updates.jsonl has everything that Grok showed, and summary.json says what
// the session is. A subagent has a session of its own, and only the folder of its parent says so.
//
// The folder above the sessions has sign-ins, which this package never opens.
package grok

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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
	updatesFile   = "updates.jsonl"
	summaryFile   = "summary.json"
	serversFile   = "announcement_state.json"
	subagentsName = "subagents"
	metaFile      = "meta.json"
)

// History is the folder with the sessions of Grok.
type History struct {
	whole.Tree
	// children has what the folder of a parent says about each subagent, by the path of the file. The
	// lock of the Tree is held when find uses it.
	children map[string]child

	mu sync.Mutex
	// paths has the file of each session. A subagent can work in another folder than its parent.
	paths map[string]string
}

var (
	_ agentlog.History = (*History)(nil)
	_ folder.Opener    = (*History)(nil)
)

// child is a subagent.
type child struct {
	changed time.Time

	Session     string `json:"child_session_id"`
	Parent      string `json:"parent_session_id"`
	Type        string `json:"subagent_type"`
	Description string `json:"description"`
}

// NewHistory returns the history in a folder of sessions.
func NewHistory(root string) *History {
	h := &History{children: map[string]child{}}
	h.Root, h.Find = root, h.find
	return h
}

// DefaultFolder returns where Grok keeps its sessions on this machine.
func DefaultFolder() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the history of Grok: %w", err)
	}
	return filepath.Join(cmp.Or(os.Getenv("GROK_HOME"), filepath.Join(home, ".grok")), "sessions"), nil
}

func (h *History) find(look *folder.Look) []agentlog.File {
	named := func(names ...string) func(string) (agentlog.Source, bool) {
		return func(name string) (agentlog.Source, bool) {
			for _, known := range names {
				if name == known {
					return agentlog.Source{}, true
				}
			}
			return agentlog.Source{}, false
		}
	}
	var sessions []agentlog.File
	children := map[string]child{} // By the id of their session.
	for _, project := range look.In(nil, named()) {
		for _, id := range look.In([]string{project}, named()) {
			before := len(look.Found)
			folders := look.In([]string{project, id}, named(updatesFile, summaryFile))
			session := agentlog.File{Source: agentlog.Source{SessionID: id}}
			for i := range look.Found[before:] {
				file := &look.Found[before+i]
				if filepath.Base(file.Path) == updatesFile {
					session.Path = file.Path
				}
				session.Size += file.Size
				if file.ModTime.After(session.ModTime) {
					session.ModTime = file.ModTime
				}
			}
			for _, name := range folders {
				if name == subagentsName {
					h.findChildren(look, project, id, named(metaFile), children)
				}
			}
			if session.Path != "" {
				sessions = append(sessions, session)
			}
		}
	}
	sessions = whole.Newest(sessions)
	paths := make(map[string]string, len(sessions))
	for i := range sessions {
		paths[sessions[i].Source.SessionID] = sessions[i].Path
	}
	h.mu.Lock()
	h.paths = paths
	h.mu.Unlock()
	parents := make(map[string]string, len(children))
	for id := range children {
		parents[id] = children[id].Parent
	}
	for i := range sessions {
		id := sessions[i].Source.SessionID
		sessions[i].Source = whole.SourceOf(agentlog.Grok, id, parents)
		if subagent := sessions[i].Source.Subagent; subagent != nil {
			subagent.Name, subagent.Task = children[id].Type, children[id].Description
		}
	}
	return sessions
}

func (h *History) findChildren(look *folder.Look, project, parent string, isMeta func(string) (agentlog.Source, bool), children map[string]child) {
	for _, id := range look.In([]string{project, parent, subagentsName}, isMeta) {
		before := len(look.Found)
		look.In([]string{project, parent, subagentsName, id}, isMeta)
		for i := range look.Found[before:] {
			file := &look.Found[before+i]
			known, ok := h.children[file.Path]
			if !ok || !known.changed.Equal(file.ModTime) {
				known = child{changed: file.ModTime}
				if err := readJSON(file.Path, &known); err != nil {
					look.Fail(err)
				}
				h.children[file.Path] = known
			}
			known.Session, known.Parent = cmp.Or(known.Session, id), cmp.Or(known.Parent, parent)
			children[known.Session] = known
		}
	}
}

// readJSON reads a small file. One that is not there or that is broken says nothing.
func readJSON(name string, to any) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	_ = json.Unmarshal(data, to) // Another version has it in another way.
	return nil
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.Grok }

// Checked implements agentlog.History. The files do not say which version wrote them.
func (h *History) Checked(string) bool { return false }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return whole.Version(readerVersion) }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, _ string, _ agentlog.Stored) (agentlog.Reader, error) {
	return whole.NewReader(source), nil
}

// summary is what Grok says about a session.
type summary struct {
	Info struct {
		Cwd string `json:"cwd"`
	} `json:"info"`
	GeneratedTitle string   `json:"generated_title"`
	SessionSummary string   `json:"session_summary"`
	Model          string   `json:"current_model_id"`
	Branch         string   `json:"head_branch"`
	Remotes        []string `json:"git_remotes"`
}

func summaryOf(path string) (s summary) {
	_ = readJSON(filepath.Join(filepath.Dir(path), summaryFile), &s) // The session is worth reading without it.
	if s.Info.Cwd == "" {
		if name, err := url.PathUnescape(filepath.Base(filepath.Dir(filepath.Dir(path)))); err == nil && filepath.IsAbs(name) {
			s.Info.Cwd = name
		}
	}
	return s
}

// Where implements agentlog.History.
func (h *History) Where(file *agentlog.File) (string, error) {
	return summaryOf(file.Path).Info.Cwd, nil
}

// Open implements folder.Opener.
func (h *History) Open(path string) (folder.File, error) {
	h.mu.Lock()
	paths := h.paths
	h.mu.Unlock()
	session, err := read(path, paths)
	if err != nil {
		return nil, err
	}
	return h.Packed(path, session)
}
