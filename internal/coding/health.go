package coding

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Unknown is something in the histories that the reader did not know.
type Unknown struct {
	Level, Name string
	Count       int64
	// FirstVersion is the oldest agent version that wrote it, or "".
	FirstVersion string
}

// VersionUse is how many sessions have an agent version.
type VersionUse struct {
	Version  string
	Sessions int64
}

// AgentHealth is how well the reader understood the histories of one agent.
type AgentHealth struct {
	Agent                                      agentlog.Agent
	Files, Records, KnownRecords, SkippedLines int64
	// Unknown has the most frequent first.
	Unknown  []Unknown
	Versions []VersionUse
}

// Health reads how well the reader understood the histories.
func (db *DB) Health(ctx context.Context) ([]AgentHealth, error) {
	records, err := db.q.SumRecords(ctx)
	if err != nil {
		return nil, fmt.Errorf("count the records: %w", err)
	}
	unknowns, err := db.q.SumUnknowns(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the unknown records: %w", err)
	}
	versions, err := db.q.CountVersions(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the agent versions: %w", err)
	}
	agents := make([]AgentHealth, len(records))
	for i, row := range records {
		agent := &agents[i]
		*agent = AgentHealth{
			Agent: agentlog.Agent(row.Agent), Files: row.Files, Records: row.Records,
			KnownRecords: row.KnownRecords, SkippedLines: row.SkippedLines,
		}
		for _, unknown := range unknowns {
			if unknown.Agent != row.Agent {
				continue
			}
			i := slices.IndexFunc(agent.Unknown, func(u Unknown) bool { return u.Level == unknown.Level && u.Name == unknown.Name })
			if i < 0 {
				i = len(agent.Unknown)
				agent.Unknown = append(agent.Unknown, Unknown{Level: unknown.Level, Name: unknown.Name, FirstVersion: unknown.FirstVersion})
			}
			known := &agent.Unknown[i]
			known.Count += unknown.Total
			if compareVersions(unknown.FirstVersion, known.FirstVersion) < 0 {
				known.FirstVersion = unknown.FirstVersion
			}
		}
		slices.SortFunc(agent.Unknown, func(a, b Unknown) int {
			return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Level, b.Level))
		})
		for _, version := range versions {
			if version.Agent == row.Agent {
				agent.Versions = append(agent.Versions, VersionUse{Version: version.Version, Sessions: version.Sessions})
			}
		}
		slices.SortStableFunc(agent.Versions, func(a, b VersionUse) int {
			return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), compareVersions(b.Version, a.Version))
		})
	}
	return agents, nil
}

// compareVersions compares versions such as 2.1.99 and 2.1.100 by their numbers.
func compareVersions(a, b string) int {
	return slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), func(a, b string) int {
		x, errX := strconv.Atoi(a)
		y, errY := strconv.Atoi(b)
		if errX != nil || errY != nil {
			return cmp.Compare(a, b)
		}
		return cmp.Compare(x, y)
	})
}

// Overview says what is in the file.
type Overview struct {
	Settings Settings
	Consents []agentlog.Agent
	// Projects are those that the user allowed one by one.
	Projects []Repository
	Sessions int
	// Bytes is the size of the file with its WAL.
	Bytes int64
	// Revision is another one after each change of the file, by any process, and after a search that
	// found something new. It says nothing else.
	Revision string
}

// Overview reads what is in the file.
func (db *DB) Overview(ctx context.Context) (*Overview, error) {
	settings, err := db.Settings(ctx)
	if err != nil {
		return nil, err
	}
	consents, err := db.Consents(ctx)
	if err != nil {
		return nil, err
	}
	sessions, err := db.q.CountSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("count the sessions: %w", err)
	}
	projects, err := db.q.ListAllowedProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the allowed projects: %w", err)
	}
	joined, err := db.joined(ctx)
	if err != nil {
		return nil, err
	}
	named := map[string]Repository{}
	if len(projects) > 0 {
		all, err := db.allSessions(ctx)
		if err != nil {
			return nil, err
		}
		for i := range slices.Backward(all) { // The last session says the name, as in Projects.
			named[all[i].Repository.ID] = all[i].Repository
		}
	}
	overview := &Overview{Settings: settings, Consents: consents, Sessions: int(sessions)}
	for _, row := range projects {
		project, ok := joined[row.Project]
		if !ok {
			project = repositoryNamed(row.Project, deref(row.Name), deref(row.Path), row.Temporary)
		}
		if as, ok := named[project.ID]; ok {
			project = as // With what tells it from another one of its name.
		}
		if !slices.ContainsFunc(overview.Projects, func(r Repository) bool { return r.ID == project.ID }) {
			overview.Projects = append(overview.Projects, project)
		}
	}
	writes, news := db.found.revision()
	revision := fnv.New64a()
	fmt.Fprint(revision, writes, " ", news)
	for _, suffix := range []string{"", "-wal"} {
		if info, err := os.Stat(db.path + suffix); err == nil {
			overview.Bytes += info.Size()
			fmt.Fprint(revision, " ", info.Size(), " ", info.ModTime().UnixNano())
		}
	}
	overview.Revision = strconv.FormatUint(revision.Sum64(), 36)
	return overview, nil
}
