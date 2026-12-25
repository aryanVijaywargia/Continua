package agentsetup

import (
	"cmp"
	"context"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/ai/redact"
)

const (
	sharedName = "AGENTS.md"
	claudeName = "CLAUDE.md"
	// OnlyClaude is above the rules that stay in CLAUDE.md beside the import of AGENTS.md.
	OnlyClaude = "Only for Claude Code"
	// forAll is above that import, at the end of the file.
	forAll = "For all agents"
	// notClaude is above the rules that Claude Code leaves out, when there are several others.
	notClaude = "Not for Claude Code"
	// maxInstructions is how long a file can be that Continua takes apart. Longer ones are no rules for an agent.
	maxInstructions = 1 << 20
	// codexReads is how much of all AGENTS.md files together Codex reads without another setting.
	codexReads = 32 << 10
)

// ReadsShared are the agents that read AGENTS.md, and of which their documentation says so.
var ReadsShared = []agentlog.Agent{agentlog.Codex, agentlog.OpenCode, agentlog.Antigravity}

// SharedState is how the instructions of a project reach its agents.
type SharedState string

// The states. Without a file with rules there is none.
const (
	// NoRules is for a project without a file with rules.
	NoRules SharedState = "no_rules"
	// SharedByTool is for a project whose files another tool writes.
	SharedByTool SharedState = "tool"
	// SharedAlready is for one text that all agents read.
	SharedAlready SharedState = "shared"
	// SharedOnce is for one that Continua shared, and that has new rules only for Claude Code since.
	SharedOnce SharedState = "drifted"
	// OnlyClaudeFile, OnlySharedFile and TwoFiles say which files have the rules.
	OnlyClaudeFile SharedState = "only_claude"
	OnlySharedFile SharedState = "only_shared"
	TwoFiles       SharedState = "two_files"
	// SharedGone is for a CLAUDE.md that loads an AGENTS.md that is not there.
	SharedGone SharedState = "gone"
)

// Place says which agents follow a rule.
type Place string

// The places. PlaceOthers is for all but Claude Code, which reads the rule too but sees that it is not for it.
const (
	PlaceAll    Place = "all"
	PlaceClaude Place = "claude"
	PlaceOthers Place = "others"
)

// Because is why a rule has its place, or why it stays there.
type Because string

// The reasons. A rule with one of the first two cannot move.
const (
	BecauseSecret  Because = "secret"
	BecauseManaged Because = "managed"
	BecauseImport  Because = "import"
	BecauseClaude  Because = "names_claude"
	BecauseOther   Because = "names_other"
	// BecauseLearned is for what Continua added after a suggestion about the sessions of Claude Code.
	BecauseLearned Because = "learned"
)

// SharedRule is one rule of the instructions.
type SharedRule struct {
	ID string
	// Section has the headings above it.
	Section, Text string
	// InClaude and InShared say which files have it.
	InClaude, InShared bool
	// Place is what Continua suggests, and Because why.
	Place   Place
	Because Because
	IsFixed bool
	// InDoubt is true when Continua can't tell who the rule is for, so the user has to choose its place.
	InDoubt bool
	// HasSecret is true for one with a key or a password in it, or a part of one.
	HasSecret bool

	inClaude, inShared int
}

// RulePair is two rules of different files that the user's agent found.
type RulePair struct {
	Claude, Shared string
	Kind           PairKind
	// More is the one of two rules of PairSame that asks for something beside it, or "". With PickBoth, each of them does.
	More Pick
	Why  string
}

// RuleSides are rules of the two files that are about the same thing, so the user picks one side. A side has several
// rules when a file says the same thing in more than one place, and each of them contradicts one of the other side.
type RuleSides struct {
	Claude, Shared []string
	// Kind, More and Why are what the user's agent says about them. Without it, two rules are alike.
	Kind PairKind
	More Pick
	Why  []string
}

// PairKind is how two rules stand to each other.
type PairKind string

// The kinds. No agent can follow both rules of PairAgainst, and one of PairSame is enough.
const (
	PairAgainst PairKind = "against"
	PairSame    PairKind = "same"
)

// ID is what a choice knows it by. With another rule on a side, it is another one.
func (s *RuleSides) ID() string { return strings.Join(slices.Concat(s.Claude, s.Shared), "-") }

// Trouble is why Continua does not change the files.
type Trouble string

// The troubles.
const (
	// TroubleOverride is for a project with a file that Codex reads in the place of AGENTS.md.
	TroubleOverride Trouble = "override"
	TroubleLink     Trouble = "link"
	TroubleForm     Trouble = "form"
	// TroubleSecret is for a key in a heading, which goes where the rules below it go.
	TroubleSecret Trouble = "secret"
)

// Instructions are the rules of a project, for all its agents.
type Instructions struct {
	State SharedState
	// Tool is the name of the other tool.
	Tool string
	// ClaudeFile is where Claude Code reads its rules, or would, and SharedFile where the others do.
	ClaudeFile, SharedFile string
	Rules                  []SharedRule
	Pairs                  []RuleSides
	// Found are the pairs of the user's agent that count.
	Found []RulePair
	// Apart is how many pairs of Found are no choice, because each rule says something more and so both stay. LeftOut is how
	// many others of PairSame are not in Pairs. Their rules stay too, unless a pick of another pair takes one out.
	Apart, LeftOut int
	Trouble        Trouble
	// alike are two rules with nearly the same words that are no pair, because one of them contradicts another rule.
	alike []AlikeRules

	project        string
	others         string
	claude, shared *string
	claudeDoc      *document
	sharedDoc      *document
	hasImport      bool
	// hasOwnName is true when the title of CLAUDE.md is a heading in the shared file.
	hasOwnName    bool
	claudeSecrets map[int]bool
	sharedSecrets map[int]bool
}

// ShareWith is what ReadInstructions needs to know beside the files.
type ShareWith struct {
	// Agents are those that work in the project.
	Agents []agentlog.Agent
	// ClaudeReadsShared is true when the version of Claude Code reads an AGENTS.md without a CLAUDE.md.
	ClaudeReadsShared bool
	// Last is the CLAUDE.md that Continua wrote, or nil. A rule that came later may be meant for all.
	Last *string
	// Advice are the lines that Continua added to CLAUDE.md after a suggestion.
	Advice []string
	// Found are the pairs that the user's agent found. Those with a rule that is another one now do not count.
	Found []RulePair
}

var (
	// toolFiles are what tools that share a setup between agents leave in a project.
	toolFiles = []struct{ path, name string }{
		{".agents/agentsync.toml", "agentsync"}, {".rulesync", "rulesync"}, {"rulesync.jsonc", "rulesync"}, {".ruler/ruler.toml", "Ruler"},
	}
	// namesClaude and namesOther are what only one agent can do something with, and maybeClaude what others can have too,
	// under the same name or another one.
	namesClaude = regexp.MustCompile(`(?i)\bclaude code\b|\.claude/|\bCLAUDE(\.local)?\.md\b|\b(Task|TodoWrite|WebFetch|ExitPlanMode|AskUserQuestion) tool\b`)
	maybeClaude = regexp.MustCompile(`(?i)\bmcp__\w|\bplan mode\b|\bsub-?agents?\b|\bslash commands?\b`)
	namesOther  = regexp.MustCompile(`(?i)\bcodex\b|\bapply_patch\b|\bopencode\b|\bantigravity\b|\.codex/|\.opencode/`)
	// aFile is the name of a file or a folder. A word in it, as in `docs/subagents.md`, says nothing about an agent.
	aFile  = regexp.MustCompile(`[\w.~-]*/[\w./~*<>{}-]*|\b[\w-]+\.\w{1,5}\b`)
	noFile = regexp.MustCompile(`(?i)^(e\.g|i\.e|\w+\.js|v?\d+\.\d+)$`)
)

// ReadInstructions reads the rules of a project.
func ReadInstructions(places *Places, project string, with *ShareWith) *Instructions {
	for _, tool := range toolFiles {
		if _, err := os.Lstat(filepath.Join(project, filepath.FromSlash(tool.path))); err == nil {
			return &Instructions{State: SharedByTool, Tool: tool.name, project: project}
		}
	}
	in := &Instructions{project: project, SharedFile: filepath.Join(project, sharedName), ClaudeFile: claudeFileOf(project), others: nameOfOthers(with.Agents)}
	in.claude, in.shared = in.read(in.ClaudeFile), in.read(in.SharedFile)
	switch {
	case in.claude == nil && in.shared == nil:
		in.State = TwoFiles
		if in.Trouble == "" {
			in.State = NoRules
		}
		return in
	case in.claude != nil && in.shared != nil && sameFile(in.ClaudeFile, in.SharedFile):
		in.State, in.Trouble = SharedAlready, "" // One is a link to the other.
		in.claude = nil
	case in.shared == nil && !needsShared(places, project, with.Agents):
		in.State = SharedAlready
	}
	if in.State == "" && slices.Contains(with.Agents, agentlog.Codex) {
		if _, err := os.Lstat(filepath.Join(project, "AGENTS.override.md")); err == nil {
			in.Trouble = TroubleOverride
		}
	}
	in.claudeDoc, in.sharedDoc = readDocument("claude", valueOf(in.claude)), readDocument("shared", valueOf(in.shared))
	if in.State != SharedAlready && (in.claudeDoc.isOdd || in.sharedDoc.isOdd) {
		in.Trouble = TroubleForm
	}
	in.findImport()
	in.findRules(with)
	in.findPairs(with.Found)
	in.settle(project, with)
	return in
}

func valueOf(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// claudeFileOf returns the CLAUDE.md of a project: the one at the top, if not only .claude has one.
func claudeFileOf(project string) string {
	file, other := filepath.Join(project, claudeName), filepath.Join(project, ".claude", claudeName)
	if _, err := os.Lstat(file); err != nil {
		if _, err := os.Lstat(other); err == nil {
			return other
		}
	}
	return file
}

// read returns the text of an instruction file, or nil without one. A file that Continua can't change is a Trouble.
func (in *Instructions) read(file string) *string {
	info, err := os.Lstat(file)
	if err != nil {
		return nil
	}
	if !info.Mode().IsRegular() || !IsInside(in.project, file) {
		in.Trouble = TroubleLink
		if !IsInside(in.project, file) {
			return nil // The text of another place is not for this project.
		}
	}
	data := textAt(file)
	if len(data) > maxInstructions || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		in.Trouble = TroubleForm
		return nil
	}
	text := string(data)
	return &text
}

// needsShared reports whether an agent gets no rules without an AGENTS.md.
func needsShared(places *Places, project string, agents []agentlog.Agent) bool {
	return slices.ContainsFunc(agents, func(agent agentlog.Agent) bool {
		switch agent {
		case agentlog.Codex: // A setting can name more files to look for.
			return !slices.Contains(codexNames(places, project), claudeName)
		case agentlog.Antigravity:
			return true
		default: // OpenCode reads CLAUDE.md without an AGENTS.md.
			return false
		}
	})
}

func codexNames(places *Places, project string) []string {
	names := codexConfigAt(filepath.Join(project, ".codex", "config.toml")).Fallbacks
	if places != nil && places.CodexFolder != "" {
		names = append(names, codexConfigAt(filepath.Join(places.CodexFolder, "config.toml")).Fallbacks...)
	}
	return names
}

// nameOfOthers is the heading above the rules that are not for Claude Code.
func nameOfOthers(agents []agentlog.Agent) string {
	var names []string
	for _, agent := range agents {
		if slices.Contains(ReadsShared, agent) {
			names = append(names, agent.Name())
		}
	}
	if len(names) == 1 {
		return "Only for " + names[0]
	}
	return notClaude
}

// findImport marks the lines of CLAUDE.md that load AGENTS.md.
func (in *Instructions) findImport() {
	for i := range in.claudeDoc.pieces {
		p := &in.claudeDoc.pieces[i]
		if p.kind == aRule && in.loadsShared(p.text) {
			in.hasImport = true
			if loadsOnly.MatchString(p.same) {
				p.kind = anImport // Else it says something beside it.
			}
		}
	}
	if in.claude != nil && in.shared != nil && !in.hasImport { // The import takes the place of what only names the other file.
		for i := range in.claudeDoc.pieces {
			if p := &in.claudeDoc.pieces[i]; p.kind == aRule && namesShared.MatchString(p.same) {
				p.kind = anImport
			}
		}
		for i := range in.sharedDoc.pieces {
			if p := &in.sharedDoc.pieces[i]; p.kind == aRule && namesClaudeFile.MatchString(p.same) {
				p.kind = anImport
			}
		}
	}
	in.keepName()
	for _, d := range []*document{in.claudeDoc, in.sharedDoc} {
		for i := range d.pieces {
			d.pieces[i].path = withoutTitles(d.pieces[i].path, forAll)
		}
	}
}

// keepName puts the title of CLAUDE.md into its paths when the other file has one about something else, such as
// "Backend rules" and "Frontend rules". A rule would lose what it is about.
func (in *Instructions) keepName() {
	mine, other := in.claudeDoc.name, in.sharedDoc.name
	if in.claude == nil || in.shared == nil || mine == nil || other == nil {
		return
	}
	project := wordsOf(strings.ToLower(filepath.Base(in.project)))
	left := func(text string) map[string]bool {
		words := wordsOf(strings.ToLower(text))
		maps.DeleteFunc(words, func(word string, _ bool) bool { return project[word] || noScope.MatchString(word) })
		return words
	}
	a, b := left(mine.text), left(other.text)
	isIn := func(a, b map[string]bool) bool {
		for word := range a {
			if !b[word] {
				return false
			}
		}
		return true
	}
	if isIn(a, b) || isIn(b, a) {
		return
	}
	in.hasOwnName = true
	for i := range in.claudeDoc.pieces {
		p := &in.claudeDoc.pieces[i]
		p.path = append([]title{mine.title}, p.path...)
	}
}

func (in *Instructions) loadsShared(text string) bool {
	return slices.ContainsFunc(imports.FindAllStringSubmatch(inCode.ReplaceAllString(withoutCode(text), ""), -1), func(m []string) bool {
		return filepath.Join(filepath.Dir(in.ClaudeFile), filepath.FromSlash(strings.TrimRight(m[1], ".,;:!?)"))) == in.SharedFile
	})
}

// withoutTitles takes headings that only say who follows the rules out of a path. Those below them move up.
func withoutTitles(path []title, names ...string) []title {
	left, up := make([]title, 0, len(path)), 0
	for _, one := range path {
		if slices.ContainsFunc(names, one.is) {
			up++
			continue
		}
		left = append(left, title{max(one.level-up, 1), one.text})
	}
	return left
}

// withoutCode is a text without its blocks of code.
func withoutCode(text string) string {
	lines := strings.SplitAfter(text, "\n")
	for i, isHidden := range hiddenIn(lines) {
		if isHidden {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "")
}

func (in *Instructions) findRules(with *ShareWith) {
	known := map[string]bool{}
	if with.Last != nil {
		last := readDocument("claude", *with.Last)
		for i := range last.pieces {
			known[last.pieces[i].same] = true
		}
	}
	type key struct{ section, same string }
	of := func(p *piece) key { return key{strings.ToLower(sectionOf(p.path)), p.same} }
	inShared := map[key][]int{}
	for i := range in.sharedDoc.pieces {
		if p := &in.sharedDoc.pieces[i]; p.kind == aRule || p.kind == aManaged {
			inShared[of(p)] = append(inShared[of(p)], i)
		}
	}
	taken := map[int]bool{}
	in.claudeSecrets, in.sharedSecrets = secretsIn(in.claudeDoc), secretsIn(in.sharedDoc)
	if in.claudeSecrets[aTitle] {
		in.Trouble = TroubleSecret
	}
	advice := map[string]bool{}
	for _, line := range with.Advice {
		advice[sameText(line)] = true
	}
	for i := range in.claudeDoc.pieces {
		p := &in.claudeDoc.pieces[i]
		if p.kind != aRule && p.kind != aManaged {
			continue
		}
		rule := ruleOf(p)
		rule.HasSecret = in.claudeSecrets[i]
		rule.InClaude, rule.inClaude, rule.inShared = true, i, -1
		if at := inShared[of(p)]; len(at) > 0 {
			rule.InShared, rule.inShared, inShared[of(p)] = true, at[0], at[1:]
			taken[at[0]] = true
			rule.Place = PlaceAll
			if p.kind == aManaged { // The program would write it again.
				rule.Place, rule.IsFixed, rule.Because = PlaceClaude, true, BecauseManaged
			}
			in.Rules = append(in.Rules, rule)
			continue
		}
		rule.Place = PlaceAll
		text := withoutCode(p.text)
		hasHeading := slices.ContainsFunc(p.path, func(t title) bool { return onlyForClaude.MatchString(t.text) })
		isLearned := isBelow(p, learned) && (with.Last == nil || known[p.same] || advice[p.same])
		isDecided := in.hasImport && (with.Last == nil || known[p.same])
		names, inDoubt := isForClaude(p)
		switch {
		case p.kind == aManaged:
			rule.Place, rule.IsFixed, rule.Because = PlaceClaude, true, BecauseManaged
		case in.claudeSecrets[i]:
			rule.Place, rule.IsFixed, rule.Because = PlaceClaude, true, BecauseSecret
		case imports.MatchString(inCode.ReplaceAllString(text, "")) && loadsFile(filepath.Dir(in.ClaudeFile), text):
			rule.Place, rule.Because = PlaceClaude, BecauseImport
			rule.IsFixed = filepath.Dir(in.ClaudeFile) != in.project || in.loadsShared(p.text) // The path in it begins at another folder.
		case names:
			rule.Place, rule.Because = PlaceClaude, BecauseClaude
			rule.InDoubt = inDoubt && !hasHeading && !isLearned && !isDecided
		case hasHeading:
			rule.Place = PlaceClaude // Somebody decided this already.
			if !in.hasImport {
				rule.Because = BecauseClaude
			}
		case isLearned:
			rule.Place, rule.Because = PlaceClaude, BecauseLearned
		case isDecided:
			rule.Place = PlaceClaude // Somebody decided this already.
		}
		in.Rules = append(in.Rules, rule)
	}
	for i := range in.sharedDoc.pieces {
		p := &in.sharedDoc.pieces[i]
		if p.kind != aRule && p.kind != aManaged || taken[i] {
			continue
		}
		rule := ruleOf(p)
		rule.HasSecret = in.sharedSecrets[i]
		rule.InShared, rule.inClaude, rule.inShared, rule.Place = true, -1, i, PlaceAll
		hasHeading := slices.ContainsFunc(p.path, func(t title) bool { return onlyForOthers.MatchString(t.text) })
		names, inDoubt := isForOthers(p)
		switch {
		case slices.ContainsFunc(ownHeadings[1:], func(name string) bool { return isBelow(p, name) }):
			rule.Place, rule.IsFixed = PlaceOthers, true
		case p.kind == aManaged:
			rule.IsFixed, rule.Because, rule.InClaude = true, BecauseManaged, in.hasImport
		case in.hasImport: // Claude Code reads it already.
			rule.InClaude = true
		case hasHeading, names:
			rule.Place, rule.Because, rule.InDoubt = PlaceOthers, BecauseOther, inDoubt && !hasHeading
		}
		in.Rules = append(in.Rules, rule)
	}
}

// isShort is false for a text that can name an agent for many reasons.
func isShort(p *piece) bool {
	const mostWords = 40
	return len(strings.Fields(p.text)) <= mostWords
}

// isForClaude reports whether a rule of CLAUDE.md names something of Claude Code. It is in doubt when other agents can
// have that too, when only a part of a list is about it, or when the rule names another agent as well.
func isForClaude(p *piece) (names, inDoubt bool) {
	if !isShort(p) {
		return false, false
	}
	if namesClaude.MatchString(p.text) {
		return true, namesOther.MatchString(p.text) || isPartly(p, namesClaude)
	}
	names = maybeClaude.MatchString(withoutFiles(p.text))
	return names, names
}

// isForOthers is the same for a rule of AGENTS.md. One that names both sides is for all.
func isForOthers(p *piece) (names, inDoubt bool) {
	names = isShort(p) && namesOther.MatchString(p.text) && !namesClaude.MatchString(p.text)
	return names, names && isPartly(p, namesOther)
}

// isPartly is true for a rule that names several files or has several points, when only some of them are about the agent.
func isPartly(p *piece, name *regexp.Regexp) bool {
	return areSomePoints(p, name) || !name.MatchString(withoutFiles(p.text)) && areSomeFiles(p.text, name)
}

// isFile is false for what only looks like a file: "and/or", "e.g", "Node.js", a version, or an address.
func isFile(text, match string) bool {
	return strings.Contains(text, "`"+match+"`") || strings.Contains(match, ".") && !strings.HasPrefix(match, "//") && !noFile.MatchString(match)
}

func withoutFiles(text string) string {
	return aFile.ReplaceAllStringFunc(text, func(match string) string {
		if isFile(text, match) {
			return " "
		}
		return match
	})
}

func areSomeFiles(text string, name *regexp.Regexp) bool {
	files, named := 0, 0
	for _, file := range aFile.FindAllString(text, -1) {
		if isFile(text, file) {
			files++
			if name.MatchString(file) {
				named++
			}
		}
	}
	return named > 0 && named < files
}

func areSomePoints(p *piece, name *regexp.Regexp) bool {
	lines := strings.Split(strings.TrimSpace(p.text), "\n")
	if len(lines) == 1 || name.MatchString(lines[0]) && !pointLine.MatchString(lines[0]) {
		return false // The sentence above a list is about all of it.
	}
	if p.isPoint {
		if name.MatchString(lines[0]) {
			return false
		}
		lines = lines[1:]
	}
	points, named := 0, 0
	for i, line := range lines {
		if !pointLine.MatchString(line) {
			continue
		}
		end := i + 1
		for end < len(lines) && !pointLine.MatchString(lines[end]) {
			end++
		}
		points++
		if name.MatchString(strings.Join(lines[i:end], "\n")) {
			named++
		}
	}
	return points > 1 && named < points
}

func ruleOf(p *piece) SharedRule {
	return SharedRule{ID: p.id, Section: sectionOf(p.path), Text: strings.TrimRight(p.text, "\n")}
}

var (
	learned = strings.TrimPrefix(AdviceHeading, "## ")
	// onlyForClaude is a heading above rules that are only for Claude Code, also one of the user.
	onlyForClaude = regexp.MustCompile(`(?i)\b(only|specific|just)\b.*\bclaude\b|\bclaude\b.*\b(only|specific)\b|^\W*claude( code)?\W*$`)
	onlyForOthers = regexp.MustCompile(`(?i)^\W*(codex|opencode|antigravity)( cli)?\W*$|\b(codex|opencode|antigravity)[ -](only|specific)\b`)
	// ownHeadings are those that say who follows the rules below them. All but the first are in AGENTS.md. Which one
	// depends on the agents of that time.
	ownHeadings = func() []string {
		names := append(make([]string, 0, 2+len(ReadsShared)), OnlyClaude, notClaude)
		for _, agent := range ReadsShared {
			names = append(names, "Only for "+agent.Name())
		}
		return names
	}()
)

func isBelow(p *piece, heading string) bool {
	return slices.ContainsFunc(p.path, func(t title) bool { return strings.EqualFold(t.text, heading) })
}

var (
	// namesShared and namesClaudeFile are a line that only sends the reader to the other file.
	namesShared     = regexp.MustCompile(`(?i)^(please )?(see|read|follow|use|check|refer to|consult)\b[^.;]{0,60}\bAGENTS\.md\b[^;]{0,80}$`)
	namesClaudeFile = regexp.MustCompile(`(?i)^(please )?(see|read|follow|use|check|refer to|consult)\b[^.;]{0,60}\bCLAUDE\.md\b[^;]{0,80}$`)
	// noScope is a word of a title that says nothing about which part of the project it is about.
	noScope = regexp.MustCompile(`^(claude|claude\.md|code|agents?|agents\.md|md|codex|ai|coding|rules?|guides?|guidelines?|guidance|instructions?|project|repo|repository|notes?|docs?|documentation|overview|conventions?|development|developer|contributing|memory|context|readme|main|general|my|our|the)$`)
)

// aTitle stands for all headings in the numbers of secretsIn.
const aTitle = -1

// secretsIn returns the numbers of the pieces with a key or a password in them. It looks at the whole text, because a
// value can stand below its name.
func secretsIn(d *document) map[int]bool {
	found := map[int]bool{}
	secrets := redact.NewSecrets()
	masked := secrets.Redact(strings.Join(d.lines, ""))
	values := secretValues(d.lines)
	if secrets.Count()+len(values) == 0 {
		return found
	}
	hasSecret := func(from, to int) bool {
		for i := from; i < to; i++ {
			if _, has := values[i]; has {
				return true
			}
		}
		raw := strings.Join(d.lines[from:to], "")
		return !strings.Contains(masked, raw) || countSecrets(raw) > 0
	}
	for i := range d.pieces {
		if hasSecret(d.pieces[i].line, d.pieces[i].end) {
			found[i] = true
		}
	}
	for i := range d.titles {
		if hasSecret(d.titles[i].line, d.titles[i].end) {
			found[aTitle] = true
		}
	}
	return found
}

func countSecrets(text string) int {
	secrets := redact.NewSecrets()
	secrets.Redact(text)
	return secrets.Count() + len(loginsIn(text)) + len(secretValues(strings.SplitAfter(text, "\n")))
}

// loadsFile reports whether Claude Code loads another file for this text.
func loadsFile(folder, text string) bool {
	for _, m := range imports.FindAllStringSubmatch(inCode.ReplaceAllString(text, ""), -1) {
		path := strings.TrimRight(m[1], ".,;:!?)")
		if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "/") {
			return true
		}
		if _, err := os.Stat(filepath.Join(folder, filepath.FromSlash(path))); err == nil {
			return true
		}
	}
	return false
}

const (
	// alike is how much two rules have to share to be about the same thing, and leastAlike how many words.
	alike      = 0.6
	leastAlike = 2
	// mostSame is how many pairs of an agent with the same meaning a person can look through at one time. Without the
	// others, a rule is in the file twice.
	mostSame = 40
)

// smallWords say nothing about what a rule is about.
var smallWords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "to": true, "of": true, "in": true, "on": true, "for": true, "with": true, "is": true,
	"are": true, "be": true, "it": true, "this": true, "that": true, "you": true, "your": true, "before": true, "after": true, "when": true, "if": true,
}

var wordIn = regexp.MustCompile(`[\pL\pN_./-]+`)

func wordsOf(same string) map[string]bool {
	words := map[string]bool{}
	for _, word := range wordIn.FindAllString(strings.ToLower(same), -1) {
		if word = strings.Trim(word, "./-"); word != "" && !smallWords[word] {
			words[word] = true
		}
	}
	return words
}

// findPairs finds the rules of the two files that share most of their words: they say the same, or contradict each
// other, and only a person can tell. The pairs that an agent found come first, and of those the contradictions: each of
// them counts, because a rule that nobody shows would still say the opposite after the user picked one.
func (in *Instructions) findPairs(found []RulePair) {
	if in.hasImport || in.claude == nil || in.shared == nil {
		return
	}
	type candidate struct {
		claude, shared int
		score          float64
	}
	var all []candidate
	words, same := make([]map[string]bool, len(in.Rules)), make([]string, len(in.Rules))
	for i := range in.Rules {
		same[i] = sameWords(withoutSign(in.Rules[i].Text))
		words[i] = wordsOf(same[i])
	}
	for i := range in.Rules {
		mine := &in.Rules[i]
		if !in.isOnlyIn(true, mine) {
			continue
		}
		for j := range in.Rules {
			other := &in.Rules[j]
			if !in.isOnlyIn(false, other) {
				continue
			}
			if same[i] == same[j] && mine.Section == other.Section { // Only the signs in it are others, which can matter.
				all = append(all, candidate{i, j, 1})
				continue
			}
			if score := likeness(words[i], words[j]); score >= alike {
				all = append(all, candidate{i, j, score})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b candidate) int { return cmp.Compare(b.score, a.score) })
	for _, pair := range found {
		if i, j := in.at(pair.Claude), in.at(pair.Shared); i >= 0 && j >= 0 && in.isOnlyIn(true, &in.Rules[i]) && in.isOnlyIn(false, &in.Rules[j]) {
			in.Found = append(in.Found, pair)
		}
	}
	in.Pairs = in.contradictions()
	used := map[string]bool{}
	for _, one := range in.Pairs {
		for _, id := range slices.Concat(one.Claude, one.Shared) {
			used[id] = true
		}
	}
	inContradiction := maps.Clone(used)
	isListed := map[AlikeRules]bool{}
	add := func(pair RulePair) {
		if used[pair.Claude] || used[pair.Shared] {
			return
		}
		used[pair.Claude], used[pair.Shared] = true, true
		isListed[AlikeRules{pair.Claude, pair.Shared}] = true
		one := RuleSides{Claude: []string{pair.Claude}, Shared: []string{pair.Shared}, Kind: pair.Kind, More: pair.More}
		if pair.Why != "" {
			one.Why = []string{pair.Why}
		}
		in.Pairs = append(in.Pairs, one)
	}
	said := map[AlikeRules]RulePair{} // What the agent said about two rules that are the same.
	for _, pair := range in.Found {
		if pair.Kind != PairSame {
			continue
		}
		said[AlikeRules{pair.Claude, pair.Shared}] = pair
		if pair.More != PickBoth && len(isListed) < mostSame { // When both have to stay, nobody has to pick.
			add(pair)
		}
	}
	for _, one := range all {
		pair := RulePair{Claude: in.Rules[one.claude].ID, Shared: in.Rules[one.shared].ID}
		if inContradiction[pair.Claude] != inContradiction[pair.Shared] {
			two := AlikeRules{pair.Claude, pair.Shared}
			if inContradiction[pair.Shared] {
				two = AlikeRules{pair.Shared, pair.Claude}
			}
			in.alike = append(in.alike, two)
		}
		if known, isKnown := said[AlikeRules{pair.Claude, pair.Shared}]; isKnown { // Their words are alike, so the user would ask.
			pair = known
		}
		add(pair)
	}
	for two, pair := range said {
		switch {
		case pair.More != PickBoth && !isListed[two]:
			in.LeftOut++
		case pair.More == PickBoth && !used[pair.Claude] && !used[pair.Shared]:
			in.Apart++
		}
	}
	in.alike = slices.DeleteFunc(in.alike, func(two AlikeRules) bool { return used[two.Other] || in.areSame(two) })
	slices.SortStableFunc(in.Pairs, func(a, b RuleSides) int { //nolint:gocritic // hugeParam: slices.SortStableFunc takes it by value.
		return cmp.Or(-cmpBool(a.Kind == PairAgainst, b.Kind == PairAgainst), cmp.Compare(in.at(a.Claude[0]), in.at(b.Claude[0])))
	})
}

// AlikeRules are the ids of a rule in a contradiction and of one with nearly the same words.
type AlikeRules struct{ Compared, Other string }

// areSame reports whether an agent compared the two and says that they are the same, without a part of its own in each.
func (in *Instructions) areSame(two AlikeRules) bool {
	return slices.ContainsFunc(in.Found, func(pair RulePair) bool {
		isThis := pair.Claude == two.Compared && pair.Shared == two.Other || pair.Shared == two.Compared && pair.Claude == two.Other
		return isThis && pair.More != PickBoth
	})
}

// contradictions puts the pairs of PairAgainst that have a rule in common together. Each rule of a side contradicts one
// of the other side, so nothing goes for a rule that says something else.
func (in *Instructions) contradictions() (all []RuleSides) {
	for _, pair := range in.Found {
		if pair.Kind != PairAgainst {
			continue
		}
		with := RuleSides{Claude: []string{pair.Claude}, Shared: []string{pair.Shared}, Kind: PairAgainst, Why: []string{pair.Why}}
		all = slices.DeleteFunc(all, func(one RuleSides) bool { //nolint:gocritic // hugeParam: slices.DeleteFunc takes it by value.
			if !slices.Contains(one.Claude, pair.Claude) && !slices.Contains(one.Shared, pair.Shared) {
				return false
			}
			with.Claude, with.Shared, with.Why = append(one.Claude, with.Claude...), append(one.Shared, with.Shared...), append(one.Why, with.Why...)
			return true
		})
		all = append(all, with)
	}
	for i := range all {
		one := &all[i]
		for _, side := range []*[]string{&one.Claude, &one.Shared} { // In the order of the files.
			slices.SortFunc(*side, func(a, b string) int { return cmp.Compare(in.at(a), in.at(b)) })
			*side = slices.Compact(*side)
		}
		var why []string
		for _, text := range one.Why {
			if text != "" && !slices.Contains(why, text) {
				why = append(why, text)
			}
		}
		one.Why = why
	}
	return all
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// isOnlyIn reports whether a rule is only in CLAUDE.md, or only in the shared file, and can go to the other one.
func (in *Instructions) isOnlyIn(claude bool, rule *SharedRule) bool {
	if rule.IsFixed || rule.InClaude != claude || rule.InShared == claude {
		return false
	}
	if claude {
		return !in.claudeDoc.pieces[rule.inClaude].isTitle
	}
	return !in.sharedDoc.pieces[rule.inShared].isTitle
}

// ToCompare returns the rules of each of the two files that all agents will follow and that the other file does not
// have. An agent can find out which of them do not fit together. There are none when only one file has such rules.
func (in *Instructions) ToCompare() (claude, shared []SharedRule) {
	if in.State != TwoFiles || in.Trouble != "" {
		return nil, nil
	}
	for i := range in.Rules {
		rule := &in.Rules[i]
		switch {
		case !rule.mayBeForAll() || rule.HasSecret:
		case in.isOnlyIn(true, rule):
			claude = append(claude, *rule)
		case in.isOnlyIn(false, rule):
			shared = append(shared, *rule)
		}
	}
	if len(claude) == 0 || len(shared) == 0 {
		return nil, nil
	}
	return claude, shared
}

// Twice is how many parts Claude Code reads two times when it loads the shared file: a program writes them, or nearly
// the same words, into both files. None can go, because the program would write it again.
func (in *Instructions) Twice() (count int) {
	used := map[int]bool{}
	for i := range in.claudeDoc.pieces {
		if in.claudeDoc.pieces[i].kind != aManaged {
			continue
		}
		words := wordsOf(in.claudeDoc.pieces[i].text)
		for j := range in.sharedDoc.pieces {
			if other := &in.sharedDoc.pieces[j]; other.kind == aManaged && !used[j] && likeness(words, wordsOf(other.text)) >= alike {
				used[j] = true
				count++
				break
			}
		}
	}
	return count
}

// likeness is 1 for the same words, and 0 when none is in both.
func likeness(a, b map[string]bool) float64 {
	common := 0
	for word := range a {
		if b[word] {
			common++
		}
	}
	if common < leastAlike {
		return 0
	}
	return 2 * float64(common) / float64(len(a)+len(b))
}

func (in *Instructions) at(id string) int {
	return slices.IndexFunc(in.Rules, func(rule SharedRule) bool { return rule.ID == id }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
}

// settle finds the state, when nothing else decided it.
func (in *Instructions) settle(project string, with *ShareWith) {
	isNew := func(rule SharedRule) bool { return !rule.InShared && rule.mayBeForAll() } //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
	switch {
	case in.State != "":
	case in.hasImport && in.shared == nil:
		in.State = SharedGone
	case in.hasImport:
		in.State = SharedAlready
		if with.Last != nil && slices.ContainsFunc(in.Rules, isNew) {
			in.State = SharedOnce
		}
	case in.shared == nil:
		in.State = OnlyClaudeFile
	case in.claude == nil:
		in.State = OnlySharedFile
		if with.ClaudeReadsShared && !hasClaudeFileNear(project) {
			in.State = SharedAlready
		}
	default:
		in.State = TwoFiles
	}
	for i := range in.Rules {
		if in.State == SharedAlready && !in.hasImport { // There is one text for all.
			in.Rules[i].InClaude, in.Rules[i].InShared, in.Rules[i].Place, in.Rules[i].Because, in.Rules[i].InDoubt = true, true, PlaceAll, "", false
		}
	}
}

// hasClaudeFileNear reports whether a file keeps Claude Code from reading an AGENTS.md by itself.
func hasClaudeFileNear(project string) bool {
	for folder := project; ; folder = filepath.Dir(folder) {
		for _, name := range []string{claudeName, "CLAUDE.local.md", filepath.Join(".claude", claudeName)} {
			if folder != project && name != claudeName && name != "CLAUDE.local.md" {
				continue // Such as ~/.claude/CLAUDE.md, which does not count.
			}
			if _, err := os.Stat(filepath.Join(folder, name)); err == nil {
				return true
			}
		}
		if filepath.Dir(folder) == folder {
			return false
		}
	}
}

// IsOpen reports whether a rule does not reach all agents that it is for, and Continua can change that.
func (in *Instructions) IsOpen() bool {
	switch in.State {
	case SharedGone:
		return true
	case SharedOnce, OnlyClaudeFile, OnlySharedFile, TwoFiles:
		return in.Trouble == "" && slices.ContainsFunc(in.Rules, func(rule SharedRule) bool { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			return rule.mayBeForAll() && (!rule.InClaude || !rule.InShared)
		})
	default:
		return false
	}
}

func (r *SharedRule) mayBeForAll() bool { return r.Place == PlaceAll || r.InDoubt }

// Counts returns how many rules reach all agents, only Claude Code, and only the others.
func (in *Instructions) Counts() (all, claude, others int) {
	for i := range in.Rules {
		switch rule := &in.Rules[i]; {
		case !rule.InShared:
			claude++
		case !rule.InClaude || rule.Place == PlaceOthers:
			others++
		default:
			all++
		}
	}
	return all, claude, others
}

// OthersName is the heading above the rules that are not for Claude Code.
func (in *Instructions) OthersName() string { return in.others }

// Nearby is what else has rules for only some of the agents.
type Nearby struct {
	// HasLocal is true for a CLAUDE.local.md, and HasSecond for a .claude/CLAUDE.md beside the one at the top.
	HasLocal, HasSecond bool
	// Rules is how many files .claude/rules has.
	Rules int
	// Folders are those below the project with a CLAUDE.md and no AGENTS.md.
	Folders []string
	// OnlyHere is true when Git ignores CLAUDE.md and not AGENTS.md, so that others would see what moves.
	OnlyHere bool
}

// Nearby looks for more rules of the project.
func (in *Instructions) Nearby(ctx context.Context) Nearby {
	ctx, cancel := context.WithTimeout(ctx, gitFor)
	defer cancel()
	isThere := func(path ...string) bool {
		_, err := os.Stat(filepath.Join(append([]string{in.project}, path...)...))
		return err == nil
	}
	near := Nearby{HasLocal: isThere("CLAUDE.local.md"), HasSecond: isThere(claudeName) && isThere(".claude", claudeName)}
	rules, _ := filepath.Glob(filepath.Join(globbed.Replace(in.project), ".claude", "rules", "*.md"))
	near.Rules = len(rules)
	out := git(ctx, in.project, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ":(glob)**/"+claudeName)
	for name := range strings.SplitSeq(out, "\x00") {
		folder := filepath.Dir(filepath.FromSlash(name))
		if name == "" || folder == "." || folder == ".claude" || !isThere(folder, claudeName) || isThere(folder, sharedName) {
			continue
		}
		near.Folders = append(near.Folders, folder)
	}
	ignores := func(name string) bool {
		return strings.TrimSpace(git(ctx, in.project, "check-ignore", "--", name)) != ""
	}
	if name, err := filepath.Rel(in.project, in.ClaudeFile); err == nil && in.claude != nil {
		near.OnlyHere = ignores(name) && !ignores(sharedName)
	}
	return near
}
