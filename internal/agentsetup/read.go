package agentsetup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sync/errgroup"
	"gopkg.in/yaml.v3"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Places is where the agents keep the setup of the user. An agent without a folder has none.
type Places struct {
	// Home is the folder of the user, or "" when it is the one with ClaudeFolder.
	Home string
	// ClaudeFolder is ~/.claude, and ClaudeState the file ~/.claude.json with the MCP servers.
	ClaudeFolder, ClaudeState string
	// ClaudeManaged has the settings of the organization, which win against all others.
	ClaudeManaged string
	// CodexFolder is ~/.codex, and SharedSkills ~/.agents/skills, which Codex reads too.
	CodexFolder, SharedSkills string
	// ClaudeDesktop is the file with the servers of the Claude app. Only ReadServers reads it.
	ClaudeDesktop string
}

// DefaultPlaces returns the places on this machine.
func DefaultPlaces() (Places, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Places{}, fmt.Errorf("find the setup of the agents: %w", err)
	}
	places := Places{
		Home:         home,
		ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json"),
		CodexFolder:  cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex")),
		SharedSkills: filepath.Join(home, ".agents", "skills"),
	}
	if config, err := os.UserConfigDir(); err == nil {
		places.ClaudeDesktop = filepath.Join(config, "Claude", "claude_desktop_config.json")
	}
	switch runtime.GOOS {
	case "darwin":
		places.ClaudeManaged = "/Library/Application Support/ClaudeCode/managed-settings.json"
	case "windows":
		places.ClaudeManaged = `C:\Program Files\ClaudeCode\managed-settings.json`
	default:
		places.ClaudeManaged = "/etc/claude-code/managed-settings.json"
	}
	if config := os.Getenv("CLAUDE_CONFIG_DIR"); config != "" {
		places.ClaudeFolder, places.ClaudeState = config, filepath.Join(config, ".claude.json")
	}
	return places, nil
}

// ByHand is why Continua does not switch something off itself, and what the user can do instead.
type ByHand string

// The reasons.
const (
	// InMCPMenu is for a server that Claude Code keeps in a file that it writes all the time.
	InMCPMenu ByHand = "mcp_menu"
	// InSkillsMenu is for a skill whose folder has another name than the skill.
	InSkillsMenu ByHand = "skills_menu"
	// InTheFile is for a form of the file that Continua does not change, or a change that would
	// switch off something else too.
	InTheFile ByHand = "file"
)

// Item is a skill or an MCP server that one agent has.
type Item struct {
	Agent agentlog.Agent
	Kind  agentlog.ExtensionKind
	Name  string
	// Project is the folder of the project that it belongs to, or "" for one of the whole setup.
	Project string
	// File says where it is set up.
	File string
	// IsOff is true when a setting switches it off already.
	IsOff bool
	// Off is what switches it off. Without one, ByHand says why.
	Off    *Edit
	ByHand ByHand
	// Bytes is about how much of a skill is in the start of each session: its name and description.
	Bytes int
	// Missing is the program of a server, when that is a path at which there is nothing.
	Missing string
	// Skill is only there for a skill.
	Skill *Skill
	// starts is the same for two servers that are the same one.
	starts string
}

// Is is true for the item that a history calls so. In the names of tools, Claude Code writes an
// underscore for each letter that they cannot have, and Codex also for a dash.
func (i *Item) Is(agent agentlog.Agent, kind agentlog.ExtensionKind, name string) bool {
	if i.Agent != agent || i.Kind != kind || kind != agentlog.MCPServer {
		return i.Agent == agent && i.Kind == kind && i.Name == name
	}
	mine, other := ToolName(i.Name), ToolName(name)
	if agent == agentlog.Codex {
		mine, other = strings.ReplaceAll(mine, "-", "_"), strings.ReplaceAll(other, "-", "_")
	}
	return mine == other
}

var notInToolNames = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func ToolName(server string) string { return notInToolNames.ReplaceAllString(server, "_") }

// Setup is all that Read found.
type Setup struct {
	Items   []Item
	Rules   []Rule
	Plugins []Plugin
	// Commands are the command files of Claude Code, in the form of skills. Only ReadSkills finds them.
	Commands []Item

	// offSomewhere has the names of the servers that Claude Code does not load in some project.
	offSomewhere map[string]bool
	loaders      []loaders
}

// Read looks at the setup of the user and of these projects. A file that is not there or that
// cannot be read has nothing in it. The setup is never stored. Others are more projects: only what their
// hooks and subagents load is read, because something of the user can be in use there.
func Read(places *Places, projects []string, others ...string) *Setup {
	return read(places, projects, others, func(r *reader) {
		found := make([]reader, len(projects))
		atOnce(len(projects), func(i int) {
			found[i] = reader{places: r.places, ctx: r.ctx}
			found[i].projectRules(projects[i])
		})
		for i := range found {
			for j := range found[i].Rules {
				// The folder .claude of a project can be a project too, with the same file.
				if rule := &found[i].Rules[j]; !r.hasRule(rule) {
					r.Rules = append(r.Rules, *rule)
				}
			}
		}
	})
}

// atOnce does this for each number below n, several at the same time: most of the time goes by while Git
// looks at one project. When one of them panics, so does atOnce: the server catches only what happens in the
// goroutine of the request.
func atOnce(n int, do func(i int)) {
	var all errgroup.Group
	all.SetLimit(max(4, runtime.GOMAXPROCS(0)))
	for i := range n {
		all.Go(func() (err error) {
			defer func() {
				if cause := recover(); cause != nil {
					err = fmt.Errorf("%v\n%s", cause, debug.Stack())
				}
			}()
			do(i)
			return nil
		})
	}
	if err := all.Wait(); err != nil {
		panic(err)
	}
}

// ReadSkills is Read without the rules, and with what is wrong in the text of each skill.
func ReadSkills(places *Places, projects []string, others ...string) *Setup {
	return read(places, projects, others, func(r *reader) {
		r.checkSkills()
		r.readCommands(projects)
	})
}

// ReadItems is Read without the rules. It does not ask Git, so it is fast.
func ReadItems(places *Places, projects []string, others ...string) *Setup {
	return read(places, projects, others, func(*reader) {})
}

func read(places *Places, projects, others []string, more func(*reader)) *Setup {
	ctx, cancel := context.WithTimeout(context.Background(), gitFor)
	defer cancel()
	r := reader{places: places, ctx: ctx, Setup: Setup{offSomewhere: map[string]bool{}}}
	if places.ClaudeFolder != "" {
		r.claude(projects, others)
		all := slices.Concat(projects, others)
		slices.Sort(all)
		r.readLoaders(slices.Compact(all))
		for i := range r.Plugins {
			plugin := &r.Plugins[i]
			plugin.WorksUnseen = plugin.WorksUnseen || slices.ContainsFunc(r.loaders, func(l loaders) bool { return l.loadsPart(plugin) })
		}
	}
	if places.CodexFolder != "" {
		r.codex(projects)
	}
	more(&r)
	return &r.Setup
}

type reader struct {
	Setup
	places *Places
	// ctx ends the questions to Git.
	ctx context.Context //nolint:containedctx // The reader lives for one call.
}

const maxRead = 64 << 20

// textAt returns the text of a normal file, or nil.
func textAt(path string) []byte {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRead {
		return nil
	}
	file, err := os.Open(path) //nolint:gosec // G304: the path is one of the known files of an agent.
	if err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, maxRead))
	if errors.Join(err, file.Close()) != nil {
		return nil
	}
	return data
}

// claudeSettings is what Continua reads of a settings.json.
type claudeSettings struct {
	SkillOverrides         map[string]string
	DisabledMcpjsonServers []string
	DeniedMcpServers       []struct{ ServerName string }
	// A server of .mcp.json starts only after the user allowed it.
	EnabledMcpjsonServers      []string
	EnableAllProjectMcpServers bool
	// A plugin has true or false here, and can have a list of versions.
	EnabledPlugins map[string]any
}

func (s *claudeSettings) denies(server string) bool {
	return slices.ContainsFunc(s.DeniedMcpServers, func(d struct{ ServerName string }) bool { return d.ServerName == server })
}

func (s *claudeSettings) allows(server string) bool {
	return s.EnableAllProjectMcpServers || slices.Contains(s.EnabledMcpjsonServers, server)
}

func (s *claudeSettings) hides(skill string) bool {
	return s.SkillOverrides[skill] == "off" || s.SkillOverrides[skill] == "user-invocable-only"
}

func settingsAt(path string) (s claudeSettings) {
	if json.Unmarshal(textAt(path), &s) != nil {
		return claudeSettings{}
	}
	return s
}

// claudeServer is an MCP server as a file of Claude Code has it.
type claudeServer struct {
	command string
	starts  string
}

// UnmarshalJSON takes any form, because one odd server must not hide the others.
func (s *claudeServer) UnmarshalJSON(data []byte) error {
	var all map[string]any
	if json.Unmarshal(data, &all) != nil {
		return nil
	}
	s.command, _ = all["command"].(string)
	if all["type"] == "stdio" {
		delete(all, "type")
	}
	s.starts = startsOf(all)
	return nil
}

// startsOf says in one text what a server is, with its arguments and its variables: with another
// account it is another server. The text can have secrets, so it stays in this package.
func startsOf(server map[string]any) string {
	if server["command"] == nil && server["url"] == nil {
		return ""
	}
	text, err := json.Marshal(server)
	if err != nil {
		return ""
	}
	return string(text)
}

// missing returns the program when it is a path at which there is nothing.
func missing(command string) string {
	if !filepath.IsAbs(command) {
		return ""
	}
	if _, err := os.Stat(command); errors.Is(err, fs.ErrNotExist) {
		return command
	}
	return ""
}

func (r *reader) claude(projects, others []string) {
	userFile := filepath.Join(r.places.ClaudeFolder, "settings.json")
	user := settingsAt(userFile)
	var state struct {
		McpServers map[string]claudeServer
		Projects   map[string]struct {
			McpServers            map[string]claudeServer
			DisabledMcpServers    []string
			EnabledMcpjsonServers []string
		}
	}
	_ = json.Unmarshal(textAt(r.places.ClaudeState), &state) // Without a file there is no server.

	// A denied name goes for all servers with it, in each project.
	names := map[string]int{}
	inProjects := make([]map[string]claudeServer, len(projects))
	for i, project := range projects {
		var file struct{ McpServers map[string]claudeServer }
		if json.Unmarshal(textAt(filepath.Join(project, ".mcp.json")), &file) == nil {
			inProjects[i] = file.McpServers
		}
		for name := range file.McpServers {
			names[name]++
		}
	}
	for _, other := range others {
		if slices.Contains(projects, other) {
			continue
		}
		var file struct{ McpServers map[string]json.RawMessage }
		_ = json.Unmarshal(textAt(filepath.Join(other, ".mcp.json")), &file)
		for name := range file.McpServers {
			names[name]++
		}
	}
	for _, project := range state.Projects {
		for name := range project.McpServers {
			names[name]++
		}
		for _, name := range project.DisabledMcpServers {
			r.offSomewhere[name] = true
		}
	}
	add := func(name, project, file string, server *claudeServer) *Item {
		r.Items = append(r.Items, Item{
			Agent: agentlog.ClaudeCode, Kind: agentlog.MCPServer, Name: name, Project: project, File: file,
			IsOff: user.denies(name), Missing: missing(server.command), starts: server.starts,
		})
		return &r.Items[len(r.Items)-1]
	}
	for _, name := range sortedKeys(state.McpServers) {
		server := state.McpServers[name]
		item := add(name, "", r.places.ClaudeState, &server)
		if names[name] > 0 { // A project with its own server of this name does not load this one.
			r.offSomewhere[name] = true
			item.ByHand = InMCPMenu
			continue
		}
		item.Off = &Edit{Form: AddElement, File: userFile, Path: []string{"deniedMcpServers"}, Value: map[string]any{"serverName": name}}
	}
	r.claudeSkills(filepath.Join(r.places.ClaudeFolder, "skills"), "", userFile, &user)
	r.plugins(userFile, &user, projects)
	for i, project := range projects {
		localFile := filepath.Join(project, ".claude", "settings.local.json")
		local, shared := settingsAt(localFile), settingsAt(filepath.Join(project, ".claude", "settings.json"))
		for _, d := range slices.Concat(shared.DeniedMcpServers, local.DeniedMcpServers) {
			r.offSomewhere[d.ServerName] = true
		}
		for _, name := range sortedKeys(state.Projects[project].McpServers) {
			server := state.Projects[project].McpServers[name]
			item := add(name, project, r.places.ClaudeState, &server)
			item.ByHand = InMCPMenu
			item.IsOff = item.IsOff || shared.denies(name) || local.denies(name) || slices.Contains(state.Projects[project].DisabledMcpServers, name)
		}
		for _, name := range sortedKeys(inProjects[i]) {
			server := inProjects[i][name]
			item := add(name, project, filepath.Join(project, ".mcp.json"), &server)
			r.offSomewhere[name] = r.offSomewhere[name] || names[name] > 1
			if !user.allows(name) && !shared.allows(name) && !local.allows(name) && !slices.Contains(state.Projects[project].EnabledMcpjsonServers, name) {
				r.offSomewhere[name] = true
			}
			item.IsOff = item.IsOff || shared.denies(name) || local.denies(name) || slices.Contains(state.Projects[project].DisabledMcpServers, name) ||
				slices.Contains(slices.Concat(user.DisabledMcpjsonServers, shared.DisabledMcpjsonServers, local.DisabledMcpjsonServers), name)
			item.Off = &Edit{Form: AddElement, File: localFile, Project: project, Path: []string{"disabledMcpjsonServers"}, Value: name}
		}
		r.claudeSkills(filepath.Join(project, ".claude", "skills"), project, localFile, &local, &shared, &user)
	}
}

// claudeSkills adds the skills of a folder. The first of the settings with a word about a skill
// decides.
func (r *reader) claudeSkills(folder, project, settingsFile string, settings ...*claudeSettings) {
	for _, skill := range skillsIn(folder) {
		item := Item{Agent: agentlog.ClaudeCode, Kind: agentlog.Skill, Name: skill.name, Project: project, File: skill.file, Bytes: skill.bytes, Skill: &skill.Skill}
		for _, s := range settings {
			if s.SkillOverrides[skill.name] != "" {
				item.IsOff = s.hides(skill.name)
				item.Skill.OnlyName = s.SkillOverrides[skill.name] == "name-only"
				break
			}
		}
		// The settings go by the name, and two skills can have it.
		if skill.name != skill.folder {
			item.ByHand = InSkillsMenu
		} else {
			item.Off = &Edit{Form: SetMember, File: settingsFile, Project: project, Path: []string{"skillOverrides", skill.name}, Value: "off"}
		}
		r.Items = append(r.Items, item)
	}
}

type skillFile struct {
	name, folder, file string
	bytes              int
	Skill
}

var descriptionLine = regexp.MustCompile(`(?m)^description:[ \t]*(\S.*)$`)

// skillsIn returns the skills in a folder.
func skillsIn(folder string) (skills []*skillFile) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue // Such as the skills that Codex brings.
		}
		file := filepath.Join(folder, entry.Name(), "SKILL.md")
		text := textAt(file)
		if text == nil {
			continue
		}
		name, skill := readSkill(text)
		skills = append(skills, &skillFile{
			name: cmp.Or(name, entry.Name()), folder: entry.Name(), file: file, bytes: len(name) + skill.bytes, Skill: skill,
		})
	}
	return skills
}

// aboutSkill is what the front matter of a skill says.
type aboutSkill struct {
	Name, Description string
	WhenToUse         string `yaml:"when_to_use"`
	OnlyUser          bool   `yaml:"disable-model-invocation"`
}

func readSkill(text []byte) (name string, skill Skill) {
	about, body := readAbout(text)
	skill = Skill{
		Description: strings.TrimSpace(about.Description + " " + about.WhenToUse), OnlyUser: about.OnlyUser,
		bytes: len(about.Description), text: string(text),
	}
	rest := bytes.TrimSpace(body)
	skill.OnlyComment = skill.Description == "" && bytes.HasPrefix(rest, []byte("<!--"))
	if skill.OnlyComment {
		for bytes.HasPrefix(rest, []byte("<!--")) {
			_, rest, _ = bytes.Cut(rest, []byte("-->"))
			rest = bytes.TrimSpace(rest)
		}
		hidden, _ := readAbout(rest)
		skill.BehindComment = hidden.Description != ""
	}
	return about.Name, skill
}

func readAbout(text []byte) (about aboutSkill, body []byte) {
	matter, body := frontMatter(text)
	if yaml.Unmarshal(matter, &about) != nil { // Then the folder has the name.
		// A description with a colon in it is no YAML, and the agents read it anyway.
		if line := descriptionLine.FindSubmatch(matter); line != nil && about.Description == "" {
			about.Description = string(line[1])
		}
	}
	return about, body
}

func frontMatter(text []byte) (matter, body []byte) {
	text = bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(text, []byte("---\n"))
	if !ok {
		return nil, text
	}
	matter, body, ok = bytes.Cut(rest, []byte("\n---"))
	if !ok {
		return nil, text
	}
	return matter, body
}

func (r *reader) codex(projects []string) {
	configFile := filepath.Join(r.places.CodexFolder, "config.toml")
	config := codexConfigAt(configFile)
	for _, name := range sortedKeys(config.McpServers) {
		server := config.McpServers[name]
		r.Items = append(r.Items, Item{
			Agent: agentlog.Codex, Kind: agentlog.MCPServer, Name: name, File: configFile,
			IsOff: server["enabled"] == false, Missing: missing(server.command()),
			starts: server.starts(), Off: &Edit{Form: StopServer, File: configFile, Value: name},
		})
	}
	add := func(folder, project, before string) {
		for _, skill := range skillsIn(folder) {
			if before != "" && sameFile(filepath.Dir(skill.file), filepath.Join(before, skill.folder)) {
				continue // A link leads from one folder to the other.
			}
			item := Item{Agent: agentlog.Codex, Kind: agentlog.Skill, Name: skill.name, Project: project, File: skill.file, Bytes: skill.bytes, Skill: &skill.Skill}
			item.Skill.OnlyUser = onlyUserStarts(filepath.Dir(skill.file))
			for _, entry := range config.Skills.Config {
				if entry.Enabled != nil && (entry.Path == skill.file || entry.Path == "" && entry.Name == skill.name) {
					item.IsOff = !*entry.Enabled
				}
			}
			item.Off = &Edit{Form: DropSkill, File: configFile, Value: skill.file}
			r.Items = append(r.Items, item)
		}
	}
	add(r.places.SharedSkills, "", "")
	add(filepath.Join(r.places.CodexFolder, "skills"), "", "")
	for _, project := range projects {
		inProject := filepath.Join(project, ".codex", "config.toml")
		for _, name := range sortedKeys(codexConfigAt(inProject).McpServers) {
			server := codexConfigAt(inProject).McpServers[name]
			r.Items = append(r.Items, Item{
				Agent: agentlog.Codex, Kind: agentlog.MCPServer, Name: name, Project: project, File: inProject,
				IsOff: server["enabled"] == false, Missing: missing(server.command()),
				starts: server.starts(), ByHand: InTheFile,
			})
		}
		folder := filepath.Join(project, filepath.FromSlash(sharedSkills))
		add(folder, project, "")
		add(filepath.Join(project, filepath.FromSlash(codexSkills)), project, folder)
	}
}

type codexServer map[string]any

func (s codexServer) command() string {
	command, _ := s["command"].(string)
	return command
}

func (s codexServer) starts() string {
	same := maps.Clone(s)
	delete(same, "enabled")
	return startsOf(same)
}

type codexConfig struct {
	// Fallbacks are the names of files to read in a folder without an AGENTS.md, and MaxBytes is how much of all.
	Fallbacks  []string               `toml:"project_doc_fallback_filenames"`
	MaxBytes   int                    `toml:"project_doc_max_bytes"`
	McpServers map[string]codexServer `toml:"mcp_servers"`
	Skills     struct {
		Config []struct {
			Path    string `toml:"path"`
			Name    string `toml:"name"`
			Enabled *bool  `toml:"enabled"`
		} `toml:"config"`
	} `toml:"skills"`
}

func codexConfigAt(path string) (config codexConfig) {
	if toml.Unmarshal(textAt(path), &config) != nil {
		return codexConfig{}
	}
	return config
}

// Double is a server that an agent has two times.
type Double struct{ Kept, Second *Item }

// OffIn switches a skill of the user off in one project only. It returns nil when there is no such
// switch.
func (i *Item) OffIn(project string) *Edit {
	if i.Agent != agentlog.ClaudeCode || i.Kind != agentlog.Skill || i.Project != "" || i.Off == nil {
		return nil
	}
	off := *i.Off
	off.Project, off.File = project, filepath.Join(project, ".claude", "settings.local.json")
	return &off
}

// Doubles returns the servers that are the same under two names. Both have to be on, and the agent
// has to load them together, in every project.
func (s *Setup) Doubles() (doubles []Double) {
	for i := range s.Items {
		second := &s.Items[i]
		if second.Kind != agentlog.MCPServer || second.IsOff || second.starts == "" || s.offSomewhere[second.Name] && second.Agent == agentlog.ClaudeCode {
			continue
		}
		for j := range s.Items[:i] {
			kept := &s.Items[j]
			if kept.Kind == second.Kind && kept.Agent == second.Agent && !kept.IsOff && kept.starts == second.starts && kept.Name != second.Name &&
				(!s.offSomewhere[kept.Name] || kept.Agent != agentlog.ClaudeCode) &&
				(kept.Project == "" || kept.Project == second.Project) {
				doubles = append(doubles, Double{kept, second})
				break
			}
		}
	}
	return doubles
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
