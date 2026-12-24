package agentsetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// hookGroups are the entries of one event in the settings, or in the hooks of a plugin.
type hookGroups []struct {
	Matcher string
	Hooks   []struct {
		Type, Command string
		Args          []string
	}
}

// ShellHooks returns the commands of the hooks that Claude Code runs before a shell command, from the settings of the
// organization, of the user and of the project, which can be "", and from the plugins. areAll is false when there can be
// a hook that is not in the list, such as one that asks a model.
func ShellHooks(places *Places, project string) (commands []string, areAll bool) {
	files := []string{places.ClaudeManaged, filepath.Join(places.ClaudeFolder, "settings.json")}
	if project != "" {
		files = append(files, filepath.Join(project, ".claude", "settings.json"), filepath.Join(project, ".claude", "settings.local.json"))
	}
	areAll = true
	add := func(groups hookGroups, folder string) {
		for _, group := range groups {
			for _, hook := range group.Hooks {
				if !isForShell(group.Matcher) {
					continue
				}
				if hook.Command == "" || hook.Type != "command" && hook.Type != "" {
					areAll = false
					continue
				}
				commands = append(commands, strings.ReplaceAll(strings.Join(append([]string{hook.Command}, hook.Args...), " "), "${CLAUDE_PLUGIN_ROOT}", folder))
			}
		}
	}
	plugins := map[string]bool{}
	for _, file := range files {
		var settings struct {
			Hooks          map[string]json.RawMessage
			EnabledPlugins map[string]any
		}
		text := textAt(file)
		if text != nil && json.Unmarshal(text, &settings) != nil {
			areAll = false
			continue
		}
		var groups hookGroups
		if events := settings.Hooks["PreToolUse"]; events != nil && json.Unmarshal(events, &groups) != nil {
			areAll = false
		}
		add(groups, "")
		for key, on := range settings.EnabledPlugins {
			plugins[key] = plugins[key] || on != false
		}
	}
	for _, key := range sortedKeys(plugins) {
		if !plugins[key] {
			continue
		}
		folders := pluginFolders(places, key)
		areAll = areAll && len(folders) > 0
		for _, folder := range folders {
			var manifest pluginManifest
			_ = json.Unmarshal(textAt(filepath.Join(folder, ".claude-plugin", "plugin.json")), &manifest) // A plugin needs none.
			if manifest["hooks"] != nil {
				areAll = false // They can be in any file.
			}
			var file struct {
				Hooks struct{ PreToolUse hookGroups }
			}
			if text := textAt(filepath.Join(folder, "hooks", "hooks.json")); text != nil && json.Unmarshal(text, &file) != nil {
				areAll = false
			}
			add(file.Hooks.PreToolUse, folder)
		}
	}
	return commands, areAll
}

// pluginFolders are the places of an installed plugin, or none when nobody knows them.
func pluginFolders(places *Places, key string) (folders []string) {
	type place struct{ InstallPath string }
	var installed struct{ Plugins map[string]json.RawMessage }
	var all []place
	_ = json.Unmarshal(textAt(filepath.Join(places.ClaudeFolder, "plugins", "installed_plugins.json")), &installed)
	if json.Unmarshal(installed.Plugins[key], &all) != nil { // The older form has only one.
		var one place
		_ = json.Unmarshal(installed.Plugins[key], &one)
		all = []place{one}
	}
	for _, at := range all {
		if info, err := os.Stat(at.InstallPath); err == nil && info.IsDir() {
			folders = append(folders, at.InstallPath)
		}
	}
	return folders
}

// isForShell reports whether a matcher, which can be a pattern, picks the tool for shell commands.
func isForShell(matcher string) bool {
	if matcher == "" || matcher == "*" || strings.Contains(matcher, "Bash") {
		return true
	}
	pattern, err := regexp.Compile("^(?:" + matcher + ")$")
	return err == nil && pattern.MatchString("Bash")
}
