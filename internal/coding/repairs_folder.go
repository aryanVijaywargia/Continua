package coding

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// repairsFolder has the copies in which agents work, beside coding.db. Each is gone after its repair, except after a
// crash.
const repairsFolder = "repairs"

// closedForAgents are folders below which Claude Code writes nothing, whatever its rules allow: the "protected paths"
// of https://code.claude.com/docs/en/permission-modes, checked with 2.1.358.
var closedForAgents = []string{".git", ".config/git", ".claude", ".vscode", ".idea", ".husky", ".cargo", ".devcontainer", ".yarn", ".mvn"}

// ErrNoRepairsFolder is for data and a cache that are both in a folder where agents can't write.
var ErrNoRepairsFolder = errors.New("agents can't write in the folder of Continua")

// MakeRepairsFolder makes the folder for the copies, and returns it without links, because the rules of an agent compare
// paths. It is beside coding.db, or in the cache of the user when an agent could not write there. data is the folder of
// coding.db.
func MakeRepairsFolder(data string) (string, error) {
	for _, folder := range repairsFolders(data) {
		if err := os.MkdirAll(filepath.Dir(folder), 0o700); err != nil {
			return "", err
		}
		// Before the folder itself is made, or it stays without a use.
		if parent, err := withoutLinks(filepath.Dir(folder)); err != nil {
			return "", err
		} else if isClosedForAgents(parent) {
			continue
		}
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return "", err
		}
		place, err := withoutLinks(folder) // It can be a link itself.
		if err != nil {
			return "", err
		}
		if !isClosedForAgents(place) {
			return place, nil
		}
	}
	return "", ErrNoRepairsFolder
}

// DeleteRepairsFolder deletes the copies in each place where they can be.
func DeleteRepairsFolder(data string) error {
	var err error
	for _, folder := range repairsFolders(data) {
		err = errors.Join(err, os.RemoveAll(folder))
	}
	return err
}

// repairsFolders are the places for the copies, the usual one first.
func repairsFolders(data string) []string {
	folders := []string{filepath.Join(data, repairsFolder)}
	if cache, err := os.UserCacheDir(); err == nil {
		if place, err := withoutLinks(data); err == nil {
			data = place
		}
		sum := sha256.Sum256([]byte(data)) // Another Continua has another folder.
		folders = append(folders, filepath.Join(cache, "continua-repairs-"+hex.EncodeToString(sum[:6])))
	}
	return folders
}

func withoutLinks(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

func isClosedForAgents(path string) bool {
	path = strings.ToLower(filepath.ToSlash(path)) + "/" // Most Macs don't tell .Claude from .claude.
	return slices.ContainsFunc(closedForAgents, func(name string) bool { return strings.Contains(path, "/"+name+"/") })
}
