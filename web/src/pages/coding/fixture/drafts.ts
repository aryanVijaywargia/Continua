/** Fills the template of a skill or an eval from a finding, as the server will. No model does it. */

import type {
  CodingAgentId,
  CodingDraft,
  CodingDraftKind,
  CodingFinding,
} from '../../../api/coding';
import type { Found, FoundCase } from './findings';

const SKILL_FOLDERS: Record<CodingAgentId, string> = {
  claude_code: '.claude/skills',
  codex: '.agents/skills',
  gemini_cli: '.gemini/skills',
  opencode: '.agents/skills',
  antigravity: '.agents/skills',
  pi: '.agents/skills',
  grok: '.agents/skills',
  cursor: '.agents/skills',
};

/** What the history does not say, so the user has to. */
const FILL_IN = 'FILL IN';

/** What one finding says, in the parts that a skill and an eval need. */
interface Lesson {
  name: string;
  /** When the agent needs the skill, and what the skill does. */
  use: string;
  steps: readonly string[];
  /** How the agent sees that the skill did its work. */
  check: string;
  /** What the sessions say that can help the user to write the test of the eval. */
  hint?: string;
}

export function writeDraft({ cases, finding }: Found, kind: CodingDraftKind): CodingDraft {
  const lesson = lessonOf(finding, cases);
  return kind === 'skill'
    ? {
        kind,
        folder: `${SKILL_FOLDERS[finding.agent]}/${lesson.name}`,
        files: [{ path: 'SKILL.md', text: skillText(lesson) }],
      }
    : {
        kind,
        folder: `evals/${lesson.name}`,
        files: evalFiles(lesson, cases),
      };
}

function lessonOf(finding: CodingFinding, cases: readonly FoundCase[]): Lesson {
  const { not_seen_again, repeated, unmarked_failures, worked_instead } = finding;
  if (unmarked_failures) {
    const { check } = unmarked_failures;
    const command = cases[0].step.title?.split(/ 2>&1|;| >/)[0] ?? check;
    return {
      name: `run-${nameOf(check)}`,
      use: `Use before you run ${check}, a build or lint in this repository. Keeps a failed check visible.`,
      steps: [
        'Start the command with `set -o pipefail`.',
        'Put no other command after it.',
        `Shorten the output only with \`tail\`, as in \`set -o pipefail; ${command} 2>&1 | tail -20\`.`,
      ],
      check:
        'A run that prints a failure also ends with an error. If it does not, run it again without the pipe.',
      hint: `The check of this repository: ${command}`,
    };
  }
  if (worked_instead) {
    const { failed_command, worked_command } = worked_instead;
    return {
      name: nameOf(worked_command),
      use: `Use when you need \`${failed_command}\` in this repository. Has the command that worked here.`,
      steps: [
        `Run \`${worked_command}\`.`,
        `Do not start with \`${failed_command}\`. It failed here.`,
      ],
      check: 'The command ends without an error.',
      hint: `The command that worked: ${worked_command}`,
    };
  }
  if (repeated) {
    const { commands = [] } = repeated;
    return {
      name: 'start-work',
      use: `${FILL_IN}: say when an agent needs these commands, for example at the start of a task.`,
      steps: [
        ...commands.map((command) => `Run \`${command}\`.`),
        'If a command fails, stop and say which one.',
      ],
      check: 'Each command ends without an error.',
    };
  }
  const command = not_seen_again?.command ?? FILL_IN;
  return {
    name: nameOf(command),
    use: FILL_IN,
    steps: [],
    check: FILL_IN,
    hint: `The command that failed before: ${command}`,
  };
}

/** A short name for a file, from the words of a command. */
const nameOf = (command: string) =>
  (command.match(/[a-z]+/g) ?? [])
    .filter((word) => !['filter', 'node', 'npm', 'pnpm', 'run'].includes(word))
    .slice(0, 3)
    .join('-');

const numbered = (lines: readonly string[]) =>
  lines.map((line, index) => `${index + 1}. ${line}`).join('\n');

function skillText({ check, name, steps, use }: Lesson): string {
  const words = name.replace(/-/g, ' ');
  return `---
name: ${name}
description: ${JSON.stringify(use)}
---

# ${words[0].toUpperCase()}${words.slice(1)}

${numbered(steps)}

## Check the result

${check}
`;
}

/** A task folder of Harbor, with the newest session that had the problem as the task. */
function evalFiles({ hint, name }: Lesson, cases: readonly FoundCase[]): CodingDraft['files'] {
  const { requests, session } = cases.at(-1)!.built;
  const prompt = requests.find((request) => !request.inherited)?.prompt ?? session.title ?? FILL_IN;
  return [
    { path: 'instruction.md', text: `${prompt}\n` },
    {
      path: 'task.toml',
      text: `version = "1.0"

[metadata]
category = "${name}"

[agent]
timeout_sec = 1800.0

[verifier]
timeout_sec = 600.0

[environment]
build_timeout_sec = 600.0
cpus = 2
`,
    },
    {
      path: 'environment/Dockerfile',
      text: `# ${FILL_IN}: an image with the tools of ${session.repository.name}
FROM ${FILL_IN}

WORKDIR /app

# ${FILL_IN}: the address of the repository, and the commit before the task.
# The session was on the branch ${session.branch ?? FILL_IN}. The history does not have the commit.
RUN git clone ${FILL_IN} . && git checkout ${FILL_IN}
`,
    },
    {
      path: 'tests/test.sh',
      text: `#!/bin/bash
# ${FILL_IN}: a command that fails before the task is done and passes after it. Try both.
${hint ? `# ${hint}\n` : ''}cd /app
if ${FILL_IN}; then
  echo 1 > /logs/verifier/reward.txt
else
  echo 0 > /logs/verifier/reward.txt
fi
`,
    },
  ];
}
