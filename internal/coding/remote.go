package coding

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// webAddress is https://user:token@host:443/owner/name.git, also with ssh:// or git://.
	webAddress = regexp.MustCompile(`^(?:https?|ssh|git|git\+ssh)://(?:[^/@]*@)?([^/:]+)(?::\d*)?/(.+)$`)
	// shortAddress is git@host:owner/name.git.
	shortAddress = regexp.MustCompile(`^(?:[^/@:]+@)?([^/:]+\.[^/:]+):(.+)$`)
	originHeader = regexp.MustCompile(`^\[\s*remote\s+"origin"\s*\]`)
	coreHeader   = regexp.MustCompile(`^\[\s*core\s*\]`)
)

// maxConfig is how much of the config of a repository is read. It has some lines for each branch.
const maxConfig = 1 << 20

// remoteID returns a hash of the address of a repository on a server, the same for each way to write
// it, or "" for an address that names no server. The address itself can have a password, and the
// name of a customer, so it is never stored.
func remoteID(address string) string {
	address = strings.TrimSpace(address)
	parts := webAddress.FindStringSubmatch(address)
	if parts == nil {
		parts = shortAddress.FindStringSubmatch(address)
	}
	if parts == nil {
		return ""
	}
	host := strings.ToLower(parts[1])
	if host == "ssh.github.com" { // Its SSH for networks that allow only port 443.
		host = "github.com"
	}
	name := strings.TrimSuffix(strings.Trim(strings.ToLower(parts[2]), "/"), ".git")
	if name == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(host + "/" + name))
	return hex.EncodeToString(sum[:8])
}

// remoteOf returns the remoteID of a repository, or "". git is the folder with its config, as
// projectAndGit found it: a file with that name in any other folder says nothing. Of several remotes it
// takes origin, and without that one none: two copies can have the same second one, such as the project
// that both are a fork of. The error says that there is a config that can't be read.
func remoteOf(git string) (string, error) {
	text, err := readUpTo(filepath.Join(git, "config"), maxConfig)
	if err != nil && !os.IsNotExist(err) && !errors.Is(err, os.ErrInvalid) { // A folder with this name is no config.
		return "", err
	}
	return remoteID(originIn(text)), nil
}

func originIn(config string) string { return valueIn(config, originHeader, "url") }

// valueIn returns the first value with this name under a header in a config of Git.
func valueIn(config string, header *regexp.Regexp, name string) string {
	inside := false
	for line := range strings.Lines(config) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inside = header.MatchString(line)
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok && inside && strings.EqualFold(strings.TrimSpace(key), name) {
			return strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return ""
}
