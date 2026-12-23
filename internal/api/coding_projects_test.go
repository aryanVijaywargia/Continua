package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

func TestCodingProjects(t *testing.T) {
	router, section := newCodingRouter(t)
	assert.Equal(t, http.StatusConflict, codingRequestTo(router, http.MethodGet, "/api/coding/projects", "").Code)
	storeCodingSession(t, section, "a")
	now := time.Now().UTC().Truncate(time.Hour)
	for id, folder := range map[string]string{"b": "/home/dev/new/shop", "c": "/home/dev/shop"} {
		at := now.AddDate(0, 0, map[string]int{"b": -3, "c": -400}[id])
		require.NoError(t, section.View(func(db *coding.DB) error {
			source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "key-" + id, SessionID: id, MainKey: "key-" + id}
			return db.Import(context.Background(), source, func(update *coding.Update) error {
				return update.Apply(&agentlog.Batch{
					Folder: folder, Remote: "https://example.com/sample/shop.git",
					Requests: []agentlog.Request{{Number: 1, RecordID: "p" + id, CopyKey: "p" + id, Typed: true, Start: at, End: at.Add(time.Second), FirstSeq: 1}},
				}, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
			})
		}))
	}

	list := getCoding[CodingProjectList](t, router, "/api/coding/projects")
	require.Len(t, list.Projects, 2)
	newer, older := list.Projects[0], list.Projects[1]
	assert.Equal(t, "new", *newer.Repository.Parent)
	assert.Equal(t, "dev", *older.Repository.Parent)
	assert.Equal(t, []CodingAlikeProjects{{Project: older.Repository.Id, Other: newer.Repository.Id, Because: SameAddress}}, list.Alike)
	sessions := getCoding[CodingSessionList](t, router, "/api/coding/sessions")
	assert.Equal(t, "new", *sessions.Sessions[0].Repository.Parent)

	target := "/api/coding/projects/" + older.Repository.Id + "/same"
	yes := `{"other":"` + newer.Repository.Id + `","same":true}`
	assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPut, target, `{"other":"`+older.Repository.Id+`","same":true}`).Code)
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodPut, "/api/coding/projects/gone/same", yes).Code)
	rec := codingRequestTo(router, http.MethodPut, target, yes)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	list = decodeJSONBody[CodingProjectList](t, rec)
	require.Len(t, list.Projects, 1)
	assert.Empty(t, list.Alike)
	assert.Equal(t, 3, list.Projects[0].Sessions)
	assert.Equal(t, "/home/dev/shop", *list.Projects[0].Joined[0].Path)
	sessions = getCoding[CodingSessionList](t, router, "/api/coding/sessions?project="+newer.Repository.Id)
	assert.Equal(t, 3, sessions.Total)

	require.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodDelete, target, "").Code)
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodDelete, target, "").Code)
	assert.Len(t, getCoding[CodingProjectList](t, router, "/api/coding/projects").Projects, 2)
}
