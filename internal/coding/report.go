package coding

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// plainVersion is a version that can be in a report. The histories could have any text there.
var plainVersion = regexp.MustCompile(`^\d+(\.\d+){0,3}$`)

func reportVersion(version string) string {
	if plainVersion.MatchString(version) {
		return version
	}
	return "another version"
}

// WriteReport writes how well the reader and the findings work, for the user to share. It has
// counts, version numbers and names that Continua itself gives. No name or text from a history
// is in it, not even the name of an unknown field.
func (db *DB) WriteReport(ctx context.Context, out io.Writer) error {
	agents, err := db.Health(ctx)
	if err != nil {
		return err
	}
	overview, err := db.Overview(ctx)
	if err != nil {
		return err
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return err
	}
	groups, err := db.groups(ctx, all, &answers{})
	if err != nil {
		return err
	}
	findings, err := db.Findings(ctx)
	if err != nil {
		return err
	}

	var text strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&text, format+"\n", args...) }
	line("Report on the coding agents section. It has only counts and versions, so you can share it.")
	line("Sessions: %d, text stored: %t, text kept for %d days", overview.Sessions, !overview.Settings.HideText, overview.Settings.KeepTextDays)
	for i := range agents {
		agent := &agents[i]
		line("%s: %d files, %d of %d records known, %d broken lines", agent.Agent, agent.Files, agent.KnownRecords, agent.Records, agent.SkippedLines)
		for _, version := range agent.Versions {
			line("  version %s: %d sessions", reportVersion(version.Version), version.Sessions)
		}
		for _, unknown := range agent.Unknown {
			line("  unknown key (%s): %d times, first in %s", unknown.Level, unknown.Count, reportVersion(unknown.FirstVersion))
		}
	}
	checks := map[string][]*run{}
	for _, g := range groups {
		for _, lane := range g.lanes {
			for _, r := range lane {
				if r.tool != "" {
					checks[r.tool] = append(checks[r.tool], r)
				}
			}
		}
	}
	for _, tool := range sortedKeys(checks) {
		count := countChecks(checks[tool])
		line("check %s: %d understood, %d unknown, %d failed, %d of them without a mark", tool, count.Understood, count.Unknown, count.Failed, count.Unmarked)
	}
	reportRepeated(groups, line)
	if err := db.reportRefused(ctx, groups, line); err != nil {
		return err
	}
	kinds := map[string]int{}
	for i := range findings {
		kinds[fmt.Sprintf("finding %s (%s)", findings[i].Kind, cmp.Or(findings[i].Review.Verdict, "not reviewed"))]++
	}
	for _, kind := range sortedKeys(kinds) {
		line("%s: %d", kind, kinds[kind])
	}
	_, err = io.WriteString(out, text.String())
	return err
}
