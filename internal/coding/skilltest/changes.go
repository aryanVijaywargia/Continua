package skilltest

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SmallChange is a commit of the project that an agent can do again: from the project as it was before it, with its text as
// the request.
type SmallChange struct {
	ID, Parent string
	At         time.Time
	// Text is that of the commit, without who made it and other notes at its end.
	Text string
	// HasTest is true when it changed a test too, so that a check can say something about the work.
	HasTest bool
}

const (
	mostChangeFiles, fewestChangeLines, mostChangeLines = 8, 3, 200
	// longestChangeText leaves out a commit with a whole story of what was done, and fewestChangeWords one such as "Fix it".
	longestChangeText, fewestChangeWords = 3000, 4
	// oldestChange and mostChanges keep the search short.
	oldestChange, mostChanges = "--since=180 days ago", "--max-count=500"
)

var (
	testFile = regexp.MustCompile(`(?i)(^|/)(tests?|__tests__|specs?)/|_test\.|\.(test|spec)\.|(^|/)test_`)
	madeFile = regexp.MustCompile(`(?i)(^|/)(vendor|node_modules|dist|build|gen|generated)/|[._]gen\.|\.min\.|lock`)
	// changeNote is a line at the end of a commit that says nothing about the work.
	changeNote = regexp.MustCompile(`(?i)^([a-z]+(-[a-z]+)+: .*|(refs?|closes|fixes|resolves):? #\d+\.?|.*generated with.*|https?://\S+|-+)$`)
	changeRef  = regexp.MustCompile(`\s*\(#\d+\)$`)
	// automatic is the start of a commit that no person would ask for in these words.
	automatic = regexp.MustCompile(`(?i)^(merge|revert|bump|release|wip|fixup!|squash!|amend!|(chore|build)\(deps|v?\d+\.\d+)`)
)

// SmallChanges are the small commits of the project that changed code, the newest first: on what is checked out, and on the
// main branch as it was last fetched. It loads nothing.
func SmallChanges(ctx context.Context, project string) ([]SmallChange, error) {
	from := []string{"HEAD"}
	for _, name := range []string{"refs/remotes/origin/HEAD", "refs/remotes/origin/main", "refs/remotes/origin/master"} {
		if _, err := git(ctx, project, "rev-parse", "--verify", "--quiet", name+"^{commit}"); err == nil {
			from = append(from, name)
			break
		}
	}
	// A repository can lack old files, and Git would load them from the internet.
	args := append([]string{
		"log", "--no-merges", "--no-ext-diff", "--no-textconv", "--no-show-signature", "--no-color", "--numstat", mostChanges, oldestChange,
		"--format=%x00%H%x00%P%x00%ct%x00%B%x00",
	}, from...)
	cmd := gitCommand(ctx, project, append(args, "--")...)
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("look for small commits: %w", err)
	}
	var changes []SmallChange
	const id, parents, at, message, files, all = 0, 1, 2, 3, 4, 5
	parts := strings.Split(string(out), "\x00")
	for one := range slices.Chunk(parts[1:], all) { // No message has a zero in it.
		if len(one) < all || one[parents] == "" { // The first commit of a project has nothing before it.
			continue
		}
		seconds, err := strconv.ParseInt(one[at], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("read the time of a commit: %w", err)
		}
		text := changeText(one[message])
		isSmall, hasTest := smallFiles(one[files])
		if text != "" && isSmall {
			changes = append(changes, SmallChange{ID: one[id], Parent: one[parents], At: time.Unix(seconds, 0), Text: text, HasTest: hasTest})
		}
	}
	return changes, nil
}

// ChangeText is SmallChange.Text of one commit, or "" when it is not there any more.
func ChangeText(ctx context.Context, project, id string) string {
	if !commitID.MatchString(id) {
		return ""
	}
	text, err := git(ctx, project, "log", "-1", "--no-show-signature", "--no-color", "--format=%B", id, "--")
	if err != nil {
		return ""
	}
	return changeText(string(text))
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// changeText is what a commit says about the work, or "" when that is not enough or holds a key.
func changeText(message string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n")), "\n")
	for len(lines) > 1 && (strings.TrimSpace(lines[len(lines)-1]) == "" || changeNote.MatchString(strings.TrimSpace(lines[len(lines)-1]))) {
		lines = lines[:len(lines)-1]
	}
	lines[0] = changeRef.ReplaceAllString(strings.TrimSpace(lines[0]), "")
	text := strings.Join(lines, "\n")
	if len(strings.Fields(lines[0])) < fewestChangeWords || automatic.MatchString(lines[0]) || len(text) > longestChangeText ||
		!bytes.Equal(withoutKeys(withoutTokens([]byte(text))), []byte(text)) {
		return ""
	}
	return text
}

// smallFiles reads the numbers of `git log --numstat`.
func smallFiles(numbers string) (isSmall, hasTest bool) {
	files, tests, size := 0, 0, 0
	for line := range strings.Lines(numbers) {
		parts := strings.SplitN(strings.TrimSpace(line), "\t", 3)
		if len(parts) != 3 || !code.MatchString(parts[2]) || madeFile.MatchString(parts[2]) {
			continue
		}
		added, _ := strconv.Atoi(parts[0])
		gone, _ := strconv.Atoi(parts[1])
		size += added + gone
		files++
		if testFile.MatchString(parts[2]) {
			tests++
		}
	}
	return files > tests && files <= mostChangeFiles && size >= fewestChangeLines && size <= mostChangeLines, tests > 0
}
