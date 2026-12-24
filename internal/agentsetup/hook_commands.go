package agentsetup

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	home := cmp.Or(places.Home, filepath.Dir(places.ClaudeFolder))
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
	plugins, installed := map[string]bool{}, installedIn(places)
	for _, file := range files {
		var settings struct {
			Hooks                  map[string]json.RawMessage
			EnabledPlugins         map[string]any
			ExtraKnownMarketplaces map[string]struct{ Source marketSource }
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
		for market, declared := range settings.ExtraKnownMarketplaces { // Claude Code installs from these too.
			if _, isKnown := installed.markets[market]; !isKnown && !declared.Source.isGone(home) {
				installed.markets[market] = declared.Source.path(home)
			}
		}
		for key, on := range settings.EnabledPlugins {
			plugins[key] = plugins[key] || on != false
		}
	}
	for _, key := range sortedKeys(plugins) {
		if !plugins[key] {
			continue
		}
		folders, isKnown := installed.folders(key)
		areAll = areAll && isKnown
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

// marketSource is where the settings say that a marketplace is.
type marketSource struct{ Source, Path string }

// path is the folder or the file of a marketplace on this computer. It is "" for another one, and for a path that depends
// on the folder in which Claude Code starts.
func (m *marketSource) path(home string) string {
	path := m.Path
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(home, rest)
	}
	if m.Source != "directory" && m.Source != "file" || !filepath.IsAbs(path) {
		return ""
	}
	return path
}

// isGone reports whether the marketplace was on this computer and is not there any more. Claude Code 2.1.358 then runs
// nothing from it, not even from a copy in its cache.
func (m *marketSource) isGone(home string) bool {
	path := m.path(home)
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// installedPlugins is what Claude Code has of the plugins that the settings switch on.
type installedPlugins struct {
	folder  string
	entries map[string]json.RawMessage
	markets map[string]string
	// isWhole is false when one of its lists can't be read.
	isWhole bool
}

func installedIn(places *Places) *installedPlugins {
	p := &installedPlugins{folder: filepath.Join(places.ClaudeFolder, "plugins")}
	var list struct{ Plugins map[string]json.RawMessage }
	isListed := json.Unmarshal(textAt(filepath.Join(p.folder, "installed_plugins.json")), &list) == nil
	markets, areAll := marketsIn(p.folder)
	p.entries, p.markets, p.isWhole = list.Plugins, markets, isListed && areAll
	return p
}

// notMarkets are what can stand for the marketplace of a plugin that comes from elsewhere.
var notMarkets = []string{"builtin", "inline", "skills-dir"}

// folders are the places from which a plugin can run. isKnown is false when it can have hooks that are not there.
//
// A plugin that the settings switch on runs without an entry too when its marketplace is known: Claude Code 2.1.358 then
// installs it. Without both it does not run, as after its marketplace was removed.
func (p *installedPlugins) folders(key string) (folders []string, isKnown bool) {
	if !p.isWhole {
		return nil, false
	}
	name, market, _ := strings.Cut(key, "@")
	place, isMarket := p.markets[market]
	entry, isInstalled := p.entries[key]
	if !isMarket {
		_, err := os.Lstat(filepath.Join(p.folder, "marketplaces", market))
		isMarket = !errors.Is(err, fs.ErrNotExist)
	}
	if !isInstalled && !isMarket {
		return nil, !slices.Contains(notMarkets, market)
	}
	offer, source, isRead := offerOf(name, cmp.Or(place, filepath.Join(p.folder, "marketplaces", market)))
	if !isInstalled && isRead && offer == nil { // Claude Code can't install it, and runs no older copy.
		return nil, true
	}
	isKnown = offer["hooks"] == nil
	if isInstalled {
		folders = installPaths(entry)
	}
	if source != "" { // From a folder of the user, Claude Code runs it there and not in the copy.
		folders = append(folders, source)
	}
	isThere := func(folder string) bool {
		info, err := os.Stat(folder)
		return err == nil && info.IsDir()
	}
	return folders, isKnown && len(folders) > 0 && !slices.ContainsFunc(folders, func(folder string) bool { return !isThere(folder) })
}

// isForShell reports whether a matcher, which can be a pattern, picks the tool for shell commands.
func isForShell(matcher string) bool {
	if matcher == "" || matcher == "*" || strings.Contains(matcher, "Bash") {
		return true
	}
	pattern, err := regexp.Compile("^(?:" + matcher + ")$")
	return err == nil && pattern.MatchString("Bash")
}
