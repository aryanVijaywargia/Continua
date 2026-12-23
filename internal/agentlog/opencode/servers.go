package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// configsIn returns the files of a folder that can name MCP servers.
func configsIn(folder string) (files []string) {
	if folder == "" {
		return nil
	}
	for _, name := range []string{"config.json", "opencode.json", "opencode.jsonc", filepath.Join(".opencode", "opencode.json"), filepath.Join(".opencode", "opencode.jsonc")} {
		files = append(files, filepath.Join(folder, name))
	}
	return files
}

// maxConfig is the largest config that is read.
const maxConfig = 1 << 20

// serversOf returns the names of the MCP servers in these files, the longest one first. Of the rest of a
// file, which can have secrets, it keeps nothing.
func serversOf(files []string) (servers []string) {
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxConfig {
			continue // A project can have anything with this name, also a pipe that never ends.
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var config struct {
			MCP map[string]json.RawMessage `json:"mcp"`
		}
		if json.Unmarshal(withoutComments(data), &config) != nil {
			continue
		}
		for name := range config.MCP {
			if !slices.Contains(servers, name) {
				servers = append(servers, name)
			}
		}
	}
	slices.SortFunc(servers, func(a, b string) int { return len(b) - len(a) })
	return servers
}

// jsonc matches the texts of a file, which stay, and the comments and last commas, which go.
var jsonc = regexp.MustCompile(`("(?:[^"\\]|\\.)*")|//[^\n]*|/\*(?s:.*?)\*/`)

var lastComma = regexp.MustCompile(`("(?:[^"\\]|\\.)*")|,(\s*[}\]])`)

func withoutComments(data []byte) []byte {
	return lastComma.ReplaceAll(jsonc.ReplaceAll(data, []byte("$1")), []byte("$1$2"))
}

// inTool is what OpenCode puts in place of a character that the name of a tool cannot have.
var inTool = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// nameOf returns the name of a tool, and that of an MCP server's in the form that all agents have here.
// OpenCode writes <server>_<tool>, and only the list of servers says where the name of the server ends.
func (c *converter) nameOf(tool string) string {
	for _, server := range c.servers {
		if rest, ok := strings.CutPrefix(tool, inTool.ReplaceAllString(server, "_")+"_"); ok && rest != "" {
			return "mcp__" + server + "__" + rest
		}
	}
	return tool
}

// innerName is nameOf for a tool that a program of the model called, as in notes.find_note.
func innerName(tool string) string {
	if server, name, ok := strings.Cut(tool, "."); ok && server != "" && name != "" {
		return "mcp__" + server + "__" + name
	}
	return tool
}
