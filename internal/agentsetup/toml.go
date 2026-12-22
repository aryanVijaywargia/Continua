package agentsetup

import (
	"bytes"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

var (
	tableLine   = regexp.MustCompile(`^\s*\[`)
	enabledLine = regexp.MustCompile(`^(\s*enabled\s*=\s*)(true|false)(\s*(?:#.*)?\r?\n?)$`)
)

func linesOf(data []byte) []string { return strings.SplitAfter(string(data), "\n") }

// serverTable returns the lines of the table of an MCP server: its head, and the first line after it.
func serverTable(lines []string, name string) (head, end int, ok bool) {
	quoted := regexp.QuoteMeta(name)
	is := regexp.MustCompile(`^\s*\[\s*mcp_servers\s*\.\s*(?:` + quoted + `|"` + quoted + `"|'` + quoted + `')\s*\]\s*(?:#.*)?\r?\n?$`)
	for i, line := range lines {
		if !is.MatchString(line) {
			continue
		}
		end = i + 1
		for end < len(lines) && !tableLine.MatchString(lines[end]) {
			end++
		}
		return i, end, true
	}
	return 0, 0, false
}

// setServer switches an MCP server of Codex on or off. before says what the file has: "true",
// "false" or "" for nothing. Without a value the line goes away.
func setServer(data []byte, name, value string) (changed []byte, before string, err error) {
	lines := linesOf(data)
	head, end, ok := serverTable(lines, name)
	if !ok {
		return nil, "", fmt.Errorf("%w: the server has no table of its own", ErrUnknownForm)
	}
	line := -1
	for i := head + 1; i < end; i++ {
		if m := enabledLine.FindStringSubmatch(lines[i]); m != nil {
			line, before = i, m[2]
			lines[i] = m[1] + value + m[3]
			break
		}
	}
	switch {
	case line >= 0 && value == "":
		lines[line] = ""
	case line < 0 && value != "":
		if !strings.HasSuffix(lines[head], "\n") {
			lines[head] += "\n"
		}
		lines[head] += "enabled = " + value + "\n"
	}
	changed = []byte(strings.Join(lines, ""))
	return changed, before, sameBut(data, changed, func(config map[string]any) bool {
		servers, _ := config["mcp_servers"].(map[string]any)
		server, _ := servers[name].(map[string]any)
		if server == nil {
			return false
		}
		delete(server, "enabled")
		if value != "" {
			server["enabled"] = value == "true"
		}
		return true
	})
}

// skillEntry is what switches a skill of Codex off.
func skillEntry(path string) string {
	return "\n[[skills.config]]\npath = " + strconv.Quote(path) + "\nenabled = false\n"
}

// isDropped is true when an entry for this skill switches it off, in any form.
func isDropped(data []byte, path string) bool {
	var config codexConfig
	if toml.Unmarshal(data, &config) != nil {
		return false
	}
	for _, one := range config.Skills.Config {
		if one.Path == path && one.Enabled != nil && !*one.Enabled {
			return true
		}
	}
	return false
}

// dropSkill adds the entry of a skill at the end of the file.
func dropSkill(data []byte, path string) ([]byte, error) {
	changed := bytes.Clone(data)
	if len(changed) > 0 && changed[len(changed)-1] != '\n' {
		changed = append(changed, '\n')
	}
	changed = append(changed, skillEntry(path)...)
	return changed, sameBut(data, changed, func(config map[string]any) bool {
		skills, _ := config["skills"].(map[string]any)
		if skills == nil {
			skills = map[string]any{}
			config["skills"] = skills
		}
		list, _ := skills["config"].([]any)
		skills["config"] = append(list, map[string]any{"path": path, "enabled": false})
		return true
	})
}

// keepSkill takes that entry away again.
func keepSkill(data []byte, path string) ([]byte, error) {
	entry := []byte(skillEntry(path))
	at := bytes.LastIndex(data, entry)
	if at < 0 {
		if isDropped(data, path) {
			return nil, ErrChanged
		}
		return data, nil // The user took it out.
	}
	changed := splice(data, at, at+len(entry), "")
	return changed, sameBut(data, changed, func(config map[string]any) bool {
		skills, _ := config["skills"].(map[string]any)
		list, _ := skills["config"].([]any)
		for i := len(list) - 1; i >= 0; i-- {
			if one, _ := list[i].(map[string]any); one["path"] == path && one["enabled"] == false && len(one) == 2 {
				if list = append(list[:i:i], list[i+1:]...); len(list) > 0 {
					skills["config"] = list
					return true
				}
				delete(skills, "config")
				if len(skills) == 0 {
					delete(config, "skills")
				}
				return true
			}
		}
		return false
	})
}

// sameBut reports an error unless the new text says the same as the old one with this change. The
// text is changed by lines, and this is why nothing else can change with it.
func sameBut(old, changed []byte, change func(config map[string]any) bool) error {
	var want, got map[string]any
	if err := toml.Unmarshal(old, &want); err != nil {
		return fmt.Errorf("%w: %w", ErrUnknownForm, err)
	}
	if want == nil {
		want = map[string]any{}
	}
	if !change(want) {
		return ErrUnknownForm
	}
	if err := toml.Unmarshal(changed, &got); err != nil {
		return fmt.Errorf("%w: %w", ErrUnknownForm, err)
	}
	if got == nil {
		got = map[string]any{}
	}
	if !reflect.DeepEqual(want, got) {
		return ErrUnknownForm
	}
	return nil
}
