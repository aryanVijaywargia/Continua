/** Made-up skills and problems in the amounts of a setup that grew for a year. */

import type { CodingClaim, CodingExtension, CodingSkillAdvice } from '../../../api/coding';
import { FAILING_SERVER } from './cleanUp';
import { CLAIM_PREFIX } from './overview';
import type { BuiltSession } from './sessionBuilder';
import { quietDaysOf } from './skillPlaces';

const DAY = 86_400_000;
const agent = 'claude_code' as const;
const words = (text: string) => text.split(' ');

const NO_DESCRIPTION = words(
  'accessibility-report api-version-check archive-old-branches color-contrast customer-email-templates demo-data docs-screenshots env-file-check feature-flag-cleanup license-headers performance-budget-for-landing-pages social-preview-image test-data-builder'
);
const GONE: Array<[string, string, number]> = [
  ['deploy-preview', 'scripts/preview.sh', 14],
  ['translate-strings', 'locales/base.json', 8],
];
const NOW_AND_THEN = words(
  'add-endpoint add-icon background-job cache-rules component-story cron-check dependency-update docker-build error-messages explain-query fix-flaky-test github-actions graph-colors http-client keyboard-shortcuts log-format markdown-table migrate-config name-things open-pull-request page-metadata pair-review pdf-export query-plan react-forms refactor-module retry-rules schema-docs snapshot-tests split-commit structured-logging svg-cleanup table-layout type-guards webhook-test'
);

const daysAgo = (days: number) => new Date(Date.now() - days * DAY).toISOString();

function skill(
  name: string,
  opened: number,
  sessions: number,
  fact: Omit<CodingSkillAdvice['facts'][number], 'agent'>,
  group: CodingSkillAdvice['group'] = 'fine'
): CodingSkillAdvice {
  return {
    name,
    group,
    facts: [{ agent, ...fact }],
    files: [`~/.claude/skills/${name}/SKILL.md`],
    clean_up: false,
    tests: [],
    can_test: true,
    seen: [
      {
        agent,
        sessions,
        opened_sessions: opened,
        by_user: 0,
        by_agent: opened,
        first_listed_at: daysAgo(90),
        ...(opened > 0 ? { last_opened_at: daysAgo(quietDaysOf(name)) } : {}),
        models: [{ model: 'claude-opus-5-6', sessions, opened_sessions: opened }],
      },
    ],
  };
}

export const fullSkills = (): CodingSkillAdvice[] => [
  ...NO_DESCRIPTION.map((name) =>
    skill(
      name,
      0,
      212,
      {
        kind: 'no_description',
        says: 'It has no description, so the agent saw only its name in the last 212 sessions and cannot know when to open it.',
        do: 'Write in its `description` in one sentence when to use it.',
      },
      'fix'
    )
  ),
  ...GONE.map(([name, file, line]) =>
    skill(
      name,
      2,
      212,
      {
        kind: 'gone',
        says: `It names \`${file}\` in line ${line}, which the project \`code/harbor-api\` does not have any more.`,
        do: `Correct line ${line} of \`~/.claude/skills/${name}/SKILL.md\`, or ask your agent to do it.`,
      },
      'fix'
    )
  ),
  ...NOW_AND_THEN.map((name, index) => {
    const opened = 1 + ((index * 7) % 4);
    return skill(name, opened, 212, {
      kind: 'in_use',
      says: `It was opened in ${opened} of 212 sessions. That can be right for a skill that few tasks need.`,
    });
  }),
];

/** Their counts, for the numbers of the skills in use. */
export const fullExtensions = (): CodingExtension[] =>
  fullSkills().map(({ name, seen: [{ opened_sessions, sessions }] }) => ({
    kind: 'skill',
    name,
    listed_sessions: sessions,
    used_sessions: opened_sessions,
    uses: opened_sessions,
    failed: 0,
    ...(opened_sessions > 0 ? { last_used_at: daysAgo(quietDaysOf(name)) } : {}),
    uses_over_time: Array.from({ length: opened_sessions }, (_, index) => ({
      at: daysAgo(quietDaysOf(name) + (4 + (name.length % 9)) * (opened_sessions - index - 1)),
      uses: 1,
    })),
    used_by:
      opened_sessions > 0 ? [{ agent, model: 'claude-opus-5-6', uses: opened_sessions }] : [],
  }));

type Made = Pick<CodingClaim, 'kind' | 'says' | 'next' | 'change'> & {
  /** The change is something to do, and no line for the instructions. */
  isTask?: boolean;
};

const EVERYWHERE: Made[] = [
  {
    kind: 'large_output',
    says: '`docker compose logs` returned about 21,000 tokens each time, 14 times in 6 sessions.',
    next: 'Do not read all of it.',
    change:
      'Do not read all that `docker compose logs` returns. Use `--tail 100`, or search it for what you need.',
  },
  {
    kind: 'lost_cache',
    says: 'Conversations were paid again as new text 23 times, which took 19% of the estimated cost ($8.10 of $42.60). 17 of them came five minutes or more after the answer before.',
    next: 'Say so when a pause made the conversation expensive.',
    change:
      'After a long pause, suggest a new session with a short summary, before you go on in a long one.',
  },
  {
    kind: 'refused_command',
    says: 'A hook blocked `git push` in 5 of the 6 sessions that tried it. The last one was `git push --force`. The hook said `force push is off, open a pull request`.',
    next: 'Do what the hook says before you try such a command. Do not look for a way around the hook.',
    change:
      'Write one line into CLAUDE.md that says what the hook asks for before `git push`, so that agents do it from the start. Leave out any way to skip the hook.',
    isTask: true,
  },
  {
    kind: 'repeated_compactions',
    says: '7 of 31 sessions filled the context at least two times, so the agent had to go on from a summary.',
    next: 'Keep large results out of the conversation, and suggest a new session for a new task.',
  },
];

/** The same few kinds of problem in most projects. */
export function fullClaims(sessions: readonly BuiltSession[]): CodingClaim[] {
  const newest = new Map<string, BuiltSession['session']>();
  for (const { session } of sessions) {
    const known = newest.get(session.repository.id);
    if (session.agent === agent && !(known && known.started_at > session.started_at)) {
      newest.set(session.repository.id, session);
    }
  }
  const [first] = newest.values();
  const problems = EVERYWHERE.flatMap(({ isTask = false, ...made }, index) =>
    [...newest.values()].slice(index % 2).map(
      ({ id, repository, started_at }): CodingClaim => ({
        ...made,
        id: `${CLAIM_PREFIX}${made.kind}-${repository.id}`,
        agent,
        scope: 'project',
        repository,
        times: 9,
        sessions: 6,
        of_sessions: 31,
        first_seen_at: daysAgo(40),
        last_seen_at: started_at,
        still_true: 'unknown',
        proof: [{ session_id: id, at: started_at }],
        ...(made.change && !isTask ? { where: 'CLAUDE.md' } : {}),
        can_add: made.change !== undefined && !isTask,
        ...(isTask ? { can_write: true } : {}),
      })
    )
  );
  // It fails only where one of these sessions used it.
  const [failed] = sessions
    .filter(({ steps }) => steps.some((step) => step.name.startsWith('mcp__tracker__')))
    .map(({ session }) => session)
    .filter((session) => session.agent === agent)
    .sort((a, b) => b.started_at.localeCompare(a.started_at));
  return [
    ...problems,
    ...(first ? [wrongCommand(first)] : []),
    ...(failed ? [failingServer(failed)] : []),
  ];
}

const wrongCommand = ({ id, repository, started_at }: BuiltSession['session']): CodingClaim => ({
  id: `${CLAIM_PREFIX}failing_command-${repository.id}`,
  kind: 'failing_command',
  says: '`npm run check` failed in 7 of the 9 sessions that ran it: a command, script or target was not found.',
  next: 'Find out why before you run it again. No other command worked after it in enough sessions to suggest one.',
  change: 'Find out what to run in place of it, and write one line into CLAUDE.md that says it.',
  agent,
  scope: 'project',
  repository,
  times: 8,
  sessions: 7,
  of_sessions: 9,
  first_seen_at: daysAgo(30),
  last_seen_at: started_at,
  still_true: 'yes',
  proof: [{ session_id: id, at: started_at }],
  can_add: false,
  can_write: true,
});

const failingServer = ({ id, repository, started_at }: BuiltSession['session']): CodingClaim => ({
  id: `${FAILING_SERVER}tracker`,
  kind: 'failing_extension',
  says: 'The MCP server `tracker` failed 3 of 3 times, in 3 of the 3 sessions that used it.',
  next: 'Look at the error of its last failure before you rely on it.',
  agent,
  scope: 'project',
  repository,
  times: 3,
  sessions: 3,
  of_sessions: 3,
  first_seen_at: daysAgo(40),
  last_seen_at: started_at,
  still_true: 'yes',
  proof: [{ session_id: id, at: started_at }],
  extension: { kind: 'mcp_server', name: 'tracker' },
  can_add: false,
  switch_off: {
    change: `Continua switches it off in \`${repository.path}/.claude/settings.local.json\`. The server stays set up, and new sessions start without it.`,
    all_projects: false,
  },
});
