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
	const shop = "https://example.com/sample/shop.git"
	now := time.Now().UTC().Truncate(time.Hour)
	for id, folder := range map[string]string{"b": "/home/dev/new/shop", "c": "/home/dev/shop", "d": "/home/dev/docs"} {
		at := now.AddDate(0, 0, map[string]int{"b": -3, "c": -400, "d": -1}[id])
		require.NoError(t, section.View(func(db *coding.DB) error {
			source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "key-" + id, SessionID: id, MainKey: "key-" + id}
			return db.Import(context.Background(), source, func(update *coding.Update) error {
				return update.Apply(&agentlog.Batch{
					Folder: folder, Remote: map[string]string{"b": shop, "c": shop}[id],
					Requests: []agentlog.Request{{Number: 1, RecordID: "p" + id, CopyKey: "p" + id, Typed: true, Start: at, End: at.Add(time.Second), FirstSeq: 1}},
				}, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
			})
		}))
	}

	list := getCoding[CodingProjectList](t, router, "/api/coding/projects")
	require.Len(t, list.Projects, 2, "two copies are one project")
	assert.Equal(t, 3, list.Projects[1].Sessions)
	assert.Empty(t, list.Alike)
	sessions := getCoding[CodingSessionList](t, router, "/api/coding/sessions?project="+list.Projects[1].Repository.Id)
	assert.Equal(t, 3, sessions.Total)
	assert.Equal(t, []string{"new", "dev"}, []string{*sessions.Sessions[0].Folder.Parent, *sessions.Sessions[1].Folder.Parent})
	project, joined := list.Projects[1].Repository.Id, list.Projects[1].Joined[0].Id
	target := "/api/coding/projects/" + joined + "/same"
	require.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodDelete, target, "").Code)
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodDelete, target, "").Code)
	assert.Len(t, getCoding[CodingProjectList](t, router, "/api/coding/projects").Projects, 3)

	yes := `{"other":"` + project + `","same":true}`
	assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPut, target, `{"other":"`+joined+`","same":true}`).Code)
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodPut, "/api/coding/projects/gone/same", yes).Code)
	rec := codingRequestTo(router, http.MethodPut, target, yes)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, decodeJSONBody[CodingProjectList](t, rec).Projects, 2)
}
