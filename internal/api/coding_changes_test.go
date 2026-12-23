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
	"github.com/continua-ai/continua/internal/coding/answers"
)

func TestCodingEffects(t *testing.T) {
	const target = "/api/coding/changes"
	router, section := newCodingRouter(t)
	assert.Equal(t, http.StatusConflict, codingRequestTo(router, http.MethodGet, target, "").Code)
	storeCodingSession(t, section, "s1")
	assert.Equal(t, []CodingEffect{}, getCoding[CodingEffects](t, router, target).Changes)

	at := time.Now().UTC().Truncate(time.Hour).AddDate(0, 0, -5)
	edited := at.Add(time.Minute)
	require.NoError(t, section.View(func(db *coding.DB) error {
		source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "key-s2", SessionID: "s2", MainKey: "key-s2"}
		return db.Import(context.Background(), source, func(update *coding.Update) error {
			return update.Apply(&agentlog.Batch{
				Folder:   "/home/dev/shop",
				Requests: []agentlog.Request{{Number: 1, RecordID: "p2", CopyKey: "p2", Typed: true, Start: at, End: edited, FirstSeq: 1}},
				Steps:    []agentlog.Step{{Seq: 1, Request: 1, SourceID: "e2", Kind: agentlog.Tool, Name: "Edit", Mark: agentlog.OK, Start: edited, End: edited}},
				Texts:    []agentlog.Text{{Role: agentlog.StepTitle, N: 1, At: at, Text: "/home/dev/shop/CLAUDE.md"}},
			}, 0, &coding.Position{Offset: 1, Size: 1, ModTime: at, ReaderVersion: 1})
		})
	}))
	effects := getCoding[CodingEffects](t, router, target)
	require.NotNil(t, effects.Advice)
	assert.Contains(t, *effects.Advice, "It takes 10 sessions or more")
	changes := effects.Changes
	require.Len(t, changes, 1)
	c := changes[0]
	require.NotNil(t, c.Repository)
	assert.Equal(t, "shop", c.Repository.Name)
	assert.Equal(t, CodingEffect{
		Id: c.Id, Kind: Instructions, Scope: CodingEffectScopeProject, Agent: ClaudeCode, Repository: c.Repository, At: edited, Title: "An agent changed CLAUDE.md",
		Verdict: CodingEffectVerdictUnknown, Says: "Nobody can say, because Continua can compare only 1 session from the time before.",
		SessionsBefore: 1, Open: true, Numbers: []CodingEffectNumber{},
	}, c)
	assert.Empty(t, getCoding[CodingEffects](t, router, target+"?agent=codex").Changes)
	assert.Empty(t, getCoding[CodingEffects](t, router, target+"?from="+at.AddDate(0, 0, 1).Format(time.RFC3339)).Changes)
	assert.Len(t, getCoding[CodingEffects](t, router, target+"?project="+c.Repository.Id).Changes, 1)
	assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodGet, target+"?problem=true", "").Code)
}

func TestCodingEffect_Parts(t *testing.T) {
	t.Setenv("HOME", "/home/dev")
	got := codingEffect(&answers.Effect{Change: &coding.Change{Kind: coding.ChangeSeveral}, Parts: []string{"An agent changed /home/dev/shop/CLAUDE.md"}})
	assert.Equal(t, Several, got.Kind)
	assert.Equal(t, &[]string{"An agent changed ~/shop/CLAUDE.md"}, got.Parts)
}
