package coding

import "context"

// ProjectSessions are the last sessions of a project, or of no project.
type ProjectSessions struct {
	Repository Repository
	// Total is how many the filter picks.
	Total    int
	Sessions []Session
}

// Latest returns every project of the sessions that the filter picks with its last sessions, at
// most this many of each. The project that was used last comes first.
func (db *DB) Latest(ctx context.Context, filter *Filter, perProject int) ([]ProjectSessions, error) {
	all, err := db.allSessions(ctx) // The last one first.
	if err != nil {
		return nil, err
	}
	picked, err := db.pick(ctx, all, filter)
	if err != nil {
		return nil, err
	}
	var projects []ProjectSessions
	var shown []Session
	place := map[string]int{}
	for i := range all {
		s := &all[i]
		if picked[s.row.ID] == nil {
			continue
		}
		at, ok := place[s.Repository.ID]
		if !ok {
			at = len(projects)
			place[s.Repository.ID] = at
			projects = append(projects, ProjectSessions{Repository: s.Repository})
		}
		projects[at].Total++
		if projects[at].Total <= perProject {
			shown = append(shown, *s)
		}
	}
	if err := db.addDetails(ctx, shown); err != nil {
		return nil, err
	}
	for i := range shown {
		project := &projects[place[shown[i].Repository.ID]]
		project.Sessions = append(project.Sessions, shown[i])
	}
	return projects, nil
}
