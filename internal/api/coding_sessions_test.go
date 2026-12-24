package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/codex"
	"github.com/continua-ai/continua/internal/agentlog/opencode"
	"github.com/continua-ai/continua/internal/agentlog/price"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/testutil"
)

// newCodingRouter returns a router with the section, whose file is in a new folder.
func newCodingRouter(t *testing.T, histories ...agentlog.History) (http.Handler, *coding.Service) {
	t.Helper()
	platformStore := testutil.NewStore(t)
	server := NewServer(platformStore, nil)
	server.coding = coding.NewService(filepath.Join(t.TempDir(), "coding.db"), histories...)
	t.Cleanup(func() { assert.NoError(t, server.coding.Close()) })
	return newProjectRouter(server, platformStore), server.coding
}

// codingStart is when the stored sessions start: not long ago, because old text is not stored. It is an hour more than
// seven days, so that such a session is over seven days before each time of a test, also in the first seconds of an hour.
var codingStart = time.Now().UTC().Truncate(time.Hour).Add(-time.Hour).AddDate(0, 0, -7)

// storeCodingSession stores a session with a prompt, an answer and a test run that failed
// without an error mark.
func storeCodingSession(t *testing.T, section *coding.Service, id string) {
	t.Helper()
	require.NoError(t, section.Consent(context.Background(), []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	importCodingSession(t, section, id)
}

// importCodingSession stores the session as the importer does, after the user said yes.
func importCodingSession(t *testing.T, section *coding.Service, id string) {
	t.Helper()
	at := codingStart
	ctx := context.Background()
	source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "key-" + id, SessionID: id, MainKey: "key-" + id}
	batch := &agentlog.Batch{
		Folder: "/home/dev/shop", Version: "1.0.0", Versions: []string{"1.0.0"}, Records: 4, KnownRecords: 4,
		Requests: []agentlog.Request{{Number: 1, RecordID: "p" + id, CopyKey: "p" + id, Typed: true, Start: at, End: at.Add(3 * time.Second), FirstSeq: 1}},
		Steps: []agentlog.Step{
			{Seq: 1, Request: 1, SourceID: "a" + id, Kind: agentlog.Answer, Name: "claude-opus-5-6", Message: "a" + id, Start: at, End: at.Add(time.Second), Tokens: agentlog.Tokens{Output: 7}},
			{Seq: 2, Request: 1, SourceID: "c" + id, Kind: agentlog.Tool, Name: "Bash", Message: "a" + id, Command: true, Mark: agentlog.OK, Start: at.Add(time.Second), End: at.Add(3 * time.Second)},
		},
		Commands: []agentlog.Command{{Seq: 2, Text: "go test ./...", CheckTool: "go test", CheckVerdict: "failed", Evidence: "--- FAIL: TestCart"}},
		Texts: []agentlog.Text{
			{Role: agentlog.Prompt, N: 1, At: at, Text: "Fix the <cart>"},
			{Role: agentlog.Input, N: 2, At: at, Text: "go test ./..."},
		},
		Listed: []agentlog.Extension{{Kind: agentlog.Skill, Name: "deploy"}},
	}
	require.NoError(t, section.View(func(db *coding.DB) error {
		return db.Import(ctx, source, func(update *coding.Update) error {
			return update.Apply(batch, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
		})
	}))
}

// searchCoding searches in all that is stored now. The importer can have started a search before the last
// session was there, and a page shows what that one found.
func searchCoding(t *testing.T, section *coding.Service) {
	t.Helper()
	require.NoError(t, section.View(func(db *coding.DB) error {
		_, err := db.Findings(context.Background())
		return err
	}))
}

func getCoding[T any](t *testing.T, router http.Handler, target string) T {
	t.Helper()
	rec := codingRequestTo(router, http.MethodGet, target, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	// Nothing in the contract can be null, and the pages read each list without a question.
	assert.NotRegexp(t, `"\w+":null`, rec.Body.String())
	return decodeJSONBody[T](t, rec)
}

func TestCodingSessions(t *testing.T) {
	router, section := newCodingRouter(t)
	storeCodingSession(t, section, "s1")

	list := getCoding[CodingSessionList](t, router, "/api/coding/sessions")
	require.Len(t, list.Sessions, 1)
	assert.Equal(t, 1, list.Total)
	session := list.Sessions[0]
	assert.Equal(t, "Fix the <cart>", *session.Title)
	assert.Equal(t, CodingRepository{Id: session.Repository.Id, Name: "shop", Path: present("/home/dev/shop")}, session.Repository)
	assert.Equal(t, int64(2000), *session.LongestWaitMs)
	cost := &CodingCost{Usd: 0.00014, PricesFrom: openapi_types.Date{Time: price.Date}}
	assert.Equal(t, cost, session.EstimatedCost)
	assert.False(t, session.NumbersChecked, "the reader was not checked with this version")
	require.Len(t, session.Facts, 2)
	assert.Equal(t, CodingFactKindEndedFailing, session.Facts[0].Kind)
	assert.Equal(t, "go test", *session.Facts[0].Label)
	assert.Equal(t, CodingFactKindUnmarkedFailures, session.Facts[1].Kind)
	assert.Empty(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions?q=other").Sessions)

	assert.Nil(t, session.Found)
	found := getCoding[CodingSessionList](t, router, "/api/coding/sessions?q=GO+test").Sessions[0].Found
	require.NotNil(t, found)
	matches := getCoding[CodingMatchList](t, router, "/api/coding/sessions/s1/matches?q=GO+test")
	assert.Equal(t, CodingMatchList{Matches: []CodingMatch{found.Best}, Total: found.Total}, matches)
	assert.Equal(t, CodingMatch{In: CodingMatchInInput, Name: present("Bash"), Step: found.Best.Step, Text: "go test", After: " ./..."}, found.Best)
	assert.Equal(t, "s1", found.Best.Step.SessionId)
	prompts := getCoding[CodingMatchList](t, router, "/api/coding/sessions/s1/matches?q=fix").Matches
	assert.Equal(t, []CodingMatch{{In: CodingMatchInPrompt, RequestNumber: present(1), Text: "Fix", After: " the <cart>"}}, prompts)
	long := strings.Repeat("a", 201)
	for _, target := range []string{"/s1/matches?q=", "/s1/matches?q=" + long, "?q=" + long} {
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodGet, "/api/coding/sessions"+target, "").Code)
	}
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodGet, "/api/coding/sessions/gone/matches?q=a", "").Code)

	detail := getCoding[CodingSessionDetail](t, router, "/api/coding/sessions/s1")
	require.Len(t, detail.Requests, 1)
	require.Len(t, detail.Problems, 1)
	assert.Empty(t, detail.Subagents)
	assert.Equal(t, int64(3000), detail.Requests[0].LengthMs)

	steps := getCoding[CodingStepList](t, router, "/api/coding/sessions/s1/steps?limit=1")
	require.Len(t, steps.Steps, 1)
	assert.Equal(t, int64(7), steps.Steps[0].Tokens.Output)
	assert.Equal(t, cost, steps.Steps[0].EstimatedCost)
	assert.True(t, codingCost(&coding.Cost{Dollars: 1, Partial: true}).Partial)
	assert.Equal(t, int64(1), *steps.NextAfter)
	steps = getCoding[CodingStepList](t, router, "/api/coding/sessions/s1/steps?only=unmarked_failure")
	require.Len(t, steps.Steps, 1)
	assert.Nil(t, steps.NextAfter)
	step := steps.Steps[0]
	assert.Equal(t, detail.Problems[0].Step.StepId, step.Id)
	assert.True(t, step.Check.Unmarked)
	assert.Equal(t, "--- FAIL: TestCart", *step.Check.Evidence)

	text := getCoding[CodingStepText](t, router, "/api/coding/steps/"+step.Id+"/text")
	assert.Equal(t, "go test ./...", *text.Input.Text)
	assert.Equal(t, CodingTextStateNone, text.Output.State)
	prompt := getCoding[CodingText](t, router, "/api/coding/requests/"+detail.Requests[0].Id+"/text")
	assert.Equal(t, "Fix the <cart>", *prompt.Text)

	extensions := getCoding[CodingExtensionList](t, router, "/api/coding/extensions")
	assert.Equal(t, 1, extensions.SessionCount)
	require.Len(t, extensions.Extensions, 1)
	assert.Empty(t, extensions.Extensions[0].UsedBy)
	assert.Equal(t, []CodingUsesAt{}, extensions.Extensions[0].UsesOverTime, "an empty list, and not null")

	// The check failed, and a pipe hid it.
	tools := getCoding[CodingToolList](t, router, "/api/coding/tools")
	started, took := list.Sessions[0].StartedAt.Add(time.Second), int64(2000)
	assert.Equal(t, CodingToolList{
		BuiltIn: []CodingTool{{Name: "Bash", Agents: []CodingAgentId{"claude_code"}, Calls: 1, MedianDurationMs: &took}},
		Commands: []CodingFailingCommand{{
			Name: "go test", Runs: 1, Failed: 1, LastFailedAt: started,
			Proof: CodingProof{SessionId: "s1", Step: tools.Commands[0].Proof.Step, At: started},
		}},
	}, tools)
	assert.Equal(t, 2, int(tools.Commands[0].Proof.Step.Seq))
	assert.Equal(t, CodingToolList{BuiltIn: []CodingTool{}, Commands: []CodingFailingCommand{}}, getCoding[CodingToolList](t, router, "/api/coding/tools?agent=codex"))

	health := getCoding[CodingHealth](t, router, "/api/coding/health")
	require.Len(t, health.Agents, 1)
	assert.Equal(t, int64(4), health.Agents[0].KnownRecords)

	for _, target := range []string{
		"/api/coding/sessions/gone", "/api/coding/sessions/gone/steps", "/api/coding/steps/9-9/text", "/api/coding/requests/x/text",
	} {
		assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodGet, target, "").Code, target)
	}
}

// Before the consent nothing can be read, and after a deletion of all data again nothing.
func TestCodingStatus(t *testing.T) {
	router, section := newCodingRouter(t)
	before := func() {
		status := getCoding[CodingStatus](t, router, "/api/coding/status")
		assert.Equal(t, CodingStatusStateConsentNeeded, status.State)
		assert.Equal(t, CodingSettings{KeepTextDays: 90}, status.Settings)
		assert.Nil(t, status.StoredBytes)
		assert.Nil(t, status.Revision)
		for method, target := range map[string]string{http.MethodGet: "/api/coding/sessions", http.MethodPut: "/api/coding/settings"} {
			rec := codingRequestTo(router, method, target, `{}`)
			require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
			assert.Equal(t, "coding_consent_needed", decodeJSONBody[Error](t, rec).Code)
		}
	}
	before()

	storeCodingSession(t, section, "s1")
	status := getCoding[CodingStatus](t, router, "/api/coding/status")
	assert.Equal(t, CodingStatusStateReady, status.State)
	assert.Positive(t, *status.StoredBytes)
	require.Eventually(t, func() bool { // The first look for new files writes too.
		last := status.Revision
		status = getCoding[CodingStatus](t, router, "/api/coding/status")
		return *status.Revision == *last
	}, 10*time.Second, 100*time.Millisecond, "nothing changed")

	rec := codingRequestTo(router, http.MethodPut, "/api/coding/settings", `{"hide_text":true,"keep_text_days":30}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	changed := decodeJSONBody[CodingStatus](t, rec)
	assert.NotEqual(t, status.Revision, changed.Revision)
	assert.Equal(t, CodingSettings{HideText: true, KeepTextDays: 30}, changed.Settings)
	assert.Nil(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions").Sessions[0].Title)

	for target, body := range map[string]string{
		"/api/coding/settings": `{"keep_text_days":31}`, "/api/coding/consent": `{"agents":[]}`,
	} {
		method := http.MethodPut
		if target == "/api/coding/consent" {
			method = http.MethodPost
		}
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, method, target, body).Code, body)
	}
	assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPost, "/api/coding/consent", `{"agents":["other"]}`).Code)

	assert.Equal(t, http.StatusNoContent, codingRequestTo(router, http.MethodDelete, "/api/coding/sessions/s1", "").Code)
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodDelete, "/api/coding/sessions/s1", "").Code)
	assert.Empty(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions").Sessions)

	assert.Equal(t, http.StatusNoContent, codingRequestTo(router, http.MethodDelete, "/api/coding/data", "").Code)
	before()
}

// The whole way with made-up histories: the consent, the first import, and a deleted session.
func TestCoding_ReadsTheHistory(t *testing.T) {
	dir := t.TempDir()
	_, err := samplekit.Write(dir, samplekit.Options{End: time.Now()})
	require.NoError(t, err)
	router, _ := newCodingRouter(t, claudecode.NewHistory(filepath.Join(dir, "claude", "projects")))
	status := getCoding[CodingStatus](t, router, "/api/coding/status")
	assert.Equal(t, CodingStatusStateConsentNeeded, status.State)
	require.Len(t, status.Agents, 1)
	assert.True(t, status.Agents[0].Found)

	rec := codingRequestTo(router, http.MethodPost, "/api/coding/consent", `{"agents":["claude_code"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Eventually(t, func() bool {
		return getCoding[CodingStatus](t, router, "/api/coding/status").State == CodingStatusStateReady
	}, 30*time.Second, 5*time.Millisecond)
	list := getCoding[CodingSessionList](t, router, "/api/coding/sessions")
	require.Equal(t, 21, list.Total)
	assert.NotEmpty(t, getCoding[CodingFindingList](t, router, "/api/coding/findings").Findings)
	assert.NotEmpty(t, getCoding[CodingExtensionList](t, router, "/api/coding/extensions").Extensions)
	assert.Equal(t, 23, getCoding[CodingHealth](t, router, "/api/coding/health").Agents[0].FilesRead)
	for _, session := range list.Sessions {
		detail := getCoding[CodingSessionDetail](t, router, "/api/coding/sessions/"+session.Id)
		assert.Equal(t, session, detail.Session)
	}

	rec = codingRequestTo(router, http.MethodDelete, "/api/coding/sessions/"+list.Sessions[0].Id, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Eventually(t, func() bool {
		return getCoding[CodingStatus](t, router, "/api/coding/status").Import.FinishedAt != nil
	}, 30*time.Second, 5*time.Millisecond)
	assert.Equal(t, 20, getCoding[CodingSessionList](t, router, "/api/coding/sessions").Total)
}

// A person who let Continua read one agent can add another one later.
func TestCoding_ReadsCodexToo(t *testing.T) {
	dir := t.TempDir()
	for _, write := range []func(string, samplekit.Options) (*samplekit.Answers, error){samplekit.Write, samplekit.WriteCodex} {
		_, err := write(dir, samplekit.Options{End: time.Now()})
		require.NoError(t, err)
	}
	router, _ := newCodingRouter(t, claudecode.NewHistory(filepath.Join(dir, "claude", "projects")), codex.NewHistory(filepath.Join(dir, "codex")))
	consent := func(agents string) CodingStatus {
		rec := codingRequestTo(router, http.MethodPost, "/api/coding/consent", `{"agents":[`+agents+`]}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var status CodingStatus
		require.Eventually(t, func() bool {
			status = getCoding[CodingStatus](t, router, "/api/coding/status")
			return status.State == CodingStatusStateReady && status.Import != nil && status.Import.FinishedAt != nil
		}, 30*time.Second, 5*time.Millisecond)
		return status
	}
	status := consent(`"claude_code"`)
	require.Len(t, status.Agents, 2)
	assert.Equal(t, []any{Codex, true, false}, []any{status.Agents[1].Agent, status.Agents[1].Found, status.Agents[1].Consented})
	assert.Zero(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions?agent=codex").Total)

	consent(`"claude_code","codex"`)
	list := getCoding[CodingSessionList](t, router, "/api/coding/sessions?agent=codex")
	require.Positive(t, list.Total)
	for _, session := range list.Sessions {
		detail := getCoding[CodingSessionDetail](t, router, "/api/coding/sessions/"+session.Id)
		assert.Equal(t, session, detail.Session)
		assert.True(t, session.NumbersChecked, session.Id)
	}
	health := getCoding[CodingHealth](t, router, "/api/coding/health")
	require.Len(t, health.Agents, 2)
	assert.Positive(t, health.Agents[1].FilesRead)

	status = consent(`"claude_code"`)
	assert.False(t, status.Agents[1].Consented)
	assert.Equal(t, list.Total, getCoding[CodingSessionList](t, router, "/api/coding/sessions?agent=codex").Total, "what is stored stays")
}

// A plugin of OpenCode asked for the second turn of one session.
func TestCoding_AutomaticRequests(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteOpenCode(dir, samplekit.Options{End: time.Now()}))
	router, _ := newCodingRouter(t, opencode.NewHistory(opencode.Places{Data: filepath.Join(dir, "opencode")}))
	require.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodPost, "/api/coding/consent", `{"agents":["opencode"]}`).Code)
	require.Eventually(t, func() bool {
		status := getCoding[CodingStatus](t, router, "/api/coding/status")
		return status.Import != nil && status.Import.FinishedAt != nil
	}, 30*time.Second, 5*time.Millisecond)
	var automatic []string
	for _, session := range getCoding[CodingSessionList](t, router, "/api/coding/sessions").Sessions {
		for _, request := range getCoding[CodingSessionDetail](t, router, "/api/coding/sessions/"+session.Id).Requests {
			if request.Automatic != nil && !request.Inherited {
				automatic = append(automatic, *request.Prompt)
			}
		}
	}
	assert.Equal(t, []string{"Write the release notes."}, automatic)
}

// Two requests at one time must not wait for each other, also while the settings change.
func TestCodingHealth_DuringAChange(t *testing.T) {
	router, section := newCodingRouter(t)
	storeCodingSession(t, section, "s1")
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for range 50 {
				codingRequestTo(router, http.MethodGet, "/api/coding/health", "")
			}
		})
	}
	for range 50 {
		require.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodPut, "/api/coding/settings", `{"keep_text_days":30}`).Code)
	}
	readers.Wait()
}

func TestHomePaths(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for text, want := range map[string]string{
		"/home/me/shop/a.go":                   "~/shop/a.go",
		"cd /home/me/shop && cat '/home/me/a'": "cd ~/shop && cat '~/a'",
		"ls /backup/home/me/shop /home/me2/a":  "ls /backup/home/me/shop /home/me2/a",
		"go test ./...":                        "go test ./...",
	} {
		assert.Equal(t, want, homePaths(text))
	}
}

func TestCodingFilters(t *testing.T) {
	router, section := newCodingRouter(t)
	storeCodingSession(t, section, "s1")
	session := getCoding[CodingSessionList](t, router, "/api/coding/sessions").Sessions[0]
	assert.NotEmpty(t, session.Machine.Id)
	day := func(days int) string { return session.StartedAt.AddDate(0, 0, days).Format(time.RFC3339) }
	for query, want := range map[string]int{
		"":                                 1,
		"project=" + session.Repository.Id: 1,
		"project=other&project=" + session.Repository.Id: 1,
		"project=none":                      0,
		"agent=codex":                       0,
		"agent=codex&agent=claude_code":     1,
		"machine=" + session.Machine.Id:     1,
		"machine=other":                     0,
		"from=" + day(-1) + "&to=" + day(1): 1,
		"from=" + day(1):                    0,
		"to=" + day(-1):                     0,
	} {
		assert.Len(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions?"+query).Sessions, want, query)
		assert.Equal(t, want, getCoding[CodingExtensionList](t, router, "/api/coding/extensions?"+query).SessionCount, query)
	}
	assert.Len(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions?problem=true").Sessions, 1)
	for _, path := range []string{"extensions", "findings", "overview", "claims", "tools"} {
		for _, query := range []string{"problem=true", "extension=deploy&extension_kind=skill"} {
			rec := codingRequestTo(router, http.MethodGet, "/api/coding/"+path+"?"+query, "")
			assert.Equal(t, http.StatusBadRequest, rec.Code, path)
		}
	}
	for _, query := range []string{"extension=deploy", "extension_kind=skill", "extension=deploy&extension_kind=tool", "extension_kind=tool"} {
		rec := codingRequestTo(router, http.MethodGet, "/api/coding/sessions?"+query, "")
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
	}
	assert.Empty(t, getCoding[CodingSessionList](t, router, "/api/coding/sessions?extension=deploy&extension_kind=skill").Sessions, "listed, and not used")
	for _, path := range []string{"sessions", "extensions", "findings", "tools"} {
		rec := codingRequestTo(router, http.MethodGet, "/api/coding/"+path+"?from=yesterday", "")
		assert.Equal(t, http.StatusBadRequest, rec.Code, path)
	}
	// The home folder is no project.
	assert.Equal(t, CodingRepository{Id: "none", Name: "No project"}, codingRepository(&coding.Repository{}))
}

// A check-up in an agent can allow one project, which the status names.
func TestCodingStatus_OneProject(t *testing.T) {
	router, section := newCodingRouter(t, claudecode.NewHistory(t.TempDir()))
	require.NoError(t, section.AllowProject(context.Background(), "/home/dev/shop"))
	status := getCoding[CodingStatus](t, router, "/api/coding/status")
	assert.NotEqual(t, CodingStatusStateConsentNeeded, status.State)
	assert.False(t, status.Agents[0].Consented)
	require.NotNil(t, status.Projects)
	require.Len(t, *status.Projects, 1)

	target := "/api/coding/permissions/" + (*status.Projects)[0].Id
	require.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodDelete, target, "").Code)
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodDelete, target, "").Code)
	status = getCoding[CodingStatus](t, router, "/api/coding/status")
	assert.Equal(t, CodingStatusStateConsentNeeded, status.State)
	assert.Nil(t, status.Projects)
}
