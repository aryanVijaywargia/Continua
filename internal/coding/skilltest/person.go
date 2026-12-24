package skilltest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Person is what a test needs to know of the settings of the person: what would open the lock, and which
// variables hold a secret.
type Person struct {
	// Config is the folder of Claude Code, most often ~/.claude.
	Config string
	// Openings are settings that would let a run out. A test does not start as long as there is one.
	Openings []Opening
	// domains are the hosts that a rule for fetching pages names. Such a rule opens the network for commands too, so
	// the lock closes each of them.
	domains []string
	// temp is the folder for files for a moment, when the person has one of their own, as each does on macOS.
	temp string
	// variables are the names that the commands of a run must not see.
	variables []string
	// secrets are the values that must not get into a file. named finds each behind its name, because a short
	// one is in many texts by chance.
	secrets [][]byte
	named   []*regexp.Regexp
	// server is the managed file that says which server Claude Code asks, or "". Nothing here could change that.
	server string
}

// Opening is a setting that would let a run out of the lock.
type Opening struct{ File, Setting string }

func (p *Person) checkOpenings() error {
	if len(p.Openings) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s in %s lets commands out", ErrLock, p.Openings[0].Setting, p.Openings[0].File)
}

// managed are the settings that an employer puts on a computer. They win over those of the lock.
var managed = []string{"/Library/Application Support/ClaudeCode", "/etc/claude-code"}

// managedProfile are settings in a form that is not read here.
var managedProfile = []string{"/Library/Managed Preferences/com.anthropic.claudecode.plist"}

// ReadPerson reads the variables of the person and their settings for Claude Code. A file that is not there has
// none. One that can't be read is an error, because nobody knows what it allows.
func ReadPerson(environment []string, home string) (*Person, error) {
	p := &Person{Config: filepath.Join(home, ".claude"), variables: slices.Clone(signIn)}
	for _, variable := range environment {
		name, value, _ := strings.Cut(variable, "=")
		p.addSecret(name, value)
		if name == "CLAUDE_CONFIG_DIR" && value != "" {
			p.Config = value
		}
		if name == "TMPDIR" && filepath.IsAbs(value) {
			p.temp = tempOf(value)
		}
	}
	for _, name := range managedProfile {
		if _, err := os.Stat(name); err == nil {
			return nil, fmt.Errorf("%w: %s has settings that Continua can't read", ErrLock, name)
		}
	}
	files := []struct {
		name      string
		isManaged bool
	}{{filepath.Join(p.Config, "settings.json"), false}, {filepath.Join(p.Config, "remote-settings.json"), true}}
	for _, folder := range managed {
		names, err := filepath.Glob(filepath.Join(folder, "managed-settings.d", "*.json"))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrLock, err)
		}
		for _, name := range append(names, filepath.Join(folder, "managed-settings.json")) {
			files = append(files, struct {
				name      string
				isManaged bool
			}{name, true})
		}
	}
	for _, file := range files {
		openings, err := openingsIn(file.name, file.isManaged)
		if err != nil {
			return nil, err
		}
		p.Openings = append(p.Openings, openings...)
		s, err := readSettings(file.name)
		if err != nil {
			return nil, err
		}
		p.domains = append(p.domains, s.domains()...)
		for variable, value := range s.Env {
			if file.isManaged && (variable == "ANTHROPIC_BASE_URL" || strings.HasPrefix(variable, "CLAUDE_CODE_USE_")) {
				p.server = file.name
			}
			// Claude Code gives these to each command, whatever the environment of the run is.
			if !slices.Contains(p.variables, variable) && isName.MatchString(variable) {
				p.variables = append(p.variables, variable)
			}
			p.addSecret(variable, fmt.Sprint(value))
		}
	}
	slices.Sort(p.variables)
	// A secret in another one must not cut it into two parts of which one stays.
	slices.SortFunc(p.secrets, func(a, b []byte) int { return len(b) - len(a) })
	return p, nil
}

// tempOf is the folder to close for a TMPDIR. On macOS it is /var/folders/xx/yyyy/T, and the caches of the person
// are beside it.
func tempOf(folder string) string {
	folder = filepath.Clean(folder)
	if place, err := filepath.EvalSymlinks(folder); err == nil {
		folder = place
	}
	if parent := filepath.Dir(folder); filepath.Base(folder) == "T" && strings.Contains(parent, "/var/folders/") {
		return parent
	}
	return folder
}

// isName is what Claude Code takes as the name of a variable.
var isName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type settingsFile struct {
	Env         map[string]any `json:"env"`
	Sandbox     map[string]any `json:"sandbox"`
	Permissions struct {
		Allow                 []string `json:"allow"`
		AdditionalDirectories []string `json:"additionalDirectories"`
	} `json:"permissions"`
}

func readSettings(name string) (*settingsFile, error) {
	s := &settingsFile{}
	data, err := os.ReadFile(name) //nolint:gosec // G304: the settings of the person, whose computer this is.
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(data, s)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read the settings: %w", ErrLock, err)
	}
	return s, nil
}

// closing are the settings of the sandbox that open nothing: the lock sets them itself, or they only take away.
// All others count as an opening, also those that a new version brings.
var closing = map[string]bool{
	"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": true, "autoAllowBashIfSandboxed": true,
	"network.strictAllowlist": true, "network.deniedDomains": true, "network.allowManagedDomainsOnly": true,
	"filesystem.denyRead": true, "filesystem.denyWrite": true, "filesystem.ask": true,
	"credentials.files": true, "credentials.envVars": true, "bwrapPath": true, "socatPath": true, "ripgrep": true,
}

// pageHost is a rule for the pages of one host, or of all below one.
var pageHost = regexp.MustCompile(`^WebFetch\(domain:((?:\*\.)?[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*)\)$`)

// domains are the hosts in the rules for fetching pages.
func (s *settingsFile) domains() (hosts []string) {
	for _, rule := range s.Permissions.Allow {
		if m := pageHost.FindStringSubmatch(rule); m != nil {
			hosts = append(hosts, m[1])
		}
	}
	return hosts
}

// openingsIn finds the settings that open a door: Claude Code joins the lists of all files, and only a rule that
// denies wins over them. Managed settings also win over what the lock itself sets.
func openingsIn(name string, isManaged bool) (found []Opening, err error) {
	s, err := readSettings(name)
	if err != nil {
		return nil, err
	}
	add := func(setting string) { found = append(found, Opening{File: name, Setting: setting}) }
	var walk func(prefix string, settings map[string]any)
	walk = func(prefix string, settings map[string]any) {
		for _, key := range slices.Sorted(maps.Keys(settings)) {
			path, value := prefix+key, settings[key]
			if group, isGroup := value.(map[string]any); isGroup && !closing[path] {
				walk(path+".", group)
				continue
			}
			list, isList := value.([]any)
			isUnset := value == nil || value == false || isList && len(list) == 0
			if !closing[path] && !isUnset {
				add("sandbox." + path)
			}
		}
	}
	walk("", s.Sandbox)
	if isManaged {
		for setting, needed := range map[string]bool{
			"enabled": true, "failIfUnavailable": true, "autoAllowBashIfSandboxed": true, "allowUnsandboxedCommands": false,
		} {
			if value, isSet := s.Sandbox[setting]; isSet && value != needed {
				add("sandbox." + setting)
			}
		}
	}
	if len(s.Permissions.AdditionalDirectories) > 0 {
		add("permissions.additionalDirectories")
	}
	for _, rule := range s.Permissions.Allow {
		// These open the sandbox or let a tool write elsewhere. The other rules say which command runs without a
		// question, and it still runs in the sandbox, or are for tools that a run does not have.
		tool, _, _ := strings.Cut(rule, "(")
		isOpening := slices.Contains([]string{"Edit", "Write", "NotebookEdit", "*"}, tool)
		// Without a host, WebFetch is only about the tool, which a run does not have.
		if isOpening || tool == "WebFetch" && rule != tool && !pageHost.MatchString(rule) {
			add("permissions.allow: " + rule)
		}
	}
	return found, nil
}

// isSecret is for the name of a variable, and hasPassword for an address with a password in it.
var (
	isSecret    = regexp.MustCompile(`(?i)token|key|secret|passw|pwd|auth|credential|header|cookie|_pat$`)
	isNoSecret  = regexp.MustCompile(`(?i)author|_(sock|path|dir|file|url)$|_tokens$|_(type|mode|method|provider)$|public_?key|^keyboard|keytimeout|^(old)?pwd$|^git_config_key_\d+$`)
	hasPassword = regexp.MustCompile(`://[^/\s:@]*:[^/\s@]+@`)
	isPlain     = regexp.MustCompile(`^(\d*|true|false)$`)
)

func (p *Person) addSecret(name, value string) {
	if isPlain.MatchString(value) || !hasPassword.MatchString(value) && (!isSecret.MatchString(name) || isNoSecret.MatchString(name)) {
		return
	}
	if _, err := os.Stat(value); err == nil && filepath.IsAbs(value) {
		return // The name of a file is in many texts, and says nothing.
	}
	// As it is, in the JSON of the output, and in JSON that a tool printed there.
	once := inJSON(value)
	for _, form := range slices.Compact([]string{value, once, inJSON(once)}) {
		// As in NAME=value, "NAME": "value" or 'NAME', 'value'.
		p.named = append(p.named, regexp.MustCompile(`(`+regexp.QuoteMeta(name)+`\W{1,8}?)`+regexp.QuoteMeta(form)))
		p.addValue(form)
	}
	if strings.Contains(value, "\n") { // A key file: what is written line by line has no whole one.
		for line := range strings.Lines(value) {
			p.addValue(strings.TrimSpace(line))
		}
	}
}

func (p *Person) addValue(value string) {
	if len(value) >= 12 {
		p.secrets = append(p.secrets, []byte(value))
	}
}

// inJSON is a text as Claude Code writes it into a string of its output.
func inJSON(text string) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(text); err != nil {
		return text
	}
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(out.String()), `"`), `"`)
}

// Hide takes the secrets of the person out of a text, before it is stored, shown or sent. It is the second
// check: it does not find a short one without its name, or one in another form, such as base64. The first is that
// the commands of a run don't get them.
func (p *Person) Hide(text []byte) (hidden []byte, wasThere bool) {
	for _, secret := range p.named {
		if secret.Match(text) {
			text, wasThere = secret.ReplaceAll(text, []byte("${1}[hidden]")), true
		}
	}
	for _, secret := range p.secrets {
		if bytes.Contains(text, secret) {
			text, wasThere = bytes.ReplaceAll(text, secret, []byte("[hidden]")), true
		}
	}
	return text, wasThere
}

// hider writes line by line and hides the secrets in them.
type hider struct {
	to       io.Writer
	person   *Person
	line     []byte
	wasThere bool
}

// Write keeps the start of a line until its end is there, because a secret can come in two parts.
func (h *hider) Write(data []byte) (int, error) {
	h.line = append(h.line, data...)
	end := bytes.LastIndexByte(h.line, '\n') + 1
	if end == 0 {
		return len(data), nil
	}
	err := h.put(h.line[:end])
	h.line = append(h.line[:0], h.line[end:]...)
	return len(data), err
}

// flush writes the last line, which can have no end.
func (h *hider) flush() error {
	defer func() { h.line = nil }()
	return h.put(h.line)
}

func (h *hider) put(text []byte) error {
	hidden, wasThere := h.person.Hide(text)
	h.wasThere = h.wasThere || wasThere
	_, err := h.to.Write(hidden)
	return err
}
