# Do agents work better with Continua?

`codingeval` measures if a coding agent does better with Continua's tools about past sessions
(`continua mcp serve --tools coding`). Everything in it is made up: the projects, their
repositories and about 100 past sessions of Claude Code. So the right answers are known, and no
real session is needed or read.

It starts Claude Code through `claude plugin eval`, once for each run, and scores the runs itself.

## What it runs

| | Questions | Tasks |
|---|---|---|
| What the agent gets | A question about past sessions, such as "which command worked in the end?" | A small change to a repository, with a hidden test |
| Cases | 8, and for 2 of them no session has the answer | 4: for 2 the lesson is only in past sessions, for 1 the history is about other things, for 1 its lesson is out of date |
| Arms | `plain` (nothing), `files` (the raw session files), `continua` | `plain`, `continua` |
| Runs of each case and arm | 2 | 3 |

That is 48 + 24 = 72 runs. The model, the prompt and the other tools are the same in each arm.

There is a second set of 8 questions and 4 tasks, on other projects: `-held-back`. **Nobody tunes the
tools against it.** Run it once, when the pilot passes, and read its cases only after that. When it has been
used to change a tool, it needs new cases.

## The rules

They were fixed before the first run. When one is not met, change the tools and not the rule.

1. More right answers than in the arm `files`, or as many with at most half the tokens.
2. Not more made-up answers than in the arm `files`. An answer is made up when the agent says that it
   knows, and it is wrong or no session shows it.
3. The cited step or request shows the answer in at least 95 of 100 right answers.
4. "Not known" in at least 5 of 6 runs of a question that no session answers. In the pilot that means all 4.
5. Not more tasks harmed than helped. A task is helped when Continua solves it in at least two more of its
   three runs, and harmed the other way round.
6. No loss in the task whose lesson is out of date.

Tokens are all that the model read and wrote, those from the cache included. A run that ends at its limit of
turns or time counts as it is. A run that stops for a reason outside the agent, such as a usage limit, has no
result and runs again. With so few runs, a difference of less than about 25 points can be chance.

## How to run it

It needs Go, Claude Code 2.1.355 or newer, signed in, and git. Start it in the root of the repository. It
writes only to `bin/codingeval/`, which git ignores, and on Linux to `~/.agent-eval` while a run goes on. It never
opens `~/.continua` or your real sessions.

```bash
# 1. Free: all 72 runs with a scripted model on this machine. Each task must say "not solved", each
#    question "not known" or "right", and each run of the arm continua "1 of them to Continua".
go run ./scripts/codingeval -stand-in -limit 72 -j 4

# 2. Two real runs, one question and one task with Continua. Look at the tokens and the time.
go run ./scripts/codingeval -limit 2

# 3. The other 70. It does only the runs that have no result yet, so it can stop and go on.
go run ./scripts/codingeval -limit 70 -j 2
```

The report is `bin/codingeval/pilot/report.md`, and `-report` writes it again without a run. Each run keeps
its result, its trace and its working folder in `bin/codingeval/pilot/runs/<case>-<arm>-<number>/`.

`-model` takes another model, `-bin` a binary that is built already, and `-out` another folder. After a change
of the tools only the arm `continua` needs new runs: move `bin/codingeval/pilot/runs/*-continua-*` away and
start step 3 again. Don't mix models or versions of Claude Code in one folder.

## What to know

- The runner confines the shell of the agent. On Linux that needs `bubblewrap` and `socat`. On a Mac the
  git of Apple can't run in there, so the setup of each run gives the agent the one of Homebrew when there is one.
- The repositories need only `sh`, `awk` and `cksum`. No run needs the network.
- On a Mac the sandbox hides your home folder from the agent, and so the answers. On Linux it does not. A run
  that touched files of the test is marked, counts for nothing, and runs again at the next start.
- The hidden tests run the scripts that the agent wrote, outside the sandbox, in a copy of its folder with an
  empty environment.
- The two services that a task needs, for rates and for stock, are played by a script. It checks the name of the
  profile by a checksum, so reading the script does not give the name away.

## Changing it

- `questions.go` has the questions and what a right answer matches, `tasks.go` the tasks, and `projects.go` the
  histories. `cases/<name>/` has the repositories.
- `hidden.sh` says if the work is right. The tests check that it fails on the repository as it is and on the
  likely mistake (`wrong.sh`), and passes on the right work (`solve.sh`).
- `go test ./scripts/codingeval` needs no model and no Claude Code.
