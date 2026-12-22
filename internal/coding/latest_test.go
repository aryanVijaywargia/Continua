package coding

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLatest(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	for i, folder := range []string{"shop", "blog", "shop", "shop", "blog"} {
		storeIn(t, db, string(rune('a'+i)), "/home/dev/"+folder, start.Add(time.Duration(i)*time.Hour))
	}
	storeIn(t, db, "homeless", "", start.Add(-time.Hour))

	type part struct {
		name  string
		total int
		ids   []string
	}
	latest := func(filter Filter) (parts []part) {
		projects, err := db.Latest(ctx, &filter, 2)
		require.NoError(t, err)
		for _, project := range projects {
			parts = append(parts, part{project.Repository.Name, project.Total, idsOf(project.Sessions)})
			assert.NotEmpty(t, project.Sessions[0].Versions, "with its details")
		}
		return parts
	}
	assert.Equal(t, []part{{"blog", 2, []string{"e", "b"}}, {"shop", 3, []string{"d", "c"}}, {"", 1, []string{"homeless"}}}, latest(Filter{}))
	assert.Equal(t, []part{{"shop", 1, []string{"a"}}, {"", 1, []string{"homeless"}}}, latest(Filter{To: start.Add(30 * time.Minute)}))
	assert.Empty(t, latest(Filter{Machines: []string{"other"}}))
}
