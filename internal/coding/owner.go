package coding

import (
	"database/sql"
	"errors"
	"slices"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

// finish gives each message that several files have one owner, and computes the totals of
// each session that this changes.
//
// The query ListWrongOwners has the order that picks the owner. The order depends on the stored
// messages only, and finish applies it to every session that the change can reach, so the
// order in which the files are read does not matter.
func (u *Update) finish() error {
	if u.removed {
		if err := dropUnused(u.ctx, u.q); err != nil {
			return err
		}
	}
	shared, err := u.addedShared()
	if err != nil {
		return err
	}
	if !shared && !u.moved && u.session.SharesMessages == 0 {
		if err := u.q.SetMessageRange(u.ctx, u.session.ID); err != nil {
			return err
		}
		return u.totals(u.session.ID)
	}
	moves, err := u.canMoveOwners()
	if err != nil {
		return err
	}
	if !shared && !moves {
		if err := u.q.SetLastMessage(u.ctx, u.session.ID); err != nil {
			return err
		}
		return u.totals(u.session.ID)
	}

	sharing, err := u.q.SharingSessions(u.ctx, u.session.ID)
	if err != nil {
		return err
	}
	return u.setOwners(unique(append(append(sharing, u.session.ID), u.affected...)))
}

// canMoveOwners reports whether the change can move the owner of a message that was shared
// before. Most changes are new messages at the end of a session that went on by itself
// before, and those cannot.
func (u *Update) canMoveOwners() (bool, error) {
	if u.removed {
		return true, nil
	}
	if len(u.added) == 0 {
		return false, nil
	}
	if first := u.session.FirstUnsharedAt; first == nil || u.addedFrom < *first {
		return true, nil
	}
	same, err := u.q.SameFirstMessage(u.ctx, u.session.ID)
	return same != 0, err
}

// addedShared reports whether another file has one of the messages that this Update added.
func (u *Update) addedShared() (bool, error) {
	for _, key := range u.added {
		found, err := u.q.InAnotherSource(u.ctx, codingsqlite.InAnotherSourceParams{Key: key, Source: u.source.ID})
		if err != nil || found != 0 {
			return found != 0, err
		}
	}
	return false, nil
}

// setOwners computes the owners of all messages of these sessions, which are one session
// whose messages changed and those that share some with it. The change can move the first
// unshared message of each of them, and with it the owner of a message that one of them
// shares with yet another session. That one keeps its own first unshared message.
func (u *Update) setOwners(sessions []int64) error {
	for _, session := range sessions {
		if err := u.q.SetSharedMessageRange(u.ctx, session); err != nil {
			return err
		}
	}
	wrong, err := u.q.ListWrongOwners(u.ctx, sessions)
	if err != nil {
		return err
	}
	reached := append(slices.Clone(u.affected), u.session.ID)
	for _, message := range wrong {
		row := codingsqlite.SetOwnerParams{ID: message.ID}
		if message.Owner != message.Source {
			row.Owner = &message.Owner
		}
		if err := u.q.SetOwner(u.ctx, row); err != nil {
			return err
		}
		reached = append(reached, message.Session)
	}
	for _, session := range unique(reached) {
		if err := u.totals(session); err != nil {
			return err
		}
	}
	return nil
}

func unique(ids []int64) []int64 {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
}

// totals computes the numbers of a session from its steps and requests.
func (u *Update) totals(session int64) error {
	steps, err := u.q.StepTotals(u.ctx, session)
	if err != nil {
		return err
	}
	requests, err := u.q.RequestTotals(u.ctx, session)
	if err != nil {
		return err
	}
	times, err := readTimes(u.ctx, u.q, session)
	if err != nil {
		return err
	}
	longest, err := u.q.LongestCommand(u.ctx, session)
	if err != nil {
		return err
	}
	inherited, err := u.q.CountInheritedSteps(u.ctx, session)
	if err != nil {
		return err
	}
	unmarked, err := u.q.CountUnmarkedFailures(u.ctx, session)
	if err != nil {
		return err
	}
	row := codingsqlite.SetTotalsParams{
		LengthUs:    times.length(),
		InputTokens: steps.InputTokens, CacheWriteTokens: steps.CacheWriteTokens,
		CacheReadTokens: steps.CacheReadTokens, OutputTokens: steps.OutputTokens,
		RequestCount: requests.Requests, StepCount: steps.Steps, InheritedSteps: inherited, ID: session,
		UnmarkedFailures: unmarked, BlockedCalls: steps.BlockedCalls, Compactions: steps.Compactions,
		SubagentOutputTokens: steps.SubagentOutputTokens,
		CostNanos:            steps.CostNanos, UnpricedAnswers: steps.UnpricedAnswers,
	}
	if longest >= 0 {
		row.LongestCommandUs = &longest
	}
	for _, at := range []int64{steps.FirstAt, requests.FirstAt} {
		if at != 0 && (row.StartedAt == nil || at < *row.StartedAt) {
			row.StartedAt = &at
		}
	}
	if last := max(steps.LastAt, requests.LastAt); last != 0 {
		row.LastActivityAt = &last
	}
	from, err := u.q.ContinuedFrom(u.ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		from, err = u.q.Follows(u.ctx, session)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		row.ContinuedFrom = &from
	}
	if err := u.setProblems(session, &row); err != nil {
		return err
	}
	if err := u.setSaid(session, &row); err != nil {
		return err
	}
	if err := u.setSpending(session, &row); err != nil {
		return err
	}
	if err := u.q.SetTotals(u.ctx, row); err != nil {
		return err
	}
	return u.setActivity(session)
}
