package coding

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func TestTruth(t *testing.T) {
	// Twelve sessions, one each day. A letter is one of them: x had the failure, o used the
	// command without it, and . did neither.
	for days, want := range map[string]Truth{
		"xxx.........": NotKnown,
		"........xxx.": StillTrue,
		".......xxxo.": NotKnown,
		"xxx......ooo": NoLonger,
		"xxx.......oo": NotKnown,
		"xx.oo.o.x...": StillTrue,
		"xx.oo.x.....": NotKnown,
	} {
		var sessions []*Session
		var cases, uses []*run
		for i, day := range days {
			s := &Session{ID: fmt.Sprint(i), StartedAt: time.Unix(int64(i)*86400, 0)}
			sessions = append(sessions, s)
			r := &run{session: s, at: s.StartedAt.Add(time.Hour)}
			if day == 'x' {
				cases = append(cases, r)
			}
			if day != '.' {
				uses = append(uses, r)
			}
		}
		assert.Equal(t, want, truth(sessions, cases, uses), days)
	}
}

func habitsOf(t *testing.T, db *DB, kind HabitKind) (found []Habit) {
	t.Helper()
	habits, err := db.Habits(context.Background(), &Filter{})
	require.NoError(t, err)
	for i := range habits {
		if habits[i].Kind == kind {
			found = append(found, habits[i])
		}
	}
	return found
}

func TestHabits_NoFailingCommand(t *testing.T) {
	rare := make([]*history, 0, 15)
	for i := range 3 {
		rare = append(rare, day(9-i, "x").sh("make preview", "make: *** No rule to make target 'preview'.  Stop.", agentlog.Failed))
	}
	for i := range 12 {
		rare = append(rare, day(20+i, "x").sh("make preview", "", agentlog.OK))
	}
	each := func(command, output string, mark agentlog.Mark) (histories []*history) {
		for i := range 4 {
			histories = append(histories, day(9-i, "x").sh(command, output, mark))
		}
		return histories
	}
	for name, histories := range map[string][]*history{
		"one that nearly always works": rare,
		"a look at a missing file":     each("cat a.txt", "cat: a.txt: No such file or directory", agentlog.Failed),
		"a search without a match":     each("rg pattern", "", agentlog.Failed),
		"no permission":                each("make deploy", "make: Permission denied", agentlog.Failed),
		"a failed check":               each("go test ./...", failOutput, agentlog.Failed),
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, histories...)
			assert.Empty(t, habitsOf(t, db, HabitFailing))
		})
	}
}

// What another command solved is a finding, and not a habit too.
func TestHabits_AFindingSaysMore(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, append(quietDays(),
		failThen(9, missingScript, agentlog.Failed, "pnpm --filter web check"),
		failThen(8, missingScript, agentlog.Failed, "pnpm --filter web check"),
		failThen(7, missingScript, agentlog.Failed, "pnpm --filter web check"))...)
	theFinding(t, db, FindingWorkedInstead)
	assert.Empty(t, habitsOf(t, db, HabitFailing))
}
