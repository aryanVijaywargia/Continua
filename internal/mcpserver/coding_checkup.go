package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/tools"
)

const (
	checkupTool  = "coding_checkup"
	checkupLimit = 4096
	// readFor is how long one call reads sessions. Clients give up on a call after about a minute.
	readFor = 20 * time.Second
	// The answer is for one short message to the user.
	checkupClaims    = 5
	checkupQuestions = 3
	// allowRead is the id of the question to the user.
	allowRead = "allow_read"
)

const checkupDescription = "Looks through the past sessions of this project with the user: what came back, what is new since the last check-up, and what they can ask. The first time it asks the user for permission to read the sessions. Run it when the user sets Continua up or wants a check-up."

const checkupSchema = `{"summary":{"type":"string","description":"Only after a check-up: what you told the user, in at most 5 sentences, to show it next time"}}`

type checkupAnswer struct {
	Project string `json:"project"`
	// State is reading while there are more sessions to read.
	State     string  `json:"state"`
	FilesLeft int     `json:"files_left,omitempty"`
	Unread    int     `json:"files_not_readable,omitempty"`
	Sessions  int     `json:"sessions,omitempty"`
	Claims    []claim `json:"claims,omitempty"`
	Total     int     `json:"claims_total,omitempty"`
	// RepeatedWork says that there is none.
	RepeatedWork string `json:"repeated_work,omitempty"`
	// Before is when the last check-up was. New counts the claims that it did not have, which come
	// first, and Gone those that it had and that are not there now.
	Before      string   `json:"last_checkup,omitempty"`
	LastSummary string   `json:"last_summary,omitempty"`
	New         int      `json:"new_since_then,omitempty"`
	Gone        int      `json:"gone_since_then,omitempty"`
	CanAsk      []string `json:"user_can_ask,omitempty"`
	// NotRead says which agents have sessions that the user did not allow.
	NotRead string `json:"not_read,omitempty"`
	Next    string `json:"next"`
	URL     string `json:"url"`
	Trust   string `json:"content_trust,omitempty"`
}

func (a *checkupAnswer) shorten() bool {
	return shortenSame(a.Claims) || cutLongest(&a.LastSummary) || drop(&a.Claims)
}

// addCheckup adds the tool for the check-up. It writes only in the file of
// Continua: what the user allows, the sessions, and the summary.
func (s *server) addCheckup(m *mcp.Server) {
	no := false
	m.AddTool(&mcp.Tool{
		Name: checkupTool, Description: checkupDescription, InputSchema: codingSchema(checkupTool, checkupSchema),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		answer, ask, err := s.checkup(ctx, req)
		if err == nil && ask != nil {
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{allowRead: ask}, RequestState: askedFor(coding.ProjectFolder(s.Coding.Folder), s.inUse())}, nil
		}
		return codingResult(answer, checkupLimit, err), nil
	})
}

// checkup returns the answer, or the question that the user has to answer first.
func (s *server) checkup(ctx context.Context, req *mcp.CallToolRequest) (result answer, ask *mcp.ElicitParams, err error) {
	var in struct{ Summary string }
	if err := decodeCoding(req.Params.Arguments, &in); err != nil {
		return nil, nil, err
	}
	project := coding.ProjectFolder(s.Coding.Folder)
	if project == "" {
		return noProject(), nil, nil
	}
	settings, allowed, err := s.allowed(ctx, project)
	if err != nil {
		return nil, nil, err
	}
	if in.Summary != "" {
		if !allowed {
			return nil, nil, fmt.Errorf("%w: there is no check-up to add a summary to", tools.ErrInvalidArguments)
		}
		result, err = s.saveSummary(ctx, in.Summary)
		return result, nil, err
	}
	if !allowed {
		// Only the client can put an answer here, which it gets from the user. An argument of the
		// model never allows anything.
		reply, _ := req.Params.InputResponses[allowRead].(*mcp.ElicitResult)
		histories := s.inUse()
		switch {
		case reply != nil && reply.Action == "accept" && req.Params.RequestState != askedFor(project, histories):
			// The folder became a part of another project while the user read the question, or another agent has sessions now.
			return nil, permissionQuestion(project, histories, settings), nil
		case reply != nil && reply.Action == "accept":
			if err := coding.AllowProject(ctx, s.Coding.Path, project, histories...); err != nil {
				return nil, nil, err
			}
		case reply != nil:
			return &says{
				Says: "The user did not allow it, so Continua has read nothing.",
				Next: "Go on without it, and do not ask again unless the user wants it.",
			}, nil, nil
		case !canAsk(req.ClientCapabilities()):
			return &says{
				FirstUse: true, URL: s.agentsURL() + "/settings",
				Says: "The user has to allow Continua to read their past sessions, and this client cannot show the question.",
				Next: "Ask the user to run continua serve and to allow it on the page in url. Then call this tool again.",
			}, nil, nil
		default:
			return nil, permissionQuestion(project, histories, settings), nil
		}
	}
	result, err = s.runCheckup(ctx)
	return result, nil, err
}

// canAsk reports whether a client can show a question. One that names no kind can show a form.
func canAsk(client *mcp.ClientCapabilities) bool {
	return client != nil && client.Elicitation != nil && (client.Elicitation.Form != nil || client.Elicitation.URL == nil)
}

// allowed says whether Continua may read the project, with the settings that it would use.
func (s *server) allowed(ctx context.Context, project string) (settings coding.Settings, allowed bool, err error) {
	db, err := coding.OpenReadOnly(ctx, s.Coding.Path)
	if errors.Is(err, coding.ErrNoConsent) {
		settings, _, err = coding.StoredBefore(ctx, s.Coding.Path)
		return settings, false, err
	}
	if err != nil {
		return coding.Settings{}, false, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if settings, err = db.Settings(ctx); err != nil {
		return settings, false, err
	}
	allowed, err = db.MayRead(ctx, project)
	return settings, allowed, err
}

// inUse returns the histories that have sessions, and all when none has any.
func (s *server) inUse() []agentlog.History {
	histories := slices.DeleteFunc(slices.Clone(s.Coding.Histories), func(history agentlog.History) bool {
		files, _ := history.Count()
		return files == 0
	})
	if len(histories) == 0 {
		return s.Coding.Histories
	}
	return histories
}

// notRead says which agents have sessions here and got no yes for the project, such as one that the user
// started to use after the yes. It is not a question: a no would have to be kept, or it would come each time.
func (s *server) notRead(ctx context.Context, db *coding.DB) (string, error) {
	var agents []agentlog.History
	for _, history := range s.inUse() {
		may, err := db.MayReadOf(ctx, history.Agent(), coding.ProjectFolder(s.Coding.Folder))
		if err != nil {
			return "", err
		}
		if files, _ := history.Count(); files > 0 && !may {
			agents = append(agents, history)
		}
	}
	if len(agents) == 0 {
		return "", nil
	}
	return fmt.Sprintf("Continua does not read the sessions of %s. The user can allow it on %s/settings", namesOf(agents), s.agentsURL()), nil
}

// askedFor says what a question was about, to see whether the answer is still about the same.
func askedFor(project string, histories []agentlog.History) string {
	return project + "\n" + namesOf(histories)
}

// namesOf returns the names of the agents of some histories, as in "Claude Code, Codex and Pi".
func namesOf(histories []agentlog.History) string {
	names := make([]string, len(histories))
	for i, history := range histories {
		names[i] = history.Agent().Name()
	}
	if last := len(names) - 1; last > 0 {
		return strings.Join(names[:last], ", ") + " and " + names[last]
	}
	return strings.Join(names, "")
}

// permissionQuestion is what the user reads. Continua writes it and not the model, so it always
// says what they allow.
func permissionQuestion(project string, histories []agentlog.History, settings coding.Settings) *mcp.ElicitParams {
	kept := "Continua keeps a copy on this computer, with secrets masked. "
	switch {
	case settings.HideText:
		kept = "Continua keeps numbers and no text, as your settings say. "
	case settings.KeepTextDays > 0:
		kept += fmt.Sprintf("It deletes the text after %d days. ", settings.KeepTextDays)
	}
	return &mcp.ElicitParams{
		Message: fmt.Sprintf("May Continua read the past %s sessions of the project “%s” (%s)?\n\n"+
			"These are your prompts, the answers, the commands and their results. %sIt sends them nowhere. "+
			"What your coding agent looks up in them goes to its model, like all that it reads.\n\n"+
			"You can take this back and delete the copy in Continua, in the settings of the coding agents.", namesOf(histories), filepath.Base(project), project, kept),
		RequestedSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}
}

func (s *server) saveSummary(ctx context.Context, summary string) (result answer, err error) {
	db, err := coding.Open(ctx, s.Coding.Path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	project, err := db.ProjectAt(ctx, s.Coding.Folder)
	if err == nil {
		err = db.SaveSummary(ctx, project.ID, summary)
	}
	switch {
	case errors.Is(err, coding.ErrNotFound):
		return nil, errors.New("there was no check-up of this project yet: call the tool without a summary first")
	case err != nil:
		return nil, err
	}
	return &says{Says: "Stored. The next check-up shows it.", Next: "Nothing more to do."}, nil
}

func (s *server) runCheckup(ctx context.Context) (result answer, err error) {
	db, err := coding.Open(ctx, s.Coding.Path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	progress, more, err := db.ReadAllowed(ctx, readFor, s.Coding.Histories...)
	may := false
	if err == nil {
		may, err = db.MayRead(ctx, coding.ProjectFolder(s.Coding.Folder))
	}
	if errors.Is(err, coding.ErrNoConsent) || err == nil && !may {
		return &says{
			Says: "The user took the permission back, so Continua reads nothing more.",
			Next: "Go on without it, and do not ask again unless the user wants it.",
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the sessions: %w", err)
	}
	if more {
		return &checkupAnswer{
			Project: filepath.Base(coding.ProjectFolder(s.Coding.Folder)), State: "reading", FilesLeft: progress.FilesTotal - progress.FilesDone,
			Next: "Call coding_checkup again to go on. Tell the user that it is still reading.", URL: s.agentsURL(),
		}, nil
	}
	// The answer comes from a database that hides what the other tools hide too.
	shown, err := coding.OpenReadOnly(ctx, s.Coding.Path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, shown.Close()) }()
	q := &question{db: shown, agents: s.agentsURL(), now: time.Now(), limit: checkupLimit}
	q.project, err = shown.ProjectAt(ctx, s.Coding.Folder)
	if errors.Is(err, coding.ErrNotFound) {
		return &says{
			Says: "Continua may read this project now, but there is no past session in it yet.",
			Next: "Tell the user. After some sessions, a check-up says more.",
		}, nil
	}
	if err != nil {
		return nil, err
	}
	q.setup = s.setupOf(q.project)
	notRead, err := s.notRead(ctx, db)
	if err != nil {
		return nil, err
	}
	return q.checkup(ctx, db, progress.FilesFailed, notRead)
}

// checkup says what the sessions show, compared with the check-up before, which is in file.
func (q *question) checkup(ctx context.Context, file *coding.DB, unread int, notRead string) (answer, error) {
	activity, err := q.db.Activity(ctx, &coding.Filter{Projects: []string{q.project.ID}})
	if err != nil {
		return nil, err
	}
	claims, err := q.claims(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	repeated, err := answers.NoRepeatedWork(ctx, q.db, q.project.ID)
	if err != nil {
		return nil, err
	}
	claims = slices.DeleteFunc(claims, func(c answers.Claim) bool { return c.StillTrue == coding.NoLonger || c.Changed() })
	ids := make([]string, len(claims))
	for i := range claims {
		ids[i] = claims[i].ID
	}
	before, err := file.AddCheckup(ctx, q.project.ID, ids, q.now)
	if err != nil {
		return nil, err
	}
	groups := answers.Grouped(claims)
	result := &checkupAnswer{
		Project: q.project.Name, State: "done", Unread: unread, NotRead: notRead, Sessions: len(activity.Sessions), Total: len(groups), RepeatedWork: repeated,
		CanAsk: questions(groups), URL: q.agents, Trust: trust,
		Next: "Tell the user in at most 5 short sentences what you found, with the numbers, and then what they can ask. " +
			"Change nothing before they agree. Then call coding_checkup with your summary. This check-up tested no skill, so do not say that it did: " + skillTestTool + " does that.",
	}
	isNew := func(group *answers.Claim) bool {
		one := func(c answers.Claim) bool { return !slices.Contains(before.Claims, c.ID) }
		return before != nil && (one(*group) || slices.ContainsFunc(group.SameChange, one))
	}
	add := func(group *answers.Claim) {
		if len(result.Claims) == checkupClaims {
			return
		}
		mapped := q.claim(group)
		mapped.New, mapped.Proof = isNew(group), mapped.Proof[:min(1, len(mapped.Proof))]
		result.Claims = append(result.Claims, mapped)
	}
	for i := range groups {
		if isNew(&groups[i]) {
			result.New++
			add(&groups[i])
		}
	}
	for i := range groups {
		if !isNew(&groups[i]) {
			add(&groups[i])
		}
	}
	if before != nil {
		result.Before, result.LastSummary = date(before.At), before.Summary
		for _, id := range before.Claims {
			if !slices.Contains(ids, id) {
				result.Gone++
			}
		}
	}
	if unread > 0 {
		result.Next = "Say that some history files could not be read. " + result.Next
	}
	if len(claims) == 0 {
		result.Next = "Tell the user that Continua found nothing that came back often enough to say something about it, and what it cannot know. Do not make up a problem."
	}
	return result, nil
}

// questions returns what the user can ask next, from what the sessions show.
func questions(claims []answers.Claim) (all []string) {
	for i := range claims {
		if q := claims[i].Question(); q != "" && !slices.Contains(all, q) && len(all) < checkupQuestions {
			all = append(all, q)
		}
	}
	return all
}

func noProject() *says {
	return &says{
		Says: "The agent works in the home folder, which is no project.",
		Next: "Start the agent in the folder of a project, and ask again.",
	}
}

func (s *server) agentsURL() string { return strings.TrimSuffix(s.ConsoleURL, "/") + "/agents" }
