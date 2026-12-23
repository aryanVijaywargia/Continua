// Package pi reads the sessions of Pi, a coding agent for the terminal.
//
// A session is a file with a JSON object in each line. The lines are a tree: the user can go back to an
// earlier one and go on from there, and what came after it stays in the file. All of it happened, so the
// reader takes the lines in their order.
package pi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// readerVersion is the version of what this package finds in a session. A change needs a new one, and
// then every session is read again.
const readerVersion = 1

// History is the folder with the sessions of Pi.
type History struct{ whole.Tree }

var (
	_ agentlog.History = (*History)(nil)
	_ folder.Opener    = (*History)(nil)
)

// NewHistory returns the history in a folder of sessions.
func NewHistory(root string) *History {
	return &History{whole.Tree{Root: root, Find: find}}
}

// DefaultFolder returns where Pi keeps its sessions on this machine.
func DefaultFolder() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the history of Pi: %w", err)
	}
	inHome := func(folder string) string {
		if rest, ok := strings.CutPrefix(folder, "~"); ok {
			return filepath.Join(home, rest)
		}
		return folder
	}
	if sessions := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); sessions != "" {
		return inHome(sessions), nil
	}
	if agent := os.Getenv("PI_CODING_AGENT_DIR"); agent != "" {
		return filepath.Join(inHome(agent), "sessions"), nil
	}
	return filepath.Join(home, ".pi", "agent", "sessions"), nil
}

// find finds the sessions: each project has a folder, and a folder that the user chose has the files itself.
func find(look *folder.Look) []agentlog.File {
	for _, project := range look.In(nil, sourceIn("")) {
		look.In([]string{project}, sourceIn(project))
	}
	return look.Found
}

func sourceIn(project string) func(name string) (agentlog.Source, bool) {
	return func(name string) (agentlog.Source, bool) {
		id, ok := strings.CutSuffix(name, ".jsonl")
		if !ok {
			return agentlog.Source{}, false
		}
		key := whole.Key(agentlog.Pi, project+"/"+name)
		return agentlog.Source{Agent: agentlog.Pi, SessionID: id[strings.LastIndex(id, "_")+1:], Key: key, MainKey: key}, true
	}
}

// Agent implements agentlog.History.
func (h *History) Agent() agentlog.Agent { return agentlog.Pi }

// Checked implements agentlog.History. The files do not say which version wrote them.
func (h *History) Checked(string) bool { return false }

// ReaderVersion implements agentlog.History.
func (h *History) ReaderVersion() int { return whole.Version(readerVersion) }

// NewReader implements agentlog.History.
func (h *History) NewReader(source *agentlog.Source, _ string, _ agentlog.Stored) (agentlog.Reader, error) {
	return whole.NewReader(source), nil
}

// Where implements agentlog.History. The first line has the folder.
func (h *History) Where(file *agentlog.File) (string, error) {
	data, err := os.Open(file.Path)
	if err != nil {
		return "", err
	}
	defer data.Close()
	var first entry
	if err := json.NewDecoder(data).Decode(&first); err != nil {
		return "", nil //nolint:nilerr // Pi has not written the line yet, or it is broken.
	}
	return first.Cwd, nil
}

// Open implements folder.Opener.
func (h *History) Open(path string) (folder.File, error) {
	session, err := read(path)
	if err != nil {
		return nil, err
	}
	return h.Packed(path, session)
}
