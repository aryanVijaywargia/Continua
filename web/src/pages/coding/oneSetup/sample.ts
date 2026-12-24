/** Made-up projects whose agents have different setups. Nothing here is read from a computer yet. */

import type { CodingAgentId } from '../../../api/coding';

export type Agent = Extract<CodingAgentId, 'claude_code' | 'codex'>;
export const AGENTS: readonly Agent[] = ['claude_code', 'codex'];

export interface Rule {
  id: string;
  /** The heading that it is below. */
  section: string;
  text: string;
  /** The agents that get it now. */
  gets: readonly Agent[];
  /** Why only one agent can do something with it. */
  only?: string;
  /** Stands below it, such as when it was added. */
  note?: string;
}

/** Two rules of different files about the same thing, which only somebody who reads them can find. */
export interface Pair {
  id: string;
  kind: 'contradict' | 'same';
  about: string;
  claude_code: string;
  codex: string;
}

export interface Skill {
  name: string;
  has: Agent;
  /** What the other agent needs to know besides the file. */
  extra?: string;
  /** Why it stays where it is. */
  stays?: string;
}

/** A skill that both have, with another text. */
export interface TwoSkills {
  name: string;
  changed: Record<Agent, string>;
  text: Record<Agent, string>;
}

export interface Hook {
  title: string;
  file: string;
  says: string;
  /** What the person can tell an agent. Absent when the other agent has nothing like it. */
  prompt?: string;
}

export interface Server {
  name: string;
  gets: readonly Agent[];
  says: string;
}

export interface SetupProject {
  id: string;
  name: string;
  /** `files`: both have rules. `one_file`: only Claude Code has. `drift`: they had one file already. */
  kind: 'files' | 'one_file' | 'drift' | 'tool';
  sessions: Record<Agent, number>;
  rules: readonly Rule[];
  pairs: readonly Pair[];
  skills: readonly Skill[];
  twoSkills: readonly TwoSkills[];
  hooks: readonly Hook[];
  servers: readonly Server[];
}

const BOTH = AGENTS;
const CLAUDE: readonly Agent[] = ['claude_code'];
const CODEX: readonly Agent[] = ['codex'];

const REVIEW = [
  '---',
  'name: review-pr',
  'description: Review a pull request before it is merged. Use it when the user asks for a review.',
  '---',
  '',
  '1. Read the whole diff.',
  '2. Look for missing tests.',
];

const quill: SetupProject = {
  id: 'r-4b1e07',
  name: 'quill-parser',
  kind: 'files',
  sessions: { claude_code: 7, codex: 2 },
  rules: [
    {
      id: 'test',
      section: 'Tests',
      text: 'Run `go test ./...` before you say that something works.',
      gets: BOTH,
    },
    { id: 'table', section: 'Tests', text: 'Write table tests.', gets: BOTH },
    {
      id: 'golden',
      section: 'Tests',
      text: 'Never edit the files in `testdata/golden` by hand.',
      gets: BOTH,
    },
    {
      id: 'errors',
      section: 'Code',
      text: 'Keep the old error messages, because scripts read them.',
      gets: BOTH,
    },
    {
      id: 'push',
      section: 'Git',
      text: 'Never push to `main`. Open a pull request.',
      gets: CLAUDE,
    },
    {
      id: 'vet',
      section: 'Tests',
      text: 'Run `go vet ./...` after each change in `cmd/`.',
      gets: CLAUDE,
    },
    { id: 'errfile', section: 'Code', text: 'Put new errors into `errors.go`.', gets: CLAUDE },
    {
      id: 'deps-c',
      section: 'Code',
      text: 'Ask before you add a dependency.',
      gets: CLAUDE,
    },
    {
      id: 'log-c',
      section: 'Git',
      text: 'Add a line to `CHANGELOG.md` in each pull request.',
      gets: CLAUDE,
    },
    {
      id: 'width-c',
      section: 'Code',
      text: 'A line has at most 100 characters.',
      gets: CLAUDE,
    },
    {
      id: 'explore',
      section: 'Code',
      text: 'Use the Explore subagent to search in more than three folders.',
      gets: CLAUDE,
      only: 'The Explore subagent is a part of Claude Code.',
    },
    { id: 'rg', section: 'Code', text: 'Search with `rg` and not with `grep`.', gets: CODEX },
    {
      id: 'deps-x',
      section: 'Code',
      text: 'Add small dependencies without asking.',
      gets: CODEX,
    },
    {
      id: 'log-x',
      section: 'Git',
      text: 'Don’t edit `CHANGELOG.md`. The release script writes it.',
      gets: CODEX,
    },
    { id: 'width-x', section: 'Code', text: 'Keep lines under 101 characters.', gets: CODEX },
    {
      id: 'network',
      section: 'Code',
      text: 'Leave the sandbox only for `go mod download`.',
      gets: CODEX,
      only: 'It is about the sandbox of Codex.',
    },
  ],
  pairs: [
    {
      id: 'deps',
      kind: 'contradict',
      about: 'New dependencies',
      claude_code: 'deps-c',
      codex: 'deps-x',
    },
    { id: 'log', kind: 'contradict', about: 'The changelog', claude_code: 'log-c', codex: 'log-x' },
    { id: 'width', kind: 'same', about: 'Long lines', claude_code: 'width-c', codex: 'width-x' },
  ],
  skills: [
    { name: 'table-cases', has: 'claude_code' },
    { name: 'explain-grammar', has: 'claude_code' },
    { name: 'bench-compare', has: 'codex' },
    {
      name: 'release',
      has: 'claude_code',
      extra:
        'Claude Code never starts it by itself, only you do. Codex gets a small file with the same limit.',
    },
    {
      name: 'pr-summary',
      has: 'claude_code',
      stays:
        'Claude Code runs a command in it before it reads the text. Codex would see only the command.',
    },
    {
      name: 'reset-database',
      has: 'claude_code',
      stays:
        'It forbids some tools while it runs. Codex does not know this limit, so the protection would be gone.',
    },
  ],
  twoSkills: [
    {
      name: 'review-pr',
      changed: { claude_code: '3 days ago', codex: '2 months ago' },
      text: {
        claude_code: [
          ...REVIEW,
          '3. Check that the old error messages are still there.',
          '4. Say what you did not check.',
        ].join('\n'),
        codex: [...REVIEW, '3. Give it a grade from 1 to 5.'].join('\n'),
      },
    },
  ],
  hooks: [
    {
      title: 'Stops dangerous commands',
      file: '.claude/hooks/block-dangerous.sh',
      says: 'Codex has no hook like it. The same script can work there, but somebody has to test it.',
      prompt:
        'In ~/projects/quill-parser, Claude Code has a hook that stops dangerous commands: .claude/hooks/block-dangerous.sh, set up in .claude/settings.json. Set it up for Codex too, in .codex/hooks.json. Use the same script, and do not change what Claude Code has. First call the script with one command that it must stop and one that it must let through, in the form that Codex sends. Show me both results and the change before you save it. Then tell me to open /hooks in Codex and trust the hook, because it does not run before that.',
    },
    {
      title: 'Stops edits of the golden files',
      file: '.claude/hooks/protect-golden.sh',
      says: 'The same script would not work in Codex. Codex names the changed files in another form, so the script would let each edit through.',
      prompt:
        'In ~/projects/quill-parser, Claude Code has a hook that stops edits of testdata/golden: .claude/hooks/protect-golden.sh, set up in .claude/settings.json. It reads tool_input.file_path. Codex sends an edit as apply_patch, with the patch in tool_input.command, so the script finds no file there and lets the edit through. Write a script for Codex that reads the file names from the patch, and set it up in .codex/hooks.json. Do not change what Claude Code has. Test it with one patch that it must stop and one that it must let through. Show me both results and the change before you save it. Then tell me to open /hooks in Codex and trust the hook, because it does not run before that.',
    },
    {
      title: 'Plays a sound when Claude Code waits for you',
      file: '.claude/hooks/ding.sh',
      says: 'Codex has no hook for this moment. It protects nothing, so there is nothing to do.',
    },
  ],
  servers: [
    { name: 'go-docs', gets: BOTH, says: 'Both agents have it.' },
    {
      name: 'tracker',
      gets: CLAUDE,
      says: 'Its settings have a key. Continua does not show it or copy it.',
    },
    { name: 'browser', gets: CLAUDE, says: 'Its settings have no key.' },
  ],
};

const harbor: SetupProject = {
  id: 'r-2d77f0',
  name: 'harbor-api',
  kind: 'one_file',
  sessions: { claude_code: 2, codex: 8 },
  rules: [
    {
      id: 'pytest',
      section: 'Tests',
      text: 'Run the tests with `uv run pytest -q`.',
      gets: CLAUDE,
    },
    { id: 'services', section: 'Tests', text: 'Start Postgres and Redis first.', gets: CLAUDE },
    {
      id: 'migrations',
      section: 'Database',
      text: 'Never change a migration that is already on `main`.',
      gets: CLAUDE,
    },
    { id: 'utc', section: 'Database', text: 'Store each time in UTC.', gets: CLAUDE },
    { id: 'types', section: 'Code', text: 'Give each function type hints.', gets: CLAUDE },
  ],
  pairs: [],
  skills: [],
  twoSkills: [],
  hooks: [],
  servers: [{ name: 'postgres', gets: BOTH, says: 'Both agents have it.' }],
};

const tidepool: SetupProject = {
  id: 'r-91c2aa',
  name: 'tidepool-shop',
  kind: 'drift',
  sessions: { claude_code: 8, codex: 4 },
  rules: [
    { id: 'vitest', section: 'Tests', text: 'Run the tests with `pnpm vitest run`.', gets: BOTH },
    { id: 'cents', section: 'Code', text: 'Keep prices in cents.', gets: BOTH },
    {
      id: 'seed',
      section: 'Code',
      text: 'Fill the database with `pnpm --filter api db:seed`.',
      gets: BOTH,
    },
    { id: 'text', section: 'Code', text: 'Put texts for customers into `locales/`.', gets: BOTH },
    {
      id: 'round',
      section: 'Code',
      text: 'Round the total once, after all discounts.',
      gets: CLAUDE,
      note: 'Added 5 days ago',
    },
    {
      id: 'orders',
      section: 'Code',
      text: 'Never delete an order. Mark it as cancelled.',
      gets: CLAUDE,
      note: 'Added yesterday',
    },
  ],
  pairs: [],
  skills: [],
  twoSkills: [],
  hooks: [],
  servers: [],
};

const ferry: SetupProject = {
  id: 'r-c05d3e',
  name: 'ferry-maps',
  kind: 'tool',
  sessions: { claude_code: 6, codex: 5 },
  rules: [],
  pairs: [],
  skills: [],
  twoSkills: [],
  hooks: [],
  servers: [],
};

export const SETUP_PROJECTS: readonly SetupProject[] = [quill, harbor, tidepool, ferry];
