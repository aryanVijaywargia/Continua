/** Made-up projects whose agents follow different rules, and what sharing them does. */

import type {
  CodingRulePlace,
  CodingSetupItem,
  CodingSetupResult,
  CodingSharedChange,
  CodingSharedChoices,
  CodingSharedPlan,
  CodingSharedRule,
  CodingSharedSetup,
  CodingSharedSkill,
  CodingSharedSkills,
} from '../../../api/coding';
import { ApiError } from '../../../api/client';
import { REPOSITORIES } from './plans';

type Gets = 'both' | 'claude' | 'others';
interface Planned {
  id: string;
  section: string;
  text: string;
  gets: Gets;
  /** Why only one agent follows it. */
  because?: CodingSharedRule['because'];
  /** Continua can't tell whether that is right. */
  inDoubt?: true;
}

interface PlannedProject {
  key: string;
  state: CodingSharedSetup['state'];
  tool?: string;
  sessions: { claude_code: number; codex: number };
  rules: readonly Planned[];
  pairs?: NonNullable<CodingSharedSetup['pairs']>;
  /** What an agent finds besides them. */
  found?: NonNullable<CodingSharedSetup['pairs']>;
  nearby?: Partial<NonNullable<CodingSharedSetup['nearby']>>;
  skills?: readonly CodingSharedSkill[];
}

const skill = (
  name: string,
  has: 'claude' | 'others' | 'all',
  description: string,
  more: Partial<CodingSharedSkill> = {}
): CodingSharedSkill => ({
  name,
  description,
  state: more.because ? 'stays' : has === 'all' ? 'shared' : 'alone',
  in_claude: has !== 'others',
  in_shared: has !== 'claude',
  in_codex: false,
  adds_policy: false,
  is_left: false,
  ...more,
});

const changelog = (steps: readonly string[]) =>
  [
    '---',
    'name: changelog',
    'description: Writes the entry for the next version.',
    '---',
    '',
    ...steps.map((step, index) => `${index + 1}. ${step}`),
    '',
  ].join('\n');

const rule = (
  id: string,
  gets: Gets,
  section: string,
  text: string,
  because?: Planned['because']
): Planned => ({ id, gets, section, text: `- ${text}`, because });

const PROJECTS: readonly PlannedProject[] = [
  {
    key: 'quill',
    state: 'two_files',
    sessions: { claude_code: 7, codex: 2 },
    rules: [
      rule('test', 'both', 'Tests', 'Run `go test ./...` before you say that something works.'),
      rule('table', 'both', 'Tests', 'Write table tests.'),
      rule('golden', 'both', 'Tests', 'Never edit the files in `testdata/golden` by hand.'),
      rule('vet', 'claude', 'Tests', 'Run `go vet ./...` after each change in `cmd/`.'),
      rule('errors', 'both', 'Code', 'Keep the old error messages, because scripts read them.'),
      rule('errfile', 'claude', 'Code', 'Put new errors into `errors.go`.'),
      rule('deps', 'claude', 'Code', 'Ask before you add a new dependency.'),
      rule('width', 'claude', 'Code', 'A line has at most 100 characters.'),
      rule(
        'explore',
        'claude',
        'Code',
        'Search with the Task tool of Claude Code.',
        'names_claude'
      ),
      {
        ...rule(
          'start',
          'claude',
          'Code',
          'Read these first: `README.md`, `docs/format.md` and `.claude/skills/`.',
          'names_claude'
        ),
        inDoubt: true,
      },
      rule('push', 'claude', 'Git', 'Never push to `main`. Open a pull request.'),
      rule('deps-x', 'others', 'Code', 'Add a new small dependency before you ask.'),
      rule('width-x', 'others', 'Code', 'A line has at most 120 characters.'),
      rule('rg', 'others', 'Code', 'Search with `rg` and not with `grep`.'),
      rule('direct', 'others', 'Git', 'Commit a small fix straight to the main branch.'),
      rule(
        'check',
        'others',
        'Tests',
        'After you change a command, let `go vet` look at it and put the result into your summary.'
      ),
      rule(
        'hotfix',
        'others',
        'Release',
        'Push an urgent repair to `main` first and tell the team after it.'
      ),
      rule('net', 'others', 'Code', 'In Codex, leave the sandbox only to download.', 'names_other'),
    ],
    pairs: [
      { id: 'deps-deps-x', claude: ['deps'], shared: ['deps-x'] },
      { id: 'width-width-x', claude: ['width'], shared: ['width-x'] },
    ],
    found: [
      {
        id: 'push-direct-hotfix',
        claude: ['push'],
        shared: ['direct', 'hotfix'],
        found: 'against',
        why: 'One wants a pull request each time, the other one not for a small fix.',
      },
      {
        id: 'vet-check',
        claude: ['vet'],
        shared: ['check'],
        found: 'same',
        more: 'shared',
        why: 'Both run go vet after a change of a command, and AGENTS.md wants the result in the summary too.',
      },
    ],
    nearby: {
      has_local: true,
      folders: ['cmd/quill', 'table'],
      hooks: 2,
      hook_files: ['.claude/settings.json'],
      claude_servers: ['go-docs'],
    },
    skills: [
      skill('add-rule', 'claude', 'Adds a rule for a new kind of table, with its test.'),
      skill('fuzz-parser', 'others', 'Runs the fuzz tests and keeps each input that fails.'),
      skill('release', 'claude', 'Makes a new version. Only you can start it.', {
        adds_policy: true,
      }),
      skill('changelog', 'all', 'Writes the entry for the next version.', {
        state: 'differs',
        texts: {
          claude: changelog([
            'Read the commits since the last tag.',
            'Leave out what users do not see.',
            'Write one line for each change into CHANGELOG.md.',
          ]),
          shared: changelog([
            'Read the commits since the last tag.',
            'Write one line for each commit into CHANGELOG.md.',
          ]),
          can_take_claude: true,
          can_take_shared: true,
        },
      }),
      skill('pr-summary', 'claude', 'Sums up what a pull request changes.', {
        because: 'commands',
      }),
      skill('trace', 'claude', 'Finds the slow part of the parser.', {
        because: 'in_codex',
        in_codex: true,
      }),
      skill('bench', 'all', 'Compares the speed before and after a change.'),
    ],
  },
  {
    key: 'harbor',
    state: 'only_claude',
    sessions: { claude_code: 2, codex: 8 },
    rules: [
      rule('pytest', 'claude', 'Tests', 'Run the tests with `uv run pytest -q`.'),
      rule('services', 'claude', 'Tests', 'Start Postgres and Redis first.'),
      rule('migrations', 'claude', 'Database', 'Never change a migration that is on `main`.'),
      rule('utc', 'claude', 'Database', 'Store each time in UTC.'),
      rule('types', 'claude', 'Code', 'Give each function type hints.'),
      rule('key', 'claude', 'Code', 'The key of the test server is `[hidden]`.', 'secret'),
    ],
    nearby: { only_here: true },
  },
  {
    key: 'tidepool',
    state: 'drifted',
    sessions: { claude_code: 8, codex: 4 },
    rules: [
      rule('vitest', 'both', 'Tests', 'Run the tests with `pnpm vitest run`.'),
      rule('cents', 'both', 'Code', 'Keep prices in cents.'),
      rule('texts', 'both', 'Code', 'Put texts for customers into `locales/`.'),
      rule('round', 'claude', 'Code', 'Round the total once, after all discounts.'),
      rule('orders', 'claude', 'Code', 'Never delete an order. Mark it as cancelled.'),
    ],
  },
  {
    key: 'ferry',
    state: 'tool',
    tool: 'agentsync',
    sessions: { claude_code: 6, codex: 5 },
    rules: [],
  },
];

const HOUR = 3_600_000;
const IMPORT = '@AGENTS.md';
const CHANGE = 'shared-rules-';
const SKILLS = 'shared-skills-';

const suggested = ({ because, gets }: Planned): CodingRulePlace =>
  because === undefined || gets === 'both' ? 'all' : gets;

function sectionsOf(rules: readonly Planned[]): string[] {
  const names = [...new Set(rules.map(({ section }) => section))];
  return names.map((name) =>
    [
      `## ${name}`,
      '',
      ...rules.filter(({ section }) => section === name).map(({ text }) => text),
    ].join('\n')
  );
}
const under = (heading: string, rules: readonly Planned[]) =>
  rules.length > 0 ? [[`## ${heading}`, '', ...rules.map(({ text }) => text)].join('\n')] : [];
const fileOf = (parts: readonly string[]) => `${parts.join('\n\n')}\n`;

function filesNow({ key, rules, state }: PlannedProject): { shared?: string; claude?: string } {
  const title = `# ${REPOSITORIES[key].name}`;
  const of = (gets: Gets) => rules.filter((one) => one.gets === 'both' || one.gets === gets);
  if (state === 'only_claude') return { claude: fileOf([title, ...sectionsOf(of('claude'))]) };
  const shared = fileOf([title, ...sectionsOf(of('others'))]);
  if (state === 'two_files')
    return { shared, claude: fileOf([title, ...sectionsOf(of('claude'))]) };
  const added = rules.filter(({ gets }) => gets === 'claude').map(({ text }) => text);
  return { shared, claude: fileOf([IMPORT, added.join('\n')]) };
}

/** The made-up setups of several agents, with what the person saved. */
export class SampleSharedSetups {
  private readonly saved = new Map<
    string,
    { at: string; choices: CodingSharedChoices; kept?: true }
  >();

  private readonly links = new Map<
    string,
    { at: string; names: readonly string[]; kept: boolean }
  >();

  constructor(
    private readonly now: number,
    private readonly isOn: boolean,
    private readonly hasCompared: (id: string) => boolean
  ) {}

  private pairsOf({ found = [], key, pairs = [] }: PlannedProject) {
    return this.hasCompared(REPOSITORIES[key].id) ? [...found, ...pairs] : pairs;
  }

  private find(id: string): PlannedProject {
    const project = PROJECTS.find(({ key }) => this.isOn && REPOSITORIES[key].id === id);
    if (!project) throw new ApiError(404, 'not_found', 'Resource not found');
    return project;
  }

  /** The rules as they are now, each with its place. */
  private rulesOf(project: PlannedProject): Array<{ rule: Planned; place: CodingRulePlace }> {
    const saved = this.saved.get(REPOSITORIES[project.key].id);
    if (!saved || saved.kept) {
      return project.rules.map((one) => ({ rule: one, place: suggested(one) }));
    }
    return this.rulesAfter(project, saved.choices).map(({ place, rule: one }) => ({
      place,
      rule: { ...one, gets: place === 'all' ? 'both' : place },
    }));
  }

  private rulesAfter(project: PlannedProject, choices: CodingSharedChoices) {
    const pairs = this.pairsOf(project);
    return project.rules.flatMap((one) => {
      const pair = pairs.find(({ claude, shared }) => [...claude, ...shared].includes(one.id));
      const pick = pair ? (choices.picks?.[pair.id] ?? 'both') : 'both';
      if (pair && pick !== 'both' && !pair[pick].includes(one.id)) return [];
      const place = one.because === 'secret' ? suggested(one) : choices.places?.[one.id];
      return [{ rule: one, place: place ?? suggested(one) }];
    });
  }

  private skillsOf({ key, skills = [] }: PlannedProject): CodingSharedSkills {
    const { id } = REPOSITORIES[key];
    const links = this.links.get(id);
    const has = (name: string) => links?.names.includes(name);
    return {
      items: skills.map((one): CodingSharedSkill => {
        if (!has(one.name)) return one;
        if (links?.kept) return { ...one, is_left: true };
        return { ...one, state: 'shared', in_claude: true, in_shared: true, texts: undefined };
      }),
      token: `skills-${links?.at ?? 'new'}`,
      ...(links && !links.kept ? { saved: { change: SKILLS + id, at: links.at } } : {}),
      ...(links?.kept ? { kept: SKILLS + id } : {}),
    };
  }

  list() {
    return {
      projects: (this.isOn ? PROJECTS : [])
        .map(({ key }) => this.get(REPOSITORIES[key].id))
        .map((setup) => ({
          ...setup,
          nearby: undefined,
          compared: undefined,
          pairs: undefined,
          rules: undefined,
          skills: undefined,
        }))
        .sort((a, b) => Number(b.is_open) - Number(a.is_open)),
    };
  }

  get(id: string): CodingSharedSetup {
    const project = this.find(id);
    const { nearby, sessions, tool } = project;
    const saved = this.saved.get(id);
    const isShared = saved !== undefined && !saved.kept;
    const state = isShared ? 'shared' : project.state;
    const rules = this.rulesOf(project).map(
      ({
        place,
        rule: { because, gets, id: ruleId, inDoubt, section, text },
      }): CodingSharedRule => ({
        id: ruleId,
        section,
        text,
        in_claude: gets !== 'others',
        in_shared: gets !== 'claude',
        place,
        ...(because ? { because } : {}),
        is_fixed: because === 'secret',
        in_doubt: inDoubt === true && gets === 'claude' && !isShared,
      })
    );
    const { name, path } = REPOSITORIES[project.key];
    const skills = this.skillsOf(project);
    const open_skills = skills.items.filter(
      (one) => !one.is_left && one.state !== 'shared' && one.state !== 'stays'
    ).length;
    const has_open_rules = !saved && state !== 'tool';
    const last_used_at = new Date(this.now - 3 * HOUR).toISOString();
    return {
      repository: { id, name, path },
      agents: (['claude_code', 'codex'] as const)
        .map((agent) => ({ agent, sessions: sessions[agent], last_used_at }))
        .sort((a, b) => b.sessions - a.sessions),
      state,
      ...(tool ? { tool } : {}),
      is_open: has_open_rules || open_skills > 0,
      has_open_rules,
      open_skills,
      claude_file: 'CLAUDE.md',
      all: rules.filter((one) => one.in_claude && one.in_shared).length,
      only_claude: rules.filter((one) => !one.in_shared).length,
      only_others: rules.filter((one) => !one.in_claude).length,
      others_name: 'Only for Codex',
      ...(isShared ? { saved: { change: CHANGE + id, at: saved.at } } : {}),
      ...(saved?.kept ? { kept: CHANGE + id } : {}),
      rules,
      pairs: isShared ? [] : this.pairsOf(project),
      compared: {
        can_start: state === 'two_files',
        is_done: this.hasCompared(id),
        left_out: 0,
        apart: 0,
        is_old: false,
      },
      nearby: {
        has_local: false,
        has_second: false,
        rule_files: 0,
        folders: [],
        only_here: false,
        hooks: 0,
        hook_files: [],
        claude_servers: [],
        codex_servers: [],
        ...nearby,
      },
      skills,
    };
  }

  plan(id: string, choices: CodingSharedChoices): CodingSharedPlan {
    const project = this.find(id);
    const before = filesNow(project);
    const after = this.rulesAfter(project, choices);
    const at = (wanted: CodingRulePlace) =>
      after.filter(({ place }) => place === wanted).map((one) => one.rule);
    const shared = fileOf([
      `# ${REPOSITORIES[project.key].name}`,
      ...sectionsOf(at('all')),
      ...under('Only for Codex', at('others')),
    ]);
    const own = under('Only for Claude Code', at('claude'));
    const claude = fileOf(own.length > 0 ? [...own, '## For all agents', IMPORT] : [IMPORT]);
    const files = [
      { path: 'AGENTS.md', before: before.shared, after: shared },
      { path: 'CLAUDE.md', before: before.claude, after: claude },
    ].filter((file) => file.before !== file.after);
    return {
      files: files.map((file) => (file.before === undefined ? file : { ...file, in_git: true })),
      open: [
        ...this.pairsOf(project).flatMap((pair) => (choices.picks?.[pair.id] ? [] : [pair.id])),
        ...project.rules.flatMap((one) =>
          one.inDoubt && !choices.places?.[one.id] ? [one.id] : []
        ),
      ],
      against: [],
      alike: [],
      repeated: [],
      all: at('all').length,
      only_claude: at('claude').length,
      only_others: at('others').length,
      moved: at('all').filter(({ gets }) => gets !== 'both').length,
      twice: 0,
      too_long: false,
      token: JSON.stringify(choices),
    };
  }

  change(
    id: string,
    { action, choices = {}, skills = [], token }: CodingSharedChange
  ): CodingSetupResult {
    const { name } = REPOSITORIES[this.find(id).key];
    if (action === 'share_skills' || action === 'keep_skills') {
      this.links.set(id, {
        at: new Date().toISOString(),
        names: skills,
        kept: action === 'keep_skills',
      });
      return { id, name, done: true, change: SKILLS + id };
    }
    if (action === 'save' && token !== this.plan(id, choices).token) {
      return { id, name, done: false, problem: 'The files are not as you saw them any more.' };
    }
    this.saved.set(id, {
      at: new Date().toISOString(),
      choices,
      ...(action === 'keep' ? { kept: true } : {}),
    });
    return { id, name, done: true, change: CHANGE + id };
  }

  /** Takes a change back, or returns false when it is not one of these. */
  bringBack(change: string): boolean {
    return (
      (change.startsWith(CHANGE) && this.saved.delete(change.slice(CHANGE.length))) ||
      (change.startsWith(SKILLS) && this.links.delete(change.slice(SKILLS.length)))
    );
  }

  /** What the person decided, for the list of all changes. */
  done(): CodingSetupItem[] {
    const links = [...this.links].map(([id, { at, kept, names }]): CodingSetupItem => {
      const { name, path } = REPOSITORIES[this.find(id).key];
      return {
        id: SKILLS + id,
        kind: 'shared_skills',
        agent: 'claude_code',
        name: names.join(', '),
        repository: { id, name, path },
        says: kept
          ? 'Not all agents of this project have these skills, as you wanted.'
          : `Continua gave them to all agents of the project in \`${path}\` with links.`,
        state: kept ? 'kept' : 'off',
        at,
      };
    });
    const rules = [...this.saved].map(([id, { at, kept }]): CodingSetupItem => {
      const { name, path } = REPOSITORIES[this.find(id).key];
      return {
        id: CHANGE + id,
        kind: 'shared_rules',
        agent: 'claude_code',
        name: 'AGENTS.md',
        repository: { id, name, path },
        says: kept
          ? 'Each agent keeps its own rules in this project, as you wanted.'
          : `Continua wrote the rules for all agents of the project into \`${path}/AGENTS.md\`.`,
        state: kept ? 'kept' : 'off',
        at,
      };
    });
    return [...links, ...rules];
  }
}
