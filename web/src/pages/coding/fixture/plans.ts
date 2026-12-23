/**
 * What happens in each made-up session. Every repository, prompt, file and output here is
 * invented. `world.ts` turns the plans into sessions with steps, times and tokens.
 */

import type { CodingAgentId, CodingFact } from '../../../api/coding';

/** How one run of a check ends: passed, failed with a mark, failed without one, or not clear. */
export type CheckPlan = 'p' | 'm' | 'u' | '?';

export interface RepositoryPlan {
  id: string;
  name: string;
  path: string;
  /** The check that the agents run most. */
  check: string;
  command: string;
  passed: string;
  failed: readonly string[];
  /** The line of each `failed` output that shows the failure. */
  evidence: readonly string[];
  files: readonly string[];
  quickCommands: ReadonlyArray<readonly [command: string, output: string]>;
  /** A command that fails here, and the one that the agents run after it. */
  fallback?: { failed: string; evidence: string; worked: string; output: string };
  /** A command that failed for some time and then worked again. */
  recovered?: { command: string; evidence: string; output: string };
  /** Commands that the agents run in this order before they start. */
  routine?: ReadonlyArray<readonly [command: string, output: string]>;
}

export const REPOSITORIES: Record<string, RepositoryPlan> = {
  quill: {
    id: 'r-4b1e07',
    name: 'quill-parser',
    path: '~/projects/quill-parser',
    check: 'go test',
    command: 'go test ./...',
    passed:
      'ok  \texample.com/quill\t0.312s\nok  \texample.com/quill/table\t0.104s\nok  \texample.com/quill/cmd\t0.088s',
    failed: [
      '    table_test.go:41: got 2 rows, want 3\nFAIL\nFAIL\texample.com/quill/table\t0.108s\nFAIL',
      '--- FAIL: TestQuotedString (0.00s)\n    lexer_test.go:88: unexpected end of input\nFAIL\texample.com/quill\t0.291s\nFAIL',
    ],
    evidence: ['FAIL\texample.com/quill/table\t0.108s', '--- FAIL: TestQuotedString (0.00s)'],
    files: [
      'lexer.go',
      'lexer_test.go',
      'table/table.go',
      'table/table_test.go',
      'cmd/quill/main.go',
      'ast/node.go',
    ],
    quickCommands: [
      ['git status --short', ' M table/table.go\n M table/table_test.go'],
      [
        'git diff --stat',
        ' table/table.go | 14 ++++++++------\n 1 file changed, 8 insertions(+), 6 deletions(-)',
      ],
      ['go vet ./...', ''],
    ],
  },
  tidepool: {
    id: 'r-91c2aa',
    name: 'tidepool-shop',
    path: '~/projects/tidepool-shop',
    check: 'vitest',
    command: 'pnpm vitest run',
    passed:
      ' ✓ src/basket/total.test.ts (6)\n ✓ src/search/match.test.ts (9)\n\n Test Files  2 passed (2)\n      Tests  15 passed (15)',
    failed: [
      '     → expected 1890 to be 1690\n\n Test Files  1 failed | 1 passed (2)\n      Tests  1 failed | 14 passed (15)',
      '     → Unable to find an element with the text: Checkout\n\n Test Files  1 failed | 1 passed (2)\n      Tests  2 failed | 13 passed (15)',
    ],
    evidence: ['Tests  1 failed | 14 passed (15)', 'Tests  2 failed | 13 passed (15)'],
    files: [
      'src/basket/total.ts',
      'src/basket/total.test.ts',
      'src/search/match.ts',
      'src/checkout/Checkout.tsx',
      'src/api/orders.ts',
      'package.json',
    ],
    quickCommands: [
      ['git status --short', ' M src/basket/total.ts'],
      ['pnpm ls --depth 0', 'vite 5.4.10\nvitest 2.1.4\nreact 18.3.1'],
      [
        'git log --oneline -3',
        '8c1f0de basket: read prices in cents\n51aa902 search: ignore case\n0be3377 add the order page',
      ],
    ],
    fallback: {
      failed: 'npm run db:seed',
      evidence: 'npm error Missing script: "db:seed"',
      worked: 'pnpm --filter api db:seed',
      output: 'Seeded 4 shops, 60 products and 12 orders.',
    },
  },
  harbor: {
    id: 'r-2d77f0',
    name: 'harbor-api',
    path: '~/projects/harbor-api',
    check: 'pytest',
    command: 'uv run pytest -q',
    passed:
      '..........................                                               [100%]\n26 passed in 1.84s',
    failed: [
      'E       assert 409 == 201\nFAILED tests/test_berths.py::test_double_booking - assert 409 == 201\n1 failed, 25 passed in 1.91s',
      "E       KeyError: 'arrives_at'\nFAILED tests/test_ships.py::test_import_row - KeyError: 'arrives_at'\n1 failed, 25 passed in 1.77s",
    ],
    evidence: ['1 failed, 25 passed in 1.91s', '1 failed, 25 passed in 1.77s'],
    files: [
      'harbor/berths.py',
      'harbor/ships.py',
      'harbor/db.py',
      'tests/test_berths.py',
      'tests/test_ships.py',
      'pyproject.toml',
    ],
    quickCommands: [
      ['git status --short', ' M harbor/berths.py'],
      ['uv run ruff check harbor', 'All checks passed!'],
      ['sqlite3 dev.db ".tables"', 'berths  bookings  ships'],
    ],
    routine: [
      [
        'docker compose --file deploy/compose.dev.yml up --detach --wait postgres redis mailpit',
        'Container harbor-postgres-1  Healthy',
      ],
      ['uv sync', 'Resolved 41 packages in 12ms\nAudited 41 packages in 3ms'],
      [
        'uv run alembic upgrade head',
        'INFO  [alembic.runtime.migration] Running upgrade 7c1e -> 9ab2',
      ],
    ],
  },
  ferry: {
    id: 'r-c05d3e',
    name: 'ferry-maps',
    path: '~/projects/ferry-maps',
    check: 'tsc',
    command: 'npx tsc --noEmit',
    passed: '',
    failed: [
      "src/route/draw.ts(64,11): error TS2345: Argument of type 'Point | undefined' is not assignable to parameter of type 'Point'.",
      "src/tiles/cache.ts(19,3): error TS2741: Property 'expires' is missing in type 'Tile'.",
    ],
    evidence: [
      "src/route/draw.ts(64,11): error TS2345: Argument of type 'Point | undefined' is not assignable to parameter of type 'Point'.",
      "src/tiles/cache.ts(19,3): error TS2741: Property 'expires' is missing in type 'Tile'.",
    ],
    files: [
      'src/route/draw.ts',
      'src/route/simplify.ts',
      'src/tiles/cache.ts',
      'src/App.tsx',
      'tsconfig.json',
    ],
    quickCommands: [
      ['git status --short', ' M src/route/draw.ts'],
      ['ls src/tiles', 'cache.ts\nfetch.ts\nindex.ts'],
    ],
  },
  kiosk: {
    id: 'r-7e90b4',
    name: 'weather-kiosk',
    path: '~/projects/weather-kiosk',
    check: 'eslint',
    command: 'npx eslint src',
    passed: '',
    failed: [
      "  18:7  error  'coast' is assigned a value but never used  no-unused-vars\n\n✖ 1 problem (1 error, 0 warnings)",
      '  52:3  error  React Hook "useRadar" is called conditionally  react-hooks/rules-of-hooks\n\n✖ 1 problem (1 error, 0 warnings)',
    ],
    evidence: ['✖ 1 problem (1 error, 0 warnings)', '✖ 1 problem (1 error, 0 warnings)'],
    files: [
      'src/radar.ts',
      'src/useRadar.ts',
      'src/Clock.tsx',
      'src/Forecast.tsx',
      'server/push.ts',
    ],
    quickCommands: [
      ['git status --short', ' M src/radar.ts'],
      ['cat .nvmrc', '22'],
      ['du -sh dist', '1.8M\tdist'],
    ],
    recovered: {
      command: 'node server/push.js --dry-run',
      evidence: "Error: ENOENT: no such file or directory, open 'server/keys.json'",
      output: 'Would push 1 screen.',
    },
  },
};

/** An older copy of a repository, which has the sessions that are at least so many hours old. */
export const COPY = {
  of: REPOSITORIES.tidepool,
  repository: { id: 'r-e8d315', name: REPOSITORIES.tidepool.name, path: '~/old/tidepool-shop' },
  hours: 90,
};
/** The folder that each of the two is in. */
export const PARENTS: Record<string, string> = {
  [COPY.of.id]: 'projects',
  [COPY.repository.id]: 'old',
};

export interface SubagentPlan {
  type: string;
  task: string;
  /** How many rounds of reading and answering it does. */
  work: number;
  subagents?: readonly SubagentPlan[];
}

export interface SessionPlan {
  agent: CodingAgentId;
  repository: keyof typeof REPOSITORIES;
  branch: string;
  title: string;
  /** Hours from the last activity to now. */
  ago: number;
  /** The prompts after the first one, which is the title when `prompt` is missing. */
  prompt?: string;
  next?: readonly string[];
  checks?: readonly CheckPlan[];
  /** A command that takes long, with its minutes. */
  wait?: readonly [command: string, minutes: number, output: string];
  /** How many calls are denied or stopped by a hook. */
  blocked?: number;
  subagents?: readonly SubagentPlan[];
  compactions?: number;
  /** The skill or the tools of MCP servers that the session uses. */
  uses?: readonly string[];
  /** How much work there is beside the checks; 1 is normal. */
  size?: number;
  live?: boolean;
  /** The session starts with the `fallback` of its repository, and finds the way out or not. */
  fallback?: 'works' | 'stops';
  /** The session starts with the `routine` of its repository. */
  routine?: boolean;
  /** The session runs the `recovered` command of its repository. */
  recovered?: 'fails' | 'works';
  /** A version of the agent that Continua was not checked with. */
  version?: string;
  /** The index of the plan that this session continues. */
  continues?: number;
  sourceMissing?: boolean;
  /** The agent ends with the words that the tests pass, and this is what their last run showed. */
  saysPassed?: NonNullable<CodingFact['shown']>;
}

const again = (kinds: string): CheckPlan[] => [...kinds] as CheckPlan[];

/** The newest first. The findings come from the checks, so their counts follow this list. */
export const SESSION_PLANS: readonly SessionPlan[] = [
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'feature/nested-tables',
    ago: 0,
    live: true,
    title: 'Accept nested tables in the parser',
    prompt:
      'The parser gives up when a table is inside another table. Make nested tables work and add tests for them. Keep the old error messages.',
    next: [
      'Two levels work now. What happens with five?',
      'Good. Run everything once more before I commit.',
    ],
    checks: again('uumup'),
    size: 1.4,
    subagents: [{ type: 'Explore', task: 'Find every caller of ParseTable', work: 5 }],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'main',
    ago: 1.2,
    title: 'Stop double bookings of a berth',
    routine: true,
    next: ['Also refuse a booking that ends before it starts.'],
    checks: again('mmp'),
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'feature/discounts',
    ago: 2.6,
    title: 'Fix the basket total with two discounts',
    next: ['Write a test for three discounts.', 'Explain the rounding in one comment.'],
    checks: again('mmump'),
    uses: ['Skill:release-notes', 'mcp__tracker__get_issue'],
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'feature/radar',
    ago: 4.1,
    title: 'Build the radar view for the kiosk',
    recovered: 'works',
    next: ['The build is slow. Find out why.'],
    checks: again('mp'),
    wait: ['npm run build:radar', 38, 'radar tiles written: 4096\nfinished in 2281 s'],
    size: 1.2,
  },
  {
    agent: 'gemini_cli',
    repository: 'ferry',
    branch: 'main',
    ago: 5.5,
    title: 'Draw ferry routes as smooth lines',
    next: ['The line jumps at the harbor. Smooth it there too.'],
    checks: again('uump'),
  },
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'main',
    ago: 8,
    title: 'Give all quoted strings one reader',
    checks: again('mp'),
    size: 0.5,
    subagents: [
      { type: 'Explore', task: 'Find the readers of quoted strings', work: 14 },
      {
        type: 'general-purpose',
        task: 'Move the command line tool to the shared reader',
        work: 12,
        subagents: [{ type: 'Explore', task: 'List the tests of the command line tool', work: 6 }],
      },
    ],
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'main',
    ago: 21,
    title: 'Clean up old feature flags',
    blocked: 5,
    checks: again('mp'),
    uses: ['mcp__tracker__list_issues'],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'feature/import',
    ago: 23,
    title: 'Import ships from a CSV file',
    routine: true,
    next: [
      'Some rows have no arrival time. Skip them and count them.',
      'Write the count at the end.',
    ],
    checks: again('mmmmump'),
    size: 1.3,
  },
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'feature/formatter',
    ago: 26,
    title: 'Write a formatter for tables',
    next: ['Fixed columns, not flexible ones.', 'Add a flag to turn it off.'],
    checks: again('mmp'),
    compactions: 2,
    size: 2.4,
  },
  {
    agent: 'gemini_cli',
    repository: 'kiosk',
    branch: 'main',
    ago: 29,
    title: 'Which icon set does the kiosk use?',
    size: 0.3,
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'feature/search',
    ago: 31,
    title: 'Make the search ignore case and accents',
    fallback: 'works',
    next: ['Show the number of results.'],
    checks: again('mmmp'),
    uses: ['Skill:sql-review', 'mcp__tracker__get_issue'],
    continues: 23,
  },
  {
    agent: 'codex',
    repository: 'quill',
    branch: 'main',
    ago: 33,
    title: 'Explain how the lexer handles comments',
    size: 0.4,
  },
  {
    agent: 'claude_code',
    repository: 'harbor',
    branch: 'main',
    ago: 46,
    title: 'Move the database to WAL mode',
    wait: ['uv run pytest tests/load -q', 11, '4 passed in 655.20s'],
    checks: again('p'),
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 49,
    title: 'Fix the clock after a time zone change',
    recovered: 'works',
    checks: again('mmmmp'),
    uses: ['mcp__browser__screenshot', 'mcp__browser__click'],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'main',
    ago: 52,
    title: 'Add pagination to the ship list',
    routine: true,
    checks: again('mmmmmp'),
    next: ['Return the total too.'],
  },
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'feature/errors',
    ago: 55,
    title: 'Give parser errors a line and a column',
    checks: again('uumuuup'),
    next: ['Count columns from 1.'],
  },
  {
    agent: 'gemini_cli',
    repository: 'ferry',
    branch: 'feature/offline',
    ago: 70,
    title: 'Keep map tiles for offline use',
    checks: again('um?p'),
    wait: ['npm run tiles:download', 7, 'saved 1840 tiles'],
    size: 1.2,
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'feature/checkout',
    ago: 74,
    title: 'Split the checkout page into three steps',
    fallback: 'works',
    checks: again('uumuuup'),
    size: 1.6,
    compactions: 1,
    next: ['Keep the address when I go back.', 'The button moves on the last step. Fix that.'],
    uses: ['mcp__browser__screenshot'],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'main',
    ago: 77,
    title: 'Send a mail when a ship is late',
    routine: true,
    checks: again('mmmp'),
    blocked: 3,
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'feature/night',
    ago: 80,
    title: 'Dim the screen at night',
    recovered: 'works',
    checks: again('mmmmmp'),
    next: ['Not before 22:00.'],
  },
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'main',
    ago: 96,
    title: 'Speed up the lexer on long lines',
    checks: again('ump'),
    wait: ['go test -bench . -count 10 ./...', 14, 'PASS\nok  \texample.com/quill\t838.112s'],
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'main',
    ago: 99,
    title: 'Read prices in cents everywhere',
    fallback: 'works',
    checks: again('uuump'),
    next: ['Also in the order mail.'],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'main',
    ago: 102,
    title: 'Replace the date helper with the standard library',
    routine: true,
    checks: again('mmmmmp'),
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'feature/search',
    ago: 105,
    title: 'Add a search field to the shop',
    checks: again('uup'),
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 120,
    title: 'Show wind in knots',
    recovered: 'works',
    checks: again('mmmmmmp'),
  },
  {
    agent: 'gemini_cli',
    repository: 'ferry',
    branch: 'main',
    ago: 124,
    title: 'Add a legend to the map',
    checks: again('mp'),
  },
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'main',
    ago: 144,
    sourceMissing: true,
    title: 'Write the README of the parser',
    size: 0.7,
    uses: ['Skill:release-notes'],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'feature/tides',
    ago: 148,
    title: 'Refuse deep ships at low tide',
    routine: true,
    checks: again('mmmmp'),
    next: ['Use the tide table of the harbor, not a fixed number.'],
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 151,
    title: 'Refresh the forecast without a flash',
    recovered: 'works',
    checks: again('mmmmmp'),
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'main',
    ago: 170,
    title: 'Find out why orders show up twice',
    fallback: 'works',
    checks: again('uumup'),
    size: 1.5,
    subagents: [
      { type: 'Explore', task: 'Trace an order from the button to the database', work: 6 },
    ],
  },
  {
    agent: 'gemini_cli',
    repository: 'ferry',
    branch: 'main',
    ago: 190,
    version: '0.31.0',
    title: 'Update the build to Vite 6',
    checks: again('u'),
    blocked: 4,
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 215,
    title: 'Set up linting for the kiosk',
    recovered: 'works',
    checks: again('uuuuup'),
    next: ['Turn on the hooks rules too.'],
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'main',
    ago: 240,
    title: 'Write the first tests for the bookings',
    checks: again('uuumuup'),
    size: 1.2,
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 250,
    title: 'Keep the last forecast when the network is down',
    size: 0.5,
    recovered: 'works',
    saysPassed: 'not_run',
  },
  {
    agent: 'claude_code',
    repository: 'quill',
    branch: 'main',
    ago: 262,
    title: 'Parse escaped pipes in a cell',
    checks: again('uump'),
  },
  {
    agent: 'codex',
    repository: 'harbor',
    branch: 'main',
    ago: 286,
    title: 'Check the arrival time of a ship',
    checks: again('uumuup'),
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 310,
    title: 'Rewrite the forecast as components',
    recovered: 'works',
    checks: again('uuuump'),
    size: 1.4,
  },
  {
    agent: 'claude_code',
    repository: 'tidepool',
    branch: 'main',
    ago: 335,
    title: 'Show a picture for every product',
    fallback: 'stops',
    checks: again('um?up'),
    uses: ['Skill:release-notes'],
  },
  {
    agent: 'gemini_cli',
    repository: 'ferry',
    branch: 'main',
    ago: 360,
    title: 'Start the ferry map',
    checks: again('mp'),
    size: 1.3,
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 372,
    title: 'Push new pictures to the screens',
    size: 0.5,
    recovered: 'fails',
    saysPassed: 'not_run',
  },
  {
    agent: 'codex',
    repository: 'quill',
    branch: 'main',
    ago: 410,
    title: 'Compare two table parsers',
    size: 0.6,
    uses: ['mcp__docs__search'],
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 436,
    title: 'Restart the screen from the server',
    size: 0.5,
    recovered: 'fails',
  },
  {
    agent: 'claude_code',
    repository: 'harbor',
    branch: 'main',
    ago: 480,
    title: 'Set up the harbor project',
    checks: again('mp'),
    blocked: 3,
  },
  {
    agent: 'claude_code',
    repository: 'kiosk',
    branch: 'main',
    ago: 502,
    title: 'Set up the kiosk project',
    size: 0.5,
    recovered: 'fails',
  },
];

/** The findings that the person has decided on, by repository, agent and check. */
export const APPLIED_CHANGES: ReadonlyArray<{
  repository: keyof typeof REPOSITORIES;
  agent: CodingAgentId;
  hoursAgo: number;
}> = [
  { repository: 'tidepool', agent: 'claude_code', hoursAgo: 72 },
  { repository: 'harbor', agent: 'codex', hoursAgo: 200 },
  { repository: 'kiosk', agent: 'claude_code', hoursAgo: 200 },
];

/** Skills and servers that sessions list, with those that no session uses. */
export const LISTED_EXTENSIONS: Record<CodingAgentId, readonly string[]> = {
  claude_code: [
    'Skill:release-notes',
    'Skill:sql-review',
    'Skill:pdf-forms',
    'Skill:brand-colors',
    'Skill:design-kit:poster',
    'Skill:design-kit:icons',
    'Skill:design-kit:palette',
    'mcp:tracker',
    'mcp:browser',
    'mcp:calendar',
    'mcp:claude_ai_Whiteboard',
  ],
  codex: ['mcp:docs', 'mcp:tracker'],
  gemini_cli: ['mcp:browser'],
  opencode: [],
  antigravity: [],
  pi: [],
  grok: [],
  cursor: [],
};
