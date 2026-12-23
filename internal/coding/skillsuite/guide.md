# How to write a test for a skill

You write one file, and the person starts the test. The test does each task several times with the skill and
without it, in copies of the project, and compares how often the result is right.

Write the file to `%s/<name>/test.json`. The folder is outside of the project on purpose, so that no run finds the
answers. Choose a short name of small letters, digits and dashes. Then run `continua skills check <name>`, which costs
nothing, and repair what it says. At the end tell the person to run `continua skills test <name>` in their terminal.
Don't start it yourself: it uses a part of the limit of their plan, or costs money with an API key.

## What makes a test good

1. Read the skill and write its promise: one sentence that says what gets better with it.
2. Ask what the person would ask. Never name the skill, and don't repeat its rules in the request. If the request
   says all that the skill knows, the test shows nothing.
3. Take tasks in which the skill can make a difference: ones that need what only the skill knows, or a rule that
   an agent would not follow without it. But everything that a check wants must be in the request or belong to the
   promise. Otherwise the side without the skill fails for no good reason.
4. Take 8 different tasks, not one task with 8 names. Real requests from earlier work are best.
5. Files that the project ignores, and folders such as `node_modules`, do not count as changes. A check about a file
   above 1 MB, or a link that leads out of the project, fails.
6. Each task must be done with files in the project, in a few minutes, without the internet and without a question to
   the person.
7. Check the result, not the way to it. A check that accepts only one wording fails good answers. `right` is
   a good answer in full, and `wrong` is the mistake that an agent without the skill would most likely make.
8. Don't look at results and then change tasks until the skill wins.

## The file

```json
{
  "skill": "release-notes",
  "project": "/home/me/shop",
  "promise": "Notes about a release are in the form that the shop team reads.",
  "tasks": [
    {
      "name": "search-box",
      "ask": "Write the notes for release 2.4 to notes/2.4.md. It has the new search box.",
      "checks": [
        {"file": "notes/2.4.md", "matches": "(?m)^Changed: "},
        {"file": "notes/2.4.md", "lacks": "TODO"},
        {"only": ["notes/"]}
      ],
      "right": {"notes/2.4.md": "Changed: the search box is new.\n"},
      "wrong": {"notes/2.4.md": "# Release 2.4\n\n- New search box\n"}
    }
  ]
}
```

`skill` is the name of its folder in `.claude/skills` of the project or of the person. Skills of plugins can't be
tested yet, and neither can one of the person whose folder is a link and has more files than SKILL.md. The project
needs Git and at least one commit. A test needs 6 to 12 tasks.

A task passes when all its checks hold. A check has one condition:

| Condition | Holds when |
|---|---|
| `"is": "text"` | the file has just this text; spaces at its start and end do not count |
| `"has": "text"`, `"lacks": "text"` | the text is in it, or is not |
| `"matches": "pattern"`, `"matches_not": "pattern"` | the pattern (RE2, as in Go) is in it, or is not |
| `"same": true` | the file is as it was |
| `"gone": true` | the file is not there |
| `"only": ["a.txt", "notes/"]` | no other file was changed; a folder ends with a slash |
| `"most_added": 30` | the run added at most so many lines that are not empty |

`"file"` is the path in the project. Without it, `has`, `lacks`, `matches`, `matches_not` and `most_added` look at all
lines that the run added. No check can run a command, so a test can't yet say if the tests of the project pass.

`right` and `wrong` have the whole text of each file that such an answer writes. `null` deletes a file.

## Does the agent open the skill at all?

A file can have `requests` too, or only them. Each is one request, and the runs stop as soon as the agent opened the
skill or began to work:

```json
"requests": [
  {"kind": "named", "ask": "Write the release notes for 2.4."},
  {"kind": "unnamed", "ask": "Tell the shop team what is new since Monday."},
  {"kind": "near", "ask": "Release the lock on the orders table."},
  {"kind": "far", "ask": "Why is the login page slow?"}
]
```

It needs 6 of the kind `named` (needs the skill, with words of its description), 6 `unnamed` (needs it, in other
words) and 8 `near` (sounds like it, but does not need it). `far` ones are optional.
