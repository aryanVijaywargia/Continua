package agentsetup

import (
	"cmp"
	"context"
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

	inClaude, inShared int
}

// RulePair is two rules of different files that are about the same thing.
type RulePair struct{ Claude, Shared string }

// ID is what a choice knows it by.
func (p *RulePair) ID() string { return p.Claude + "-" + p.Shared }

// Trouble is why Continua does not change the files.
type Trouble string

// The troubles.
const (
	// TroubleOverride is for a project with a file that Codex reads in the place of AGENTS.md.
	TroubleOverride Trouble = "override"
	TroubleLink     Trouble = "link"
	TroubleForm     Trouble = "form"
)

// Instructions are the rules of a project, for all its agents.
type Instructions struct {
	State SharedState
	// Tool is the name of the other tool.
	Tool string
	// ClaudeFile is where Claude Code reads its rules, or would, and SharedFile where the others do.
	ClaudeFile, SharedFile string
	Rules                  []SharedRule
	Pairs                  []RulePair
	Trouble                Trouble

	project        string
	others         string
	claude, shared *string
	claudeDoc      *document
	sharedDoc      *document
	hasImport      bool
}

// ShareWith is what ReadInstructions needs to know beside the files.
type ShareWith struct {
	// Agents are those that work in the project.
	Agents []agentlog.Agent
	// ClaudeReadsShared is true when the version of Claude Code reads an AGENTS.md without a CLAUDE.md.
	ClaudeReadsShared bool
	// Last is the CLAUDE.md that Continua wrote, or nil. A rule that came later may be meant for all.
	Last *string
}

var (
	// toolFiles are what tools that share a setup between agents leave in a project.
	toolFiles = []struct{ path, name string }{
		{".agents/agentsync.toml", "agentsync"}, {".rulesync", "rulesync"}, {"rulesync.jsonc", "rulesync"}, {".ruler/ruler.toml", "Ruler"},
	}
	// namesClaude and namesOther are what only one agent can do something with.
	namesClaude = regexp.MustCompile(`(?i)\bclaude code\b|\.claude/|\bCLAUDE(\.local)?\.md\b|\bmcp__\w|\bplan mode\b|\bsub-?agents?\b|\bslash commands?\b|\b(Task|TodoWrite|WebFetch|ExitPlanMode|AskUserQuestion) tool\b`)
	namesOther  = regexp.MustCompile(`(?i)\bcodex\b|\bapply_patch\b|\bopencode\b|\bantigravity\b|\.codex/|\.opencode/`)
)

// ReadInstructions reads the rules of a project, or returns nil when it has none.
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
		if in.Trouble == "" {
			return nil
		}
		in.State = TwoFiles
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
	in.findImport()
	in.findRules(with)
	in.findPairs()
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
	lines := strings.SplitAfter(strings.TrimRight(text, "\r\n")+"\nx", "\n")
	if hiddenIn(lines)[len(lines)-1] { // A block of code or a comment does not end, so nothing could stand below it.
		in.Trouble = TroubleForm
	}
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
	return "Not for Claude Code"
}

// findImport marks the lines of CLAUDE.md that load AGENTS.md.
func (in *Instructions) findImport() {
	for i := range in.claudeDoc.pieces {
		p := &in.claudeDoc.pieces[i]
		if p.kind != aRule {
			continue
		}
		for _, m := range imports.FindAllStringSubmatch(inCode.ReplaceAllString(withoutCode(p.text), ""), -1) {
			if filepath.Join(filepath.Dir(in.ClaudeFile), filepath.FromSlash(m[1])) == in.SharedFile {
				p.kind, in.hasImport = anImport, true
			}
		}
	}
	for i := range in.claudeDoc.pieces { // That heading is no part of the shared file.
		if p := &in.claudeDoc.pieces[i]; in.hasImport {
			p.path = slices.DeleteFunc(slices.Clone(p.path), func(t title) bool { return strings.EqualFold(t.text, forAll) })
		}
	}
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
	for i := range in.claudeDoc.pieces {
		p := &in.claudeDoc.pieces[i]
		if p.kind != aRule && p.kind != aManaged {
			continue
		}
		rule := ruleOf(p)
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
		switch {
		case p.kind == aManaged:
			rule.Place, rule.IsFixed, rule.Because = PlaceClaude, true, BecauseManaged
		case hasSecret(p.text):
			rule.Place, rule.IsFixed, rule.Because = PlaceClaude, true, BecauseSecret
		case imports.MatchString(inCode.ReplaceAllString(text, "")) && loadsFile(filepath.Dir(in.ClaudeFile), text):
			rule.Place, rule.Because = PlaceClaude, BecauseImport
			rule.IsFixed = filepath.Dir(in.ClaudeFile) != in.project // The path in it begins at another folder.
		case isShort(p) && namesClaude.MatchString(p.text):
			rule.Place, rule.Because = PlaceClaude, BecauseClaude
		case isBelow(p, learned):
			rule.Place, rule.Because = PlaceClaude, BecauseLearned
		case in.hasImport && (with.Last == nil || known[p.same] || isBelow(p, OnlyClaude)):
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
		rule.InShared, rule.inClaude, rule.inShared, rule.Place = true, -1, i, PlaceAll
		switch {
		case isBelow(p, in.others):
			rule.Place, rule.IsFixed = PlaceOthers, true
		case p.kind == aManaged:
			rule.IsFixed, rule.Because, rule.InClaude = true, BecauseManaged, in.hasImport
		case in.hasImport: // Claude Code reads it already.
			rule.InClaude = true
		case isShort(p) && namesOther.MatchString(p.text) && !namesClaude.MatchString(p.text):
			rule.Place, rule.Because = PlaceOthers, BecauseOther
		}
		in.Rules = append(in.Rules, rule)
	}
}

// isShort is false for a text that can name an agent for many reasons.
func isShort(p *piece) bool {
	const mostWords = 40
	return len(strings.Fields(p.text)) <= mostWords
}

func ruleOf(p *piece) SharedRule {
	return SharedRule{ID: p.id, Section: sectionOf(p.path), Text: strings.TrimRight(p.text, "\n")}
}

var learned = strings.TrimPrefix(AdviceHeading, "## ")

func isBelow(p *piece, heading string) bool {
	return slices.ContainsFunc(p.path, func(t title) bool { return strings.EqualFold(t.text, heading) })
}

func hasSecret(text string) bool {
	secrets := redact.NewSecrets()
	secrets.Redact(text)
	return secrets.Count() > 0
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
// other, and only a person can tell.
func (in *Instructions) findPairs() {
	if in.hasImport || in.claude == nil || in.shared == nil {
		return
	}
	type candidate struct {
		claude, shared int
		score          float64
	}
	var all []candidate
	words := make([]map[string]bool, len(in.Rules))
	for i := range in.Rules {
		words[i] = wordsOf(sameWords(withoutSign(in.Rules[i].Text)))
	}
	for i := range in.Rules {
		mine := &in.Rules[i]
		if mine.InShared || mine.IsFixed || len(words[i]) < leastAlike {
			continue
		}
		for j := range in.Rules {
			other := &in.Rules[j]
			if other.InClaude || other.IsFixed || len(words[j]) < leastAlike {
				continue
			}
			common := 0
			for word := range words[i] {
				if words[j][word] {
					common++
				}
			}
			if score := 2 * float64(common) / float64(len(words[i])+len(words[j])); common >= leastAlike && score >= alike {
				all = append(all, candidate{i, j, score})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b candidate) int { return cmp.Compare(b.score, a.score) })
	used := map[int]bool{}
	for _, one := range all {
		if used[one.claude] || used[one.shared] {
			continue
		}
		used[one.claude], used[one.shared] = true, true
		in.Pairs = append(in.Pairs, RulePair{Claude: in.Rules[one.claude].ID, Shared: in.Rules[one.shared].ID})
	}
	slices.SortStableFunc(in.Pairs, func(a, b RulePair) int { return cmp.Compare(in.at(a.Claude), in.at(b.Claude)) })
}

func (in *Instructions) at(id string) int {
	return slices.IndexFunc(in.Rules, func(rule SharedRule) bool { return rule.ID == id }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
}

// settle finds the state, when nothing else decided it.
func (in *Instructions) settle(project string, with *ShareWith) {
	isNew := func(rule SharedRule) bool { return !rule.InShared && rule.Place == PlaceAll } //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
	switch {
	case in.State != "":
	case in.hasImport && in.shared != nil:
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
			in.Rules[i].InClaude, in.Rules[i].InShared, in.Rules[i].Place, in.Rules[i].Because = true, true, PlaceAll, ""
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
	case SharedOnce, OnlyClaudeFile, OnlySharedFile, TwoFiles:
		return in.Trouble == "" && slices.ContainsFunc(in.Rules, func(rule SharedRule) bool { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			return rule.Place == PlaceAll && (!rule.InClaude || !rule.InShared)
		})
	default:
		return false
	}
}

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
