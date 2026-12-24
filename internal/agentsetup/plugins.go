package agentsetup

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Plugin is a plugin that the user installed in Claude Code. The skills that come with the Claude app
// look like those of a plugin, but the user did not install it and cannot switch it off.
type Plugin struct {
	// Key is the name with the marketplace, as the settings have it, and Name is what its skills begin with.
	Key, Name string
	// IsOff is true when the settings of the user switch it off.
	IsOff bool
	// Off is what switches it off. It is nil when the settings of a project switch it on.
	Off *Edit
	// WorksUnseen is true when it has a part that works without a use that a history shows, such as a
	// hook, when another plugin needs it, or when nobody knows what it has.
	WorksUnseen bool
	// Commands has the names of its commands, with "" for those in other places than the usual one.
	Commands []string

	// parts has the names of its skills, commands and agents without that of the plugin.
	parts map[string]bool
}

// Has reports whether this name in a history is one of the plugin. A history can have a command or a
// skill without the name of the plugin.
func (p *Plugin) Has(kind agentlog.ExtensionKind, name string) bool {
	return IsOfPlugin(p.Name, kind, name) || kind == agentlog.Skill && (p.parts[name] || strings.HasPrefix(name, "mcp__"+serversOf(p.Name)))
}

// IsOfPlugin reports whether a skill or a server in a history has the name of this plugin.
func IsOfPlugin(plugin string, kind agentlog.ExtensionKind, name string) bool {
	if kind == agentlog.MCPServer {
		return strings.HasPrefix(name, serversOf(plugin))
	}
	return strings.HasPrefix(name, plugin+":")
}

// serversOf is the start of the names of all servers of a plugin.
func serversOf(plugin string) string { return "plugin_" + ToolName(plugin) + "_" }

// unseen are the files and folders of a plugin with something that works without a use that a history
// shows: a program in bin is a command like any other, and an agent can be the main one of a session, which
// the reader does not note.
var unseen = []string{"agents", "hooks", "bin", ".lsp.json", "output-styles", "monitors", "themes", "workflows", "settings.json"}

// seenKeys are the entries of a manifest that say who made the plugin, or name parts whose use a
// history shows. Any other one can be something that works unseen.
var seenKeys = []string{
	"$schema", "author", "category", "commands", "defaultEnabled", "dependencies", "description", "displayName", "homepage",
	"keywords", "license", "mcpServers", "name", "repository", "skills", "source", "strict", "tags", "userConfig", "version",
}

type pluginManifest map[string]json.RawMessage

func (m pluginManifest) name() (name string) {
	_ = json.Unmarshal(m["name"], &name)
	return name
}

func (m pluginManifest) worksUnseen() bool {
	for key, value := range m {
		if !slices.Contains(seenKeys, key) && !slices.Contains([]string{"", "null", "{}", "[]", "false"}, string(bytes.TrimSpace(value))) {
			return true
		}
	}
	return false
}

// needs returns the names of the plugins without which this one does not work.
func (m pluginManifest) needs() (names []string) {
	var all []json.RawMessage
	_ = json.Unmarshal(m["dependencies"], &all)
	for _, one := range all {
		var name string
		var long struct{ Name string }
		if json.Unmarshal(one, &name) != nil {
			_ = json.Unmarshal(one, &long)
			name = long.Name
		}
		name, _, _ = strings.Cut(name, "@")
		names = append(names, name)
	}
	return names
}

// marketsIn returns the places of the marketplaces that Claude Code knows. areAll is false when a list can't be read.
func marketsIn(folder string) (places map[string]string, areAll bool) {
	places, areAll = map[string]string{}, true
	for _, name := range []string{"known_marketplaces.json", "known_marketplaces_claudeai.json"} {
		path := filepath.Join(folder, name)
		var markets map[string]struct{ InstallLocation string }
		if err := json.Unmarshal(textAt(path), &markets); err != nil {
			_, err := os.Lstat(path)
			areAll = areAll && errors.Is(err, fs.ErrNotExist)
		}
		for name, market := range markets {
			places[name] = market.InstallLocation
		}
	}
	return places, areAll
}

// installPaths are the folders in an entry of installed_plugins.json.
func installPaths(entry json.RawMessage) (paths []string) {
	type place struct{ InstallPath string }
	var places []place
	if json.Unmarshal(entry, &places) != nil { // The older form has only one.
		var one place
		_ = json.Unmarshal(entry, &one)
		places = []place{one}
	}
	for _, at := range places {
		paths = append(paths, at.InstallPath)
	}
	return paths
}

// plugins reads the list that Claude Code keeps of the installed plugins, and their folders.
func (r *reader) plugins(userFile string, user *claudeSettings, projects []string) {
	folder := filepath.Join(r.places.ClaudeFolder, "plugins")
	var installed struct{ Plugins map[string]json.RawMessage }
	if json.Unmarshal(textAt(filepath.Join(folder, "installed_plugins.json")), &installed) != nil {
		return
	}
	markets, _ := marketsIn(folder)              // Without a list, each is in its usual folder.
	stronger := []string{r.places.ClaudeManaged} // The settings that win against those of the user.
	for _, project := range projects {
		stronger = append(stronger, filepath.Join(project, ".claude", "settings.json"), filepath.Join(project, ".claude", "settings.local.json"))
	}
	isOn := map[string]bool{}
	for _, file := range stronger {
		for key, on := range settingsAt(file).EnabledPlugins {
			isOn[key] = isOn[key] || on != false
		}
	}
	needed := map[string]bool{}
	for _, key := range sortedKeys(installed.Plugins) {
		places := installPaths(installed.Plugins[key])
		name, market, _ := strings.Cut(key, "@")
		plugin := Plugin{Key: key, Name: name, parts: map[string]bool{}, WorksUnseen: len(places) == 0}
		// The marketplace can say what a plugin has, in place of the plugin.
		offer, source, _ := offerOf(name, cmp.Or(markets[market], filepath.Join(folder, "marketplaces", market)))
		about := []pluginManifest{offer}
		if offer == nil {
			plugin.WorksUnseen = true // Nobody knows all that it has.
		}
		for _, at := range places {
			about = append(about, plugin.read(at))
		}
		if source != "" { // From a folder of the user, Claude Code reads it there and not in the copy.
			about = append(about, plugin.read(source))
		}
		on, isSaid := user.EnabledPlugins[key]
		plugin.IsOff = isSaid && on == false && !isOn[key]
		if on == true && !isOn[key] {
			plugin.Off = &Edit{Form: SetMember, File: userFile, Path: []string{"enabledPlugins", key}, Value: false}
		}
		for _, manifest := range about {
			if manifest["commands"] != nil {
				plugin.Commands = append(plugin.Commands, "") // Its commands are in other files too.
			}
			plugin.WorksUnseen = plugin.WorksUnseen || manifest.worksUnseen()
			for _, other := range manifest.needs() {
				needed[other] = true // Also when that one is off: a project can switch it on.
			}
		}
		r.Plugins = append(r.Plugins, plugin)
	}
	for i := range r.Plugins {
		if name, _, _ := strings.Cut(r.Plugins[i].Key, "@"); needed[name] || needed[r.Plugins[i].Name] {
			r.Plugins[i].WorksUnseen = true // Another one does not load without it.
		}
	}
}

// offerOf returns what a marketplace says about a plugin, or nil, and the folder in the marketplace that
// has the plugin, or "" when it comes from another place. The place can be its folder or its file.
// isRead is false when there is no list that can be read.
func offerOf(name, place string) (offer pluginManifest, source string, isRead bool) {
	var offers struct {
		Metadata struct{ PluginRoot string }
		Plugins  []pluginManifest
	}
	text := textAt(filepath.Join(place, ".claude-plugin", "marketplace.json"))
	if text == nil {
		text = textAt(place)
		place = strings.TrimSuffix(filepath.Dir(place), string(filepath.Separator)+".claude-plugin")
	}
	isRead = json.Unmarshal(text, &offers) == nil
	i := slices.IndexFunc(offers.Plugins, func(m pluginManifest) bool { return m.name() == name })
	if i < 0 {
		return nil, "", isRead
	}
	offer = offers.Plugins[i]
	if json.Unmarshal(offer["source"], &source) != nil || source == "" {
		return offer, "", isRead
	}
	if !strings.HasPrefix(source, ".") {
		source = filepath.Join(offers.Metadata.PluginRoot, source)
	}
	return offer, filepath.Join(place, source), isRead
}

// read adds what is in one folder of the plugin, and returns its manifest, or nil.
func (p *Plugin) read(folder string) (manifest pluginManifest) {
	if info, err := os.Stat(folder); folder == "" || err != nil || !info.IsDir() {
		p.WorksUnseen = true
		return nil
	}
	_ = json.Unmarshal(textAt(filepath.Join(folder, ".claude-plugin", "plugin.json")), &manifest) // A plugin needs none.
	p.Name = cmp.Or(manifest.name(), p.Name)
	for _, name := range unseen {
		if _, err := os.Lstat(filepath.Join(folder, name)); err == nil {
			p.WorksUnseen = true
		}
	}
	for _, skill := range skillsIn(filepath.Join(folder, "skills")) {
		p.parts[skill.name], p.parts[skill.folder] = true, true
	}
	commands := filepath.Join(folder, "commands")
	_ = filepath.WalkDir(commands, func(path string, _ fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".md") {
			name := commandName(commands, path)
			p.parts[name] = true
			p.Commands = append(p.Commands, name)
		}
		return nil // Most plugins have no commands.
	})
	return manifest
}

// PluginOf returns the one plugin with this name of a skill or a server. It returns nil when there is
// none, when it can be of two, and for what comes with the Claude app.
func (s *Setup) PluginOf(kind agentlog.ExtensionKind, name string) (found *Plugin) {
	for i := range s.Plugins {
		plugin := &s.Plugins[i]
		if !IsOfPlugin(plugin.Name, kind, name) {
			continue
		}
		if found != nil {
			return nil
		}
		found = plugin
	}
	return found
}
