package sqlite_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

func createSession(t *testing.T, q *platformsqlite.Queries, projectID uuid.UUID, externalID string, now int64) platformsqlite.Session {
	t.Helper()
	session, err := q.GetOrCreateSessionByExternalID(context.Background(), platformsqlite.GetOrCreateSessionByExternalIDParams{
		ID: newID(), ProjectID: projectID, ExternalID: externalID, Now: now,
	})
	require.NoError(t, err)
	return session
}

func TestSessionReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	project := createProject(t, q, "p", t0)
	other := createProject(t, q, "o", t0)
	// first and second share created_at, so the id orders them: uuid.NewV7 is monotonic
	// within a process.
	first := createSession(t, q, project.ID, "first", t0)
	second := createSession(t, q, project.ID, "second", t0)
	newest := createSession(t, q, project.ID, "newest", t0+1)
	createSession(t, q, other.ID, "elsewhere", t0+2)
	insertTrace(t, db, project.ID, &first.ID)
	insertTrace(t, db, project.ID, &first.ID)
	insertTrace(t, db, project.ID, &second.ID)
	insertTrace(t, db, project.ID, nil)
	// A trace of another project that names the session is not the session's.
	insertTrace(t, db, other.ID, &first.ID)

	got, err := q.GetSession(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, first, got)
	_, err = q.GetSession(ctx, newID())
	assert.ErrorIs(t, err, sql.ErrNoRows)

	withCount, err := q.GetSessionWithTraceCount(ctx, platformsqlite.GetSessionWithTraceCountParams{ID: first.ID, ProjectID: project.ID})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.GetSessionWithTraceCountRow{Session: first, TraceCount: 2}, withCount)
	_, err = q.GetSessionWithTraceCount(ctx, platformsqlite.GetSessionWithTraceCountParams{ID: first.ID, ProjectID: other.ID})
	assert.ErrorIs(t, err, sql.ErrNoRows, "another project's scope does not read the session")

	count, err := q.CountSessions(ctx, project.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), count)

	rows := []platformsqlite.ListSessionsWithTraceCountRow{
		{Session: newest, TraceCount: 0},
		{Session: second, TraceCount: 1},
		{Session: first, TraceCount: 2},
	}
	tests := []struct {
		limit, offset int64
		want          []platformsqlite.ListSessionsWithTraceCountRow
	}{
		{10, 0, rows},
		{2, 0, rows[:2]},
		{2, 2, rows[2:]},
		{10, 3, []platformsqlite.ListSessionsWithTraceCountRow{}},
	}
	for _, tt := range tests {
		list, err := q.ListSessionsWithTraceCount(ctx, platformsqlite.ListSessionsWithTraceCountParams{
			ProjectID: project.ID, Limit: tt.limit, Offset: tt.offset,
		})
		require.NoError(t, err)
		assert.Equal(t, tt.want, list, "limit %d offset %d", tt.limit, tt.offset)
	}
}

func TestUpdateSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	session := createSession(t, q, createProject(t, q, "p", t0).ID, "s", t0)
	name, metadata := "named", `{"a":1}`

	tests := []struct {
		name                   string
		setName                *string
		setMetadata            *string
		wantName, wantMetadata *string
	}{
		{"sets both", &name, &metadata, &name, &metadata},
		{"NULL clears both", nil, nil, nil, nil},
	}
	for i, tt := range tests {
		updatedAt := t0 + int64(i) + 1
		updated, err := q.UpdateSession(ctx, platformsqlite.UpdateSessionParams{
			ID: session.ID, Name: tt.setName, Metadata: tt.setMetadata, UpdatedAt: updatedAt,
		})
		require.NoError(t, err, tt.name)
		want := session
		want.Name, want.Metadata, want.UpdatedAt = tt.wantName, tt.wantMetadata, updatedAt
		assert.Equal(t, want, updated, tt.name)
	}
	_, err := q.UpdateSession(ctx, platformsqlite.UpdateSessionParams{ID: newID(), UpdatedAt: t0})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestGetOrCreateSessionByExternalID(t *testing.T) {
	t.Parallel()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID

	created := createSession(t, q, projectID, "s", t0)
	metadata := "{}"
	assert.Equal(t, platformsqlite.Session{
		ID: created.ID, ProjectID: projectID, ExternalID: "s", Metadata: &metadata, CreatedAt: t0, UpdatedAt: t0,
	}, created, "a new session gets the default metadata")

	again := createSession(t, q, projectID, "s", t0+7)
	want := created
	want.UpdatedAt = t0 + 7
	assert.Equal(t, want, again, "an existing session keeps its id and refreshes updated_at")
}

// TestUpsertSessionContextFillsEmptyFields covers first-non-empty-wins for name and
// user_id: the first call inserts the stored value, the second brings the incoming one.
func TestUpsertSessionContextFillsEmptyFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID

	tests := []struct {
		name             string
		stored, in, want *string
	}{
		{"fills a missing value", nil, testutil.Ptr("in"), testutil.Ptr("in")},
		{"fills an empty value", testutil.Ptr(""), testutil.Ptr("in"), testutil.Ptr("in")},
		{"keeps a stored value", testutil.Ptr("stored"), testutil.Ptr("in"), testutil.Ptr("stored")},
		{"keeps a stored value on no value", testutil.Ptr("stored"), nil, testutil.Ptr("stored")},
		{"stores no empty value", nil, testutil.Ptr(""), nil},
	}
	for _, tt := range tests {
		upsert := func(id uuid.UUID, value *string, now int64) platformsqlite.Session {
			session, err := q.UpsertSessionContext(ctx, platformsqlite.UpsertSessionContextParams{
				ID: id, ProjectID: projectID, ExternalID: tt.name, Name: value, UserID: value, Metadata: "{}", Now: now,
			})
			require.NoError(t, err, tt.name)
			return session
		}
		stored := upsert(newID(), tt.stored, t0)
		got := upsert(newID(), tt.in, t0+1)

		want := stored
		want.Name, want.UserID, want.UpdatedAt = tt.want, tt.want, t0+1
		assert.Equal(t, want, got, tt.name)
	}
}

// TestUpsertSessionContextMergesMetadata checks that the merge gives what Postgres
// gives for `incoming || stored`, with a blank stored user_name dropped first.
func TestUpsertSessionContextMergesMetadata(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	projectID := createProject(t, q, "p", t0).ID

	tests := []struct {
		name   string
		stored *string // nil stores NULL
		in     string
		want   string
	}{
		{
			name: "the stored keys win, with the whole value", stored: testutil.Ptr(`{"a":{"x":1},"b":2}`),
			in: `{"a":{"y":2},"c":3}`, want: `{"a":{"x":1},"b":2,"c":3}`,
		},
		{
			name: "a stored null stays and wins", stored: testutil.Ptr(`{"a":null,"o":{"n":null}}`),
			in: `{"a":1,"o":{"m":1}}`, want: `{"a":null,"o":{"n":null}}`,
		},
		{
			name: "an incoming null is stored", stored: testutil.Ptr(`{}`),
			in: `{"a":null}`, want: `{"a":null}`,
		},
		{
			name: "values keep their JSON text", stored: testutil.Ptr(`{"t":true,"big":12345678901234567890}`),
			in:   `{"f":false,"x":0.30000000000000004,"s":"é \"q\"","arr":[1,null,{}]}`,
			want: `{"t":true,"big":12345678901234567890,"f":false,"x":0.30000000000000004,"s":"é \"q\"","arr":[1,null,{}]}`,
		},
		{
			name: "keys that need quoting in a path", stored: testutil.Ptr(`{"a.b":1,"k\"q":2,"":3}`),
			in: `{"a.b":9,"k\"q":9,"":9,"$":4}`, want: `{"a.b":1,"k\"q":2,"":3,"$":4}`,
		},
		{name: "stored NULL takes the incoming object", stored: nil, in: `{"a":1}`, want: `{"a":1}`},
		{name: "both empty", stored: testutil.Ptr(`{}`), in: `{}`, want: `{}`},
		{
			name: "a stored user_name wins", stored: testutil.Ptr(`{"user_name":"amy"}`),
			in: `{"user_name":"bob"}`, want: `{"user_name":"amy"}`,
		},
		{
			name: "an empty stored user_name is filled", stored: testutil.Ptr(`{"user_name":""}`),
			in: `{"user_name":"bob"}`, want: `{"user_name":"bob"}`,
		},
		{
			name: "a null stored user_name is filled", stored: testutil.Ptr(`{"user_name":null}`),
			in: `{"user_name":"bob"}`, want: `{"user_name":"bob"}`,
		},
		{
			name: "a blank stored user_name is dropped", stored: testutil.Ptr(`{"user_name":"","a":1}`),
			in: `{}`, want: `{"a":1}`,
		},
		{
			name: "a stored user_name false is not blank", stored: testutil.Ptr(`{"user_name":false}`),
			in: `{"user_name":"bob"}`, want: `{"user_name":false}`,
		},
	}
	for _, tt := range tests {
		session := createSession(t, q, projectID, tt.name, t0)
		_, err := q.UpdateSession(ctx, platformsqlite.UpdateSessionParams{ID: session.ID, Metadata: tt.stored, UpdatedAt: t0})
		require.NoError(t, err, tt.name)

		got, err := q.UpsertSessionContext(ctx, platformsqlite.UpsertSessionContextParams{
			ID: newID(), ProjectID: projectID, ExternalID: tt.name, Metadata: tt.in, Now: t0 + 1,
		})
		require.NoError(t, err, tt.name)
		require.NotNil(t, got.Metadata, tt.name)
		assertJSONEqual(t, tt.want, *got.Metadata)
	}
}
