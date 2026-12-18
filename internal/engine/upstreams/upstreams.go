// Package upstreams has the MCP servers that the HTTP front of continua reaches (#585):
// `continua mcp add` writes them to a file in the continua home, and the server reads it
// when an MCP session opens.
//
// Continua stores no secret of an upstream (D7). A header value can name an environment
// variable as ${VAR}: the file keeps the name, and the server reads the value from its own
// environment when a session opens. A value without a variable is stored as it is, so
// `continua mcp list` shows only the names of the headers, and only the scheme and the host
// of a URL. The file can be read only by its owner.
package upstreams

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"
)

var (
	// ErrExists is the error of Add for a name that the file has.
	ErrExists = errors.New("an MCP server with this name exists")
	// ErrNotFound is the error of Remove for a name that the file does not have.
	ErrNotFound = errors.New("no MCP server has this name")
)

// Server is one upstream.
type Server struct {
	// Name is the {server} of the path /mcp/{server}.
	Name string `json:"name"`
	// URL is the address of its Streamable HTTP endpoint.
	URL string `json:"url"`
	// Headers are lines "NAME: VALUE" that each request to it has. ${VAR} in a value is
	// the value of the environment variable VAR of the server, when a session opens.
	Headers []string `json:"headers,omitempty"`
}

// name is what a server name can be: one segment of a path, without escapes.
var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Validate checks the name, the URL and the form of each header. It does not need the
// variables that the headers name.
func (s *Server) Validate() error {
	if !name.MatchString(s.Name) {
		return errors.New("the name of an MCP server has 1 to 64 letters, digits, '.', '_' or '-', " +
			"and starts with a letter or a digit")
	}
	if u, err := url.Parse(s.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return errors.New("the URL of the MCP server is not an http:// or https:// URL") // the error has the URL
	}
	for _, header := range s.Headers {
		if _, _, err := ParseHeader(header, func(string) (string, bool) { return "x", true }); err != nil {
			return fmt.Errorf("header %w", err)
		}
	}
	return nil
}

// Resolve returns the URL and the headers of a request to the server. lookup gives the
// values of the variables that the headers name.
func (s *Server) Resolve(lookup func(string) (string, bool)) (address string, header http.Header, err error) {
	header = http.Header{}
	for _, line := range s.Headers {
		key, value, err := ParseHeader(line, lookup)
		if err != nil {
			return "", nil, fmt.Errorf("header %w", err)
		}
		header.Add(key, value)
	}
	return s.URL, header, nil
}

// ShownURL is the URL for people to read: its scheme and host, and "/..." when it has
// more. The path or the query of a URL can hold a key.
func (s *Server) ShownURL() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return "[HIDDEN]"
	}
	shown := u.Scheme + "://" + u.Host
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.User != nil {
		shown += "/..."
	}
	return shown
}

// HeaderNames returns the names of the headers, for people to read.
func (s *Server) HeaderNames() []string {
	names := make([]string, 0, len(s.Headers))
	for _, line := range s.Headers {
		key, _, _ := strings.Cut(line, ":")
		names = append(names, strings.TrimSpace(key))
	}
	return names
}

// variable is a variable in a header value: ${VAR}. Any other "$" is a part of the value.
var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// ParseHeader reads a header line "NAME: VALUE", with ${VAR} in the value as the value that
// lookup gives. An error names the header, never its value, and reads as the end of a
// sentence that starts with the flag or the word "header".
func ParseHeader(line string, lookup func(string) (string, bool)) (key, value string, err error) {
	key, value, found := strings.Cut(line, ":")
	if key = strings.TrimSpace(key); !found || key == "" {
		return "", "", errors.New("has the form 'NAME: VALUE'")
	}
	var missing string
	value = variable.ReplaceAllStringFunc(value, func(reference string) string {
		name := variable.FindStringSubmatch(reference)[1]
		text, set := lookup(name)
		if !set {
			missing = name
		}
		return text
	})
	if missing != "" {
		return "", "", fmt.Errorf("%s: the environment variable %s is not set", key, missing)
	}
	value = strings.TrimSpace(value)
	if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) {
		return "", "", fmt.Errorf("%q: HTTP does not allow this name, or a character of the value", key)
	}
	return key, value, nil
}

// Registry is the file of the upstreams.
type Registry struct {
	path string
}

// New returns the registry in the file at path, which need not exist.
func New(path string) *Registry {
	return &Registry{path: path}
}

// file is the content of the registry.
type file struct {
	Servers []Server `json:"servers"`
}

// List returns the servers by name.
func (r *Registry) List() ([]Server, error) {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the MCP servers: %w", err)
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("read the MCP servers in %s: %w", r.path, err)
	}
	return f.Servers, nil
}

// Get returns the server with this name. found is false when there is none.
func (r *Registry) Get(serverName string) (s Server, found bool, err error) {
	servers, err := r.List()
	if err != nil {
		return Server{}, false, err
	}
	i := slices.IndexFunc(servers, func(s Server) bool { return s.Name == serverName })
	if i < 0 {
		return Server{}, false, nil
	}
	return servers[i], true, nil
}

// Add stores a new server.
func (r *Registry) Add(s *Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	servers, err := r.List()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(servers, func(known Server) bool { return known.Name == s.Name }) {
		return ErrExists
	}
	servers = append(servers, *s)
	slices.SortFunc(servers, func(a, b Server) int { return strings.Compare(a.Name, b.Name) })
	return r.write(servers)
}

// Remove deletes the server with this name.
func (r *Registry) Remove(serverName string) error {
	servers, err := r.List()
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(servers, func(s Server) bool { return s.Name == serverName })
	if len(kept) == len(servers) {
		return ErrNotFound
	}
	return r.write(kept)
}

// write replaces the file, so that a reader sees the old content or the new one.
func (r *Registry) write(servers []Server) error {
	if servers == nil {
		servers = []Server{}
	}
	data, err := json.MarshalIndent(file{Servers: servers}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the MCP servers: %w", err)
	}
	dir := filepath.Dir(r.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	temp, err := os.CreateTemp(dir, ".mcp-servers-*.json") // readable by its owner only
	if err != nil {
		return fmt.Errorf("write the MCP servers: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }() // fails after the rename
	_, err = temp.Write(append(data, '\n'))
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temp.Name(), r.path)
	}
	if err != nil {
		return fmt.Errorf("write the MCP servers: %w", err)
	}
	return nil
}
