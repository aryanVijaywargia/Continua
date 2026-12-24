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
	// Files are those with code that it changed. Their names have slashes.
	Files []string
}

const (
	mostChangeFiles, fewestChangeLines, mostChangeLines = 8, 3, 200
	// longestChangeText leaves out a commit with a whole story of what was done, and fewestChangeWords one such as "Fix it".
	longestChangeText, fewestChangeWords = 3000, 4
	// mostLines also counts the texts and data that came with the code.
	mostLines = 400
	// oldestChange and mostChanges keep the search short.
	oldestChange, mostChanges = "--since=180 days ago", "--max-count=200"
)

var (
	testFile = regexp.MustCompile(`(?i)(^|/)(tests?|__tests__|specs?)/|_test\.|\.(test|spec)\.|(^|/)test_`)
	// madeFile is one that no person writes: a package, what a tool made, or a list of the versions of packages.
	madeFile = regexp.MustCompile(`(?i)(^|/)(vendor|node_modules|dist|build|gen|generated)/|[._]gen\.|\.min\.|[-.]lock(b|file|\.json|\.ya?ml)?$|(^|/)go\.(work\.)?sum$`)
	// changeNote is a line of a commit that says nothing about the work. A squash has them after each part.
	changeNote = regexp.MustCompile(`(?i)^([a-z]+(-[a-z]+)*-(by|id|ids|on|session|sha|link|url): .*|(refs?|part of|closes|fixes|resolves):? #\d+((,| and|, and) #\d+)*\.?|.*generated with.*|https?://\S+|-+)$`)
	changeRef  = regexp.MustCompile(`\s*\(#\d+\)$`)
	// noTask is in the first line of a commit that no person would ask for in these words, or that needs a text from elsewhere.
	noTask = regexp.MustCompile(`(?i)^([a-z]+(\([^)]*\))?!?: *)?(merge (branch|tag|commit) '|merge pull request|merge remote-tracking|(revert|reapply|reland) ("|the |to |commit )|bump( the)?( .*)? (versions?|from|to v?\d)\b|(release|publish|prepare)( the)?( version| release)? v?\d|\[?(wip|draft)\b|(fixup|squash|amend)!|v?\d+\.\d+(\.\d+)?$)` +
		`|^(chore|build|fix)\(deps|\b(address|apply|fix|resolve|repair|handle)\b.*\b(review|feedback|(pr|review) comments)\b|\bfrom the (other|another) repo(sitory)?\b|^cherry-pick\b`)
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
	out, err := git(ctx, project, append(append([]string{
		"log", "--no-merges", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-show-signature", "--no-color", "--numstat", mostChanges, oldestChange,
		"--format=%x00%H%x00%P%x00%ct%x00%B%x00",
	}, from...), "--")...)
	if err != nil {
		return nil, fmt.Errorf("look for small commits: %w", err)
	}
	var changes []SmallChange
	const id, parents, at, message, numbers, all = 0, 1, 2, 3, 4, 5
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
		files, hasTest := smallFiles(one[numbers])
		if text != "" && len(files) > 0 {
			changes = append(changes, SmallChange{ID: one[id], Parent: one[parents], At: time.Unix(seconds, 0), Text: text, HasTest: hasTest, Files: files})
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

// IsCommit reports whether an id, or the start of one, is that of a commit in the project.
func IsCommit(ctx context.Context, project, id string) bool {
	if !shortID.MatchString(id) {
		return false
	}
	_, err := git(ctx, project, "rev-parse", "--verify", "--quiet", id+"^{commit}")
	return err == nil
}

var shortID = regexp.MustCompile(`(?i)^[0-9a-f]{7,64}$`)

var commitID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// changeText is what a commit says about the work, or "" when that is not enough or holds a key.
func changeText(message string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n")), "\n")
	lines[0] = changeRef.ReplaceAllString(strings.TrimSpace(lines[0]), "")
	rest := slices.DeleteFunc(lines[1:], func(line string) bool { return changeNote.MatchString(strings.TrimSpace(line)) })
	text := strings.TrimSpace(lines[0] + "\n" + strings.Join(rest, "\n"))
	if len(strings.Fields(lines[0])) < fewestChangeWords || noTask.MatchString(lines[0]) || len(text) > longestChangeText ||
		!bytes.Equal(withoutKeys(withoutTokens([]byte(text))), []byte(text)) {
		return ""
	}
	return text
}

// smallFiles reads the numbers of `git log --numstat`. It gives the files with code, or none when the commit is not small.
func smallFiles(numbers string) (files []string, hasTest bool) {
	tests, size, all := 0, 0, 0
	for line := range strings.Lines(numbers) {
		parts := strings.SplitN(strings.TrimSpace(line), "\t", 3)
		if len(parts) != 3 || madeFile.MatchString(parts[2]) {
			continue
		}
		added, err := strconv.Atoi(parts[0])
		if err != nil { // A picture or another file that is no text, which nobody can make from the words of the commit.
			return nil, false
		}
		gone, _ := strconv.Atoi(parts[1])
		all += added + gone
		if !code.MatchString(parts[2]) {
			continue
		}
		size += added + gone
		files = append(files, parts[2])
		if testFile.MatchString(parts[2]) {
			tests++
		}
	}
	if len(files) == tests || len(files) > mostChangeFiles || size < fewestChangeLines || size > mostChangeLines || all > mostLines {
		return nil, false
	}
	return files, tests > 0
}
