package coding

import (
	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// failedTimes is how many failures of one command make a fact.
const failedTimes = 3

// setProblems finds the two problems that need the order of the steps.
func (u *Update) setProblems(session int64, row *codingsqlite.SetTotalsParams) error {
	check, err := u.q.LastCheck(u.ctx, session)
	if err != nil && !isNoRows(err) {
		return err
	}
	if deref(check.CheckVerdict) == "failed" {
		row.FailedCheckSource, row.FailedCheckSeq = &check.Source, &check.Seq
	}

	commands, err := u.q.ListFailedOften(u.ctx, codingsqlite.ListFailedOftenParams{Session: session, Times: failedTimes})
	if err != nil {
		return err
	}
	for _, command := range commands {
		times, first, err := u.failuresInARow(session, &command)
		if err != nil {
			return err
		}
		if times >= failedTimes && times > row.FailedAgain {
			row.FailedAgain, row.FailedAgainSource, row.FailedAgainSeq = times, &command.Source, &first
		}
	}
	if row.FailedAgain > 0 {
		return nil
	}
	known, err := u.q.FailedAgainWithoutText(u.ctx, session)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	row.FailedAgain, row.FailedAgainSource, row.FailedAgainSeq = known.FailedAgain, &known.Source, &known.Seq
	return nil
}

// failuresInARow returns the longest row of failures of a command, and the seq of its first
// one. A row ends when the command did not fail, or when a file can have changed: the agent
// tried something else then.
func (u *Update) failuresInARow(session int64, command *codingsqlite.ListFailedOftenRow) (times, first int64, err error) {
	runs, err := u.q.ListRunsOfCommand(u.ctx, codingsqlite.ListRunsOfCommandParams{
		Source: command.Source, Request: command.Request, Command: &command.Command,
	})
	if err != nil {
		return 0, 0, err
	}
	var inRow []codingsqlite.ListRunsOfCommandRow
	for _, run := range runs {
		if deref(run.Mark) != string(agentlog.Failed) {
			inRow = nil
			continue
		}
		if len(inRow) > 0 {
			changed, err := u.q.ChangedBetween(u.ctx, codingsqlite.ChangedBetweenParams{
				Session: session, After: inRow[len(inRow)-1].StartedAt, Before: run.StartedAt,
			})
			if err != nil {
				return 0, 0, err
			}
			if changed != 0 {
				inRow = nil
			}
		}
		if inRow = append(inRow, run); int64(len(inRow)) > times {
			times, first = int64(len(inRow)), inRow[0].Seq
		}
	}
	return times, first, nil
}
