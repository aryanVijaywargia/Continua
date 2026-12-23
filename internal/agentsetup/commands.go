package agentsetup

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// readCommands finds the command files of Claude Code, which it lists for the agent among the skills. They are not in
// Items, because Continua can't switch one off.
func (r *reader) readCommands(projects []string) {
	r.commandsIn("", filepath.Join(r.places.ClaudeFolder, "commands"))
	for _, project := range projects {
		r.commandsIn(project, filepath.Join(project, ".claude", "commands"))
	}
}

func (r *reader) commandsIn(project, folder string) {
	if place, err := filepath.EvalSymlinks(folder); err == nil { // WalkDir looks into no link.
		folder = place
	}
	_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".md" {
			return nil //nolint:nilerr // Most projects have none.
		}
		text := textAt(path)
		if text == nil {
			return nil
		}
		_, skill := readSkill(text) // The name in the text does not count for a command.
		r.Commands = append(r.Commands, Item{
			Agent: agentlog.ClaudeCode, Kind: agentlog.Skill, Name: commandName(folder, path), Project: project, File: path, Skill: &skill,
		})
		return nil
	})
}

// commandName is db:migrate for the file db/migrate.md.
func commandName(folder, path string) string {
	name := strings.TrimPrefix(strings.TrimSuffix(path, ".md"), folder+string(filepath.Separator))
	return strings.ReplaceAll(name, string(filepath.Separator), ":")
}
