package answers

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// switchOffSkills switches off the skills with these names wherever they are, whether or not a session uses them.
// A skill that several agents or projects have gets a result for each place.
func switchOffSkills(ctx context.Context, db *coding.DB, scope *SetupScope, names []string) ([]SetupResult, error) {
	c, err := cleanUp(ctx, db, scope, agentsetup.ReadSkills)
	if err != nil {
		return nil, err
	}
	suggested := c.Items
	c.Items = nil
	results := make([]SetupResult, 0, len(names))
	for _, name := range names {
		before := len(results)
		problem := "It is not there any more. Look again."
		done := func(item *SetupItem) {
			change, err := item.do(ctx, db, SwitchOff)
			results = append(results, item.result(name, SwitchOff, change, err))
		}
		for i := range suggested {
			if item := &suggested[i]; item.Kind == KindPlugin && agentsetup.IsOfPlugin(item.Name, agentlog.Skill, name) {
				done(item)
			}
		}
		for i := range c.setup.Items {
			item := &c.setup.Items[i]
			switch {
			case item.Kind != agentlog.Skill || item.Name != name:
			case item.IsOff, item.Off != nil && errors.Is(item.Off.Try(), agentsetup.ErrAlready): // Two places can share one setting.
				problem = whyNot(agentsetup.ErrAlready)
			default:
				habit := ""
				if at := slices.IndexFunc(suggested, func(s SetupItem) bool { return s.Kind == string(item.Kind) && s.Agent == item.Agent && s.Name == name }); at >= 0 {
					habit = suggested[at].habit
				}
				added := c.add(item, item.Off, "", "", habit)
				if added == nil {
					continue
				}
				if added.ByHand != "" {
					results = append(results, SetupResult{ID: name, Name: name, Problem: added.ByHand})
					continue
				}
				done(added)
			}
		}
		if len(results) > before {
			continue
		}
		switch plugin := c.setup.PluginOf(agentlog.Skill, name); {
		case plugin != nil && !plugin.IsOff:
			problem = fmt.Sprintf("It came with the plugin %s, and only the whole plugin can go. Type /plugin in Claude Code to switch it off.", command(plugin.Name))
		case slices.ContainsFunc(c.setup.Commands, func(item agentsetup.Item) bool { return item.Name == name }): //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			problem = "It is a command file, and Claude Code has no switch for one. Delete the file when you do not need it."
		}
		results = append(results, SetupResult{ID: name, Name: name, Problem: problem})
	}
	return results, nil
}

// AddLines writes what these claims or findings say into the instruction file of their project. Those with the same
// text for the same file get one line and one change. wasShown reports whether the user saw this text, which can be
// another one since: an agent can write a new line. Nil is for all texts.
func AddLines(ctx context.Context, db *coding.DB, scope *SetupScope, ids []string, wasShown func(text string) bool) ([]SetupResult, error) {
	claims, err := Claims(ctx, db, scope, &coding.Filter{})
	if err != nil {
		return nil, err
	}
	decided, err := Decided(ctx, db, &coding.Filter{})
	if err != nil {
		return nil, err
	}
	claims = append(claims, decided...)
	type line struct{ file, text string }
	results := make([]SetupResult, len(ids))
	changes := map[line]*coding.SetupChange{}
	lines := make([]line, len(ids))
	var order []line
	for i, id := range ids {
		results[i] = SetupResult{ID: id, Problem: "It is not there any more. Look again."}
		at := slices.IndexFunc(claims, func(c Claim) bool { return c.ID == id || SubjectID(c.ID) == id }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
		if at < 0 {
			continue
		}
		claim, err := Pick(claims, claims[at].ID) // With the change of its group.
		if err != nil {
			return nil, err
		}
		results[i].Name = claim.About()
		project, file := instructionsFor(claim, scope)
		if !claim.hasLine() || file == "" {
			results[i].Problem = "Continua does not know the file for it, so copy the text."
			continue
		}
		if wasShown != nil && !wasShown(claim.Change) {
			results[i].Problem = "The text is another one now. Look at it again."
			continue
		}
		key := line{file, claim.Change}
		lines[i] = key
		if changes[key] == nil {
			changes[key] = &coding.SetupChange{
				Item: setupID(KindAdvice, file, claim.Change), Agent: claim.Agent, Kind: KindAdvice, Name: claim.Change, Project: project,
				Edit: agentsetup.Advice(project, file, claim.Change),
			}
			order = append(order, key)
		}
		// The page of a finding and that of its claim have different ids for the same subject.
		if subjects := strings.Fields(changes[key].Subject); !slices.Contains(subjects, SubjectID(claim.ID)) {
			changes[key].Subject = strings.Join(append(subjects, SubjectID(claim.ID)), " ")
		}
	}
	for _, key := range order {
		change, err := db.SwitchOff(ctx, changes[key])
		problem := whyNot(err)
		if errors.Is(err, agentsetup.ErrAlready) {
			problem = fmt.Sprintf("%s has this sentence already.", filepath.Base(key.file))
		}
		for i := range results {
			if lines[i] == key {
				results[i].Problem, results[i].Change = problem, change
			}
		}
	}
	return results, nil
}

// hasLine reports whether Change is a line for the instruction file, and not a task for somebody.
func (c *Claim) hasLine() bool {
	return c.Where != "" && c.Change != ""
}

// LineFile is the instruction file that a line goes into.
type LineFile struct {
	// Path is "" when Continua can't write the line.
	Path string
	// IsNew is true when Continua makes the file.
	IsNew bool
	// Checkout is there when the line does not reach every working copy of the project at once.
	Checkout *coding.Checkout
}

// FileFor returns the file that AddLines writes the change of the claim into. scope has all projects.
func (scope *SetupScope) FileFor(ctx context.Context, claim *Claim) LineFile {
	if !claim.hasLine() {
		return LineFile{}
	}
	project, file := instructionsFor(claim, scope)
	if file == "" {
		return LineFile{}
	}
	edit := agentsetup.Advice(project, file, claim.Change)
	if edit.Try() != nil { // Such as for a link to another place, or a line that is there.
		return LineFile{}
	}
	_, err := os.Stat(file)
	return LineFile{Path: edit.Target(), IsNew: errors.Is(err, fs.ErrNotExist), Checkout: scope.checkoutOf(ctx, project, edit.Target())}
}

// checkoutsFor is how long a page waits for what Git says about all its files.
const checkoutsFor = 2 * time.Second

// checkoutOf returns nil when the file is in no project, and when Git ignores it: then no commit takes it anywhere.
func (scope *SetupScope) checkoutOf(ctx context.Context, project, file string) *coding.Checkout {
	if project == "" {
		return nil
	}
	checkout, known := scope.checkouts[file]
	if known {
		return checkout
	}
	if scope.checkouts == nil {
		scope.checkouts, scope.checkoutsUntil = map[string]*coding.Checkout{}, time.Now().Add(checkoutsFor)
	}
	ctx, cancel := context.WithDeadline(ctx, scope.checkoutsUntil)
	defer cancel()
	if checkout = coding.CheckoutOf(ctx, project, file); checkout != nil && !agentsetup.CanCommit(ctx, file) {
		checkout = nil
	}
	scope.checkouts[file] = checkout
	return checkout
}

// FileForFinding is FileFor for the change of a finding.
func (scope *SetupScope) FileForFinding(ctx context.Context, f *coding.Finding) LineFile {
	if f.Review.Verdict == "wrong" {
		return LineFile{}
	}
	return scope.FileFor(ctx, &Claim{Agent: f.Agent, Repository: f.Repository, Change: f.Change, Where: InstructionFile(f.Agent)})
}

// instructionsFor returns the file with the instructions for all that the claim is about. The file is "" when
// Continua may not change that project, or does not know where the agent looks.
func instructionsFor(claim *Claim, scope *SetupScope) (project, file string) {
	if claim.Setup {
		folder := ""
		switch {
		case scope.Places == nil:
		case claim.Agent == agentlog.ClaudeCode:
			folder = scope.Places.ClaudeFolder
		case claim.Agent == agentlog.Codex:
			folder = scope.Places.CodexFolder
		}
		if folder == "" {
			return "", ""
		}
		return "", filepath.Join(folder, InstructionFile(claim.Agent))
	}
	at := slices.IndexFunc(scope.Projects, func(p coding.Repository) bool { return p.ID == claim.Repository.ID })
	if at < 0 || coding.IsChats(scope.Projects[at].Path) { // Chats without a project have no instructions of their own.
		return "", ""
	}
	project = scope.Projects[at].Path
	name := InstructionFile(claim.Agent)
	file = filepath.Join(project, name)
	if claim.Agent == agentlog.ClaudeCode { // It reads both, and most projects have only one.
		other := filepath.Join(project, ".claude", name)
		if _, err := os.Stat(file); err != nil {
			if _, err := os.Stat(other); err == nil {
				file = other
			}
		}
	}
	return project, file
}
