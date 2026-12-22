package coding

import (
	"slices"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// failedTimes is how many failures of one command make a fact.
const failedTimes = 3

// changeNothing are the tools that change no file of a project. Any other tool can.
var changeNothing = []string{
	"Read", "Grep", "Glob", "LS", "NotebookRead", "WebFetch", "WebSearch", "TodoRead", "TodoWrite", "ToolSearch", "Skill",
	"Task", "Agent", "TaskCreate", "TaskGet", "TaskList", "TaskOutput", "TaskUpdate", "BashOutput",
	"AskUserQuestion", "EnterPlanMode", "ExitPlanMode",
	"spawn_agent", "tool_search", "update_plan", "view_image", "web_search",
}

// setProblems finds the two problems that need the order of the steps.
func (u *Update) setProblems(session int64, row *codingsqlite.SetTotalsParams) error {
	check, err := u.q.LastCheck(u.ctx, session)
	if err != nil && !isNoRows(err) {
		return err
	}
	if deref(check.CheckVerdict) == "failed" {
		unknown, err := u.q.RanWithoutResult(u.ctx, codingsqlite.RanWithoutResultParams{
			Session: session, Since: check.StartedAt, Program: deref(check.Program), Subcommand: deref(check.Subcommand),
		})
		if err != nil {
			return err
		}
		// Without the text of the commands, what was known before is the best answer.
		if unknown == 0 || check.Program == nil && check.WasKnown == 1 {
			row.FailedCheckSource, row.FailedCheckSeq = &check.Source, &check.Seq
		}
	}

	commands, err := u.q.ListFailedOften(u.ctx, codingsqlite.ListFailedOftenParams{Session: session, Times: failedTimes})
	if err != nil {
		return err
	}
	var changes []codingsqlite.ListChangesRow
	if len(commands) > 0 {
		if changes, err = u.q.ListChanges(u.ctx, session); err != nil {
			return err
		}
		changes = slices.DeleteFunc(changes, func(c codingsqlite.ListChangesRow) bool { return slices.Contains(changeNothing, c.Name) })
	}
	for i := range commands {
		command := &commands[i]
		times, first, err := u.failuresInARow(command, changes)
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
func (u *Update) failuresInARow(command *codingsqlite.ListFailedOftenRow, changes []codingsqlite.ListChangesRow) (times, first int64, err error) {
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
			before := inRow[len(inRow)-1].StartedAt
			if slices.ContainsFunc(changes, func(c codingsqlite.ListChangesRow) bool {
				return c.StartedAt <= run.StartedAt && max(c.StartedAt+1, c.EndedAt) > before && deref(c.Command) != command.Command
			}) {
				inRow = nil
			}
		}
		if inRow = append(inRow, run); int64(len(inRow)) > times {
			times, first = int64(len(inRow)), inRow[0].Seq
		}
	}
	return times, first, nil
}
