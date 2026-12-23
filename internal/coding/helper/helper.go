// Package helper lets the user's own coding agent do a piece of work that they asked for on a page of Continua. It
// starts the program of the agent, which has the sign-in: Continua does not open the files that hold it.
//
// Only Claude Code can do it now, and not on Windows: neither its rules nor the stop of a run were tried there
// (IsSupported). It works in one folder, can read some others, and has no shell, no network and no
// MCP server (Claude.Run).
package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
)

// IsSupported says if Continua can start an agent on this system.
const IsSupported = runtime.GOOS != "windows"

// State says if an agent can work.
type State string

// The states. SignedOut is for one that has no API key either.
const (
	Ready     State = "ready"
	SignedOut State = "signed_out"
	Missing   State = "missing"
)

// Pays is what a run uses.
type Pays string

// PaysOther is for an agent that does not say it.
const (
	PaysPlan   Pays = "plan"
	PaysAPIKey Pays = "api_key"
	PaysOther  Pays = "other"
)

// KeySource says who has the API key.
type KeySource string

// The sources.
const (
	KeyOfContinua KeySource = "continua"
	KeyOfAgent    KeySource = "agent"
)

// Status is what Continua knows of an agent before it starts it.
type Status struct {
	Agent agentlog.Agent
	State State
	// Pays is "" unless the State is Ready, and KeySource is "" unless Pays is PaysAPIKey.
	Pays      Pays
	KeySource KeySource
	// Model is the one that a run asks for, in the user's words.
	Model string
	// Address is where the agent sends its requests when the user set another one than that of the provider, without
	// the parts of it that can be a secret.
	Address string
}

// Limit is the amount in dollars, at the prices of the API, at which a run stops, or 0 for a plan. Its own limit stops
// that one.
func (s *Status) Limit() int {
	if s.State != Ready || s.Pays == PaysPlan {
		return 0
	}
	return maxDollars
}

// keepStatus is how long a Status counts. The program needs about a tenth of a second to say it.
const keepStatus = time.Minute

// Claude is Claude Code on this machine.
type Claude struct {
	places *agentsetup.Places
	// key returns the API key that the user gave to Continua, or "". The agent gets it only when it is not signed in.
	key func(context.Context) (string, error)
	// found is the program in a test, and else "".
	found string

	mu     sync.Mutex
	status Status
	asked  time.Time
}

// NewClaude returns the Claude Code whose settings are in these places.
func NewClaude(places *agentsetup.Places, key func(context.Context) (string, error)) *Claude {
	return &Claude{places: places, key: key}
}

// Status asks the program if it is signed in, at most once in a minute.
func (c *Claude) Status(ctx context.Context) (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.asked) < keepStatus {
		return c.status, nil
	}
	status, err := c.ask(ctx)
	if err != nil {
		return Status{}, err
	}
	c.status, c.asked = status, time.Now()
	return status, nil
}

// Forget makes the next Status ask again, after the user changed the key or the agent could not work.
func (c *Claude) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = time.Time{}
}

func (c *Claude) ask(ctx context.Context) (Status, error) {
	status := Status{Agent: agentlog.ClaudeCode, State: Missing}
	program := c.program()
	if program == "" {
		return status, nil
	}
	settings, err := c.settings()
	if err != nil {
		return status, err
	}
	environment := environmentOf(os.Environ(), program, settings, "")
	status.State, status.Pays, status.KeySource = signIn(ctx, program, settings, environment)
	status.Model, status.Address = "Sonnet", addressIn(environment)
	if other := valueIn(environment, "ANTHROPIC_DEFAULT_SONNET_MODEL"); other != "" {
		status.Model = other
	}
	if status.State == Ready {
		if status.Address != "" { // What a request costs there, only that place knows.
			status.Pays, status.KeySource = PaysOther, ""
		}
		return status, nil
	}
	key, err := c.key(ctx)
	if err != nil {
		return status, err
	}
	if key != "" {
		status.State, status.Pays, status.KeySource = Ready, PaysAPIKey, KeyOfContinua
	}
	return status, nil
}

// signIn reads what `claude auth status` says. An answer that Continua does not understand counts as signed out: the
// user can sign in then, or copy the request.
func signIn(ctx context.Context, program string, settings *settings, environment []string) (State, Pays, KeySource) {
	switch { // The program does not count these two as a sign-in, but it works with them.
	case valueIn(environment, "ANTHROPIC_AUTH_TOKEN") != "":
		return Ready, PaysOther, ""
	case settings.APIKeyHelper != "":
		return Ready, PaysAPIKey, KeyOfAgent
	}
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, program, "auth", "status") //nolint:gosec // G204: the person's own Claude Code.
	cmd.Env = environment
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output() // It ends with an error when nobody is signed in.
	var says struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Plan       string `json:"subscriptionType"`
	}
	if json.Unmarshal(out, &says) != nil || !says.LoggedIn {
		return SignedOut, "", ""
	}
	switch says.AuthMethod {
	case "claude.ai", "oauth_token":
		if says.Plan == "enterprise" { // Its owner can pay for each use.
			return Ready, PaysOther, ""
		}
		return Ready, PaysPlan, ""
	case "api_key", "api_key_helper":
		return Ready, PaysAPIKey, KeyOfAgent
	default:
		return Ready, PaysOther, ""
	}
}

// valueIn returns the value of a variable, or "".
func valueIn(environment []string, name string) string {
	for _, variable := range environment {
		if value, ok := strings.CutPrefix(variable, name+"="); ok {
			return value
		}
	}
	return ""
}

// addressIn returns the host and the port of a gateway or proxy that the user set, or "".
func addressIn(environment []string) string {
	address := valueIn(environment, "ANTHROPIC_BASE_URL")
	for _, cloud := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		if valueIn(environment, cloud) != "" { // The requests go to the cloud then.
			return ""
		}
	}
	if address == "" {
		return ""
	}
	parsed, err := url.Parse(address)
	switch {
	case err != nil || parsed.Host == "" || strings.Contains(address, "@") && parsed.User == nil: // A part of a secret can be in the wrong place.
		return "another address"
	case parsed.Hostname() == "api.anthropic.com":
		return ""
	}
	return parsed.Host
}

// program finds Claude Code. A server that the system starts at the login has a short PATH, so the usual places
// count too.
func (c *Claude) program() string {
	if c.found != "" {
		return c.found
	}
	if program, err := exec.LookPath("claude"); err == nil && filepath.IsAbs(program) {
		return program
	}
	home := c.home()
	for _, folder := range []string{
		filepath.Join(home, ".local", "bin"), filepath.Join(c.places.ClaudeFolder, "local"), "/opt/homebrew/bin", "/usr/local/bin",
		filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".volta", "bin"),
	} {
		program := filepath.Join(folder, "claude")
		if info, err := os.Stat(program); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return program
		}
	}
	return ""
}

func (c *Claude) home() string {
	if c.places.Home != "" {
		return c.places.Home
	}
	return filepath.Dir(c.places.ClaudeFolder)
}

// settings are the parts of the user's settings by which Claude Code finds its sign-in. The others stay out of a
// run, because they can allow more than it needs.
type settings struct {
	Env          map[string]any `json:"env"`
	APIKeyHelper string         `json:"apiKeyHelper"`
}

func (c *Claude) settings() (*settings, error) {
	s := &settings{}
	data, err := os.ReadFile(filepath.Join(c.places.ClaudeFolder, "settings.json"))
	if os.IsNotExist(err) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(data, s)
	}
	if err != nil {
		return nil, fmt.Errorf("read the settings of Claude Code: %w", err)
	}
	return s, nil
}

// ofSession are the variables of a session of Claude Code in which somebody started the server. A run must not
// take itself for a part of it.
var (
	ofSession = regexp.MustCompile(`^CLAUDE(CODE$|_CODE_|_)`)
	ofSignIn  = regexp.MustCompile(`^CLAUDE_(CONFIG_DIR|CODE_OAUTH_TOKEN|CODE_USE_\w+|CODE_SKIP_\w+_AUTH|CODE_API_KEY_HELPER_TTL_MS|CODE_CLIENT_\w+)$`)
)

// environmentOf is what the program gets: the variables of the user, since a sign-in can need any of them, then those
// of their settings. key is "" or an API key.
func environmentOf(all []string, program string, settings *settings, key string) []string {
	set := map[string]string{}
	for _, variable := range all {
		if name, value, _ := strings.Cut(variable, "="); !ofSession.MatchString(name) || ofSignIn.MatchString(name) {
			set[name] = value
		}
	}
	for name, value := range settings.Env {
		if !ofSession.MatchString(name) || ofSignIn.MatchString(name) {
			set[name] = fmt.Sprint(value)
		}
	}
	if key != "" {
		set["ANTHROPIC_API_KEY"] = key
	}
	// Claude Code from npm needs the node beside it.
	set["PATH"] = filepath.Dir(program) + string(filepath.ListSeparator) + set["PATH"]
	set["CLAUDE_CODE_MAX_RETRIES"] = "3" // At a limit, ten would only use more of it.
	set["CLAUDE_CODE_DISABLE_AUTO_MEMORY"] = "1"
	set["DISABLE_AUTOUPDATER"] = "1"
	environment := make([]string, 0, len(set))
	for name, value := range set {
		environment = append(environment, name+"="+value)
	}
	slices.Sort(environment)
	return environment
}
