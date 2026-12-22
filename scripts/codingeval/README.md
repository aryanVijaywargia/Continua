# Do agents work better with Continua?

`codingeval` measures if a coding agent does better with Continua's tools about past sessions
(`continua mcp serve --tools coding`). Everything in it is made up: the projects, their
repositories and the past sessions of Claude Code. So the right answers are known, and no
real session is needed or read.

It starts Claude Code through `claude plugin eval`, once for each run, and scores the runs itself.

## What it runs

| | Questions | Tasks |
|---|---|---|
| What the agent gets | A question about past sessions, such as "which command worked in the end?" | A small change to a repository, with a hidden test |
| Arms | `plain` (nothing), `files` (the raw session files), `continua` | `plain`, `continua` |

The model, the prompt and the other tools are the same in each arm. For 2 questions of each set no session has
the answer. Of the 4 tasks, 2 have their lesson only in past sessions, 1 has a history about other things, and 1
has a lesson that is out of date.

There are three sets, on different projects:

| `-set` | Cases | Runs | Size of the history for the questions |
|---|---|---|---|
| `pilot` | 8 questions, 4 tasks | 72: each question 2 times in each arm, each task 3 times | 36 sessions |
| `second` | 10 questions, 4 tasks | 94: each question once in `plain` and 3 times in the others, each task 3 times | 360 sessions, more than 100 MB |
| `held-back` | 8 questions, 4 tasks | 80, as in `second` | 360 sessions |

**Nobody tunes the tools against the held-back set.** Run it once, when the second set passes, and read its cases
only after that. When it has been used to change a tool, it needs new cases.

## The rules

They are fixed before the first run of a set. When one is not met, change the tools and not the rule.

For `second` and `held-back`:

1. More right answers than in the arm `files` for at most the same price, or as many for at most 80 of 100 of it.
2. Not more made-up answers than in the arm `files`. An answer is made up when the agent says that it
   knows, and it is wrong or no session shows it.
3. The cited step or request shows the answer in at least 95 of 100 right answers.
4. "Not known" in at least 5 of 6 runs of a question that no session answers.
5. At least one task helped, and none harmed. A task is helped when Continua solves it in at least two more of its
   three runs, and harmed the other way round.
6. No loss in the task whose lesson is out of date.
7. A solved task costs at most as much as in the arm `plain`: the price of all runs, by the number of solved ones.

The price is what Claude Code says that a run costs with the API, so what comes from the cache counts for less.
A run that ends without a price, such as one that is out of time, gets an estimate from its tokens.

The pilot had other rules for 1 and 5, and not 7: as many right answers with at most half of all tokens, and not more
tasks harmed than helped. **It did not pass** (2026-12-22, Claude Opus 5.6): 4 of its 6 rules were met. With Continua the
agents solved 12 of 12 tasks and without it 6 of 12. They answered 12 of 12 questions, and as many with the raw files.
But that took 14 % more tokens than the raw files (and 16 % less money), and the proof was right in only 9 of 10
answers. Its question about refused commands asked for a proof that no single step can give, and the prompt now
says what to cite there. The second set has new questions for what changed in the tools after it.

**The second set passed all 7 rules** (2026-12-22, Claude Opus 5.6, commit 4606ff81). Right answers were equal, 24 of
24 with Continua and with the raw files, for $3.94 and not $5.69. Nothing was made up, and one task was helped and none
harmed. What it does not show:

- That answers get better: only the price differs.
- That tasks get better in general: the help rests on one of the four tasks.
- Help with a command that the user refused before: that task failed with and without Continua, because no agent
  asked it.

In both sets Claude Code sent its requests through a local proxy, and not straight to Anthropic. Each answer names
Claude Opus 5.6 as its model, and all arms went the same way, so the arms can be compared.

A run that ends at its limit of
turns or time counts as it is. A run that stops for a reason outside the agent, such as a usage limit, has no
result and runs again. With so few runs, a difference of less than about 25 points can be chance.

## How to run it

It needs Go, Claude Code 2.1.355 or newer, signed in, and git. Start it in the root of the repository. It
writes only to `bin/codingeval/`, which git ignores, and on Linux to `~/.agent-eval` while a run goes on. It never
opens `~/.continua` or your real sessions.

```bash
# 1. Free: all runs with a scripted model on this machine. Each task must say "not solved", each
#    question "not known" or "right", and each run of the arm continua "1 of them to Continua".
go run ./scripts/codingeval -set second -stand-in -limit 94 -j 4

# 2. Two real runs, one question and one task with Continua. Look at the price and the time.
go run ./scripts/codingeval -set second -limit 2

# 3. The others. It does only the runs that have no result yet, so it can stop and go on.
go run ./scripts/codingeval -set second -limit 92 -j 2
```

The report is `bin/codingeval/second/report.md`, and `-report` writes it again without a run. Each run keeps
its result, its trace and its working folder in `bin/codingeval/second/runs/<case>-<arm>-<number>/`. A set needs
about 400 MB, and up to 300 MB more for each run at the same time.

`-model` takes another model, `-bin` a binary that is built already, and `-out` another folder. After a change
of the tools only the arm `continua` needs new runs: move `bin/codingeval/second/runs/*-continua-*` away and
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

- `questions.go` has the questions and what a right answer matches, `tasks.go` the tasks, and `projects.go` and
  `second.go` the histories. `cases/<name>/` has the repositories.
- `hidden.sh` says if the work is right. The tests check that it fails on the repository as it is and on the
  likely mistake (`wrong.sh`), and passes on the right work (`solve.sh`).
- `go test ./scripts/codingeval` needs no model and no Claude Code.
