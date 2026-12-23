import type { CodingSkillFact, CodingSkillTest, CodingSkillTestResult } from '../../../api/coding';

const DAY = 86_400_000;
const AGAIN = 'New runs showed the same again. The numbers are from these new runs.';
const NOTES = [
  '128 runs with Claude Code 2.1.357, 1 of them broken and not counted.',
  'With a paid API key these runs would cost about $9.40. On a plan they use a part of its limit.',
];

type Verdict = NonNullable<CodingSkillTestResult['verdict']>;
const ADVICE: Record<Verdict['word'], Verdict['advice']> = {
  helps: 'keep',
  hurts: 'drop',
  not_needed: 'drop',
  cant_tell: 'not_sure',
  not_tested: 'not_sure',
};
const ASKS: Record<string, string> = {
  'breaking-change': 'Commit the change in src/api.ts. The field `total` is now called `sum`.',
  'two-fixes': 'Commit what is staged. It repairs the login and the date in the footer.',
  revert: 'Take back the last commit. It broke the cart on phones.',
  'new-setting': 'Commit the new setting CART_LIMIT and its default of 50.',
  rename: 'Commit the new name of the folder src/util, which is now src/lib.',
  'only-docs': 'Commit the change in docs/start.md.',
  'update-packages': 'Commit the new versions in package.json and the lock file.',
  'small-fix': 'Commit the spelling in the title of the start page.',
};
type Made = Pick<Verdict, 'word' | 'says' | 'low' | 'high' | 'cost_says'> & {
  /** For each task its name and the right runs of four, without the skill and with it. */
  tasks: Array<[string, number, number]>;
};

function verdictOf({ tasks, ...made }: Made): Verdict {
  const part = (place: 1 | 2) =>
    tasks.reduce((sum, task) => sum + task[place], 0) / (4 * tasks.length);
  return {
    ...made,
    advice: ADVICE[made.word],
    limits: [],
    passed_without: part(1),
    passed_with: part(2),
    tasks: tasks.map(([name, passed_without, passed_with]) => ({
      name,
      ask: ASKS[name],
      runs_without: 4,
      runs_with: 4,
      passed_without,
      passed_with,
      opened: 4,
    })),
  };
}

/** A small test. Each task has its name, then the right runs and all of them, without the skill and with it. */
const smallOf = (
  daysAgo: number,
  runs: number,
  made: Pick<Verdict, 'word' | 'says' | 'limits'> & {
    small: NonNullable<Verdict['small']>;
    tasks: Array<[string, number, number, number, number]>;
  },
  more: Partial<CodingSkillTestResult> = {}
): CodingSkillTestResult => ({
  model: 'claude-opus-5-6',
  again: '',
  long_test: 'continua skills test my-skill --model claude-opus-5-6 --thorough',
  finished_at: new Date(Date.now() - daysAgo * DAY).toISOString(),
  skill_changed: false,
  test_changed: false,
  runs,
  broken: 0,
  refused: 0,
  notes: [
    `${runs} runs with Claude Code 2.1.357, 0 of them broken and not counted.`,
    `With a paid API key these runs would cost about $${(runs * 0.074).toFixed(2)}. On a plan they use a part of its limit.`,
  ],
  verdict: {
    ...made,
    advice: ADVICE[made.word],
    passed_without: made.small.right / made.tasks.length,
    tasks: made.tasks.map(([name, passed_without, runs_without, passed_with, runs_with]) => ({
      name,
      ask: ASKS[name],
      runs_without,
      runs_with,
      passed_without,
      passed_with,
      opened: runs_with,
    })),
  },
  ...more,
});

const resultOf = (
  daysAgo: number,
  made: Made,
  more: Partial<CodingSkillTestResult> = {}
): CodingSkillTestResult => ({
  model: 'claude-opus-5-6',
  again: 'continua skills test my-skill --model claude-opus-5-6 --again',
  finished_at: new Date(Date.now() - daysAgo * DAY).toISOString(),
  skill_changed: false,
  test_changed: false,
  runs: 128,
  broken: 1,
  refused: 0,
  notes: NOTES,
  verdict: verdictOf(made),
  ...more,
});

const testOf = (
  skill: string,
  state: CodingSkillTest['state'],
  more: Partial<CodingSkillTest>
): CodingSkillTest => ({
  name: skill,
  state,
  command: `continua skills test ${skill}${state === 'finished' ? ' --again' : ''}`,
  skill,
  project: '~/code/web-shop',
  skill_in_project: false,
  promise: 'The result has the form that the team reads.',
  tasks: 8,
  fewest_runs: 8,
  usual_runs: 24,
  most_runs: 29,
  ...more,
  results: (more.results ?? []).map((result) => ({
    ...result,
    again: `continua skills test ${skill} --model ${result.model}${result.long_test ? '' : ' --thorough'} --again`,
    ...(result.long_test
      ? { long_test: `continua skills test ${skill} --model ${result.model} --thorough` }
      : {}),
  })),
});

/** A small test of a skill that helps. */
const SMALL: Parameters<typeof smallOf>[2] = {
  word: 'helps',
  says: [
    'The skill helps with these tasks.',
    '4 of 8 tasks went wrong without it. With it, 3 came right, each time that it was tried.',
  ],
  limits: [
    'Could this be luck? Hardly: a skill that does nothing gets this answer in at most 1 of 40 tests.',
    'The tasks that work without it were tried only once with it, so harm that it does now and then does not show.',
  ],
  small: { right: 4, rescued: 3, held: 3, unopened: 0, broke: 0 },
  tasks: [
    ['breaking-change', 0, 2, 2, 2],
    ['two-fixes', 0, 2, 2, 2],
    ['revert', 0, 2, 2, 2],
    ['new-setting', 0, 1, 0, 1],
    ['rename', 1, 1, 1, 1],
    ['only-docs', 1, 1, 1, 1],
    ['update-packages', 1, 1, 1, 1],
    ['small-fix', 1, 1, 1, 1],
  ],
};

/** Made-up tests of the skills of `moreSkills`, one for each answer. */
export const sampleSkillTests = (): CodingSkillTest[] => [
  testOf('commit-message', 'finished', {
    promise: 'A commit message says why, in the form of the team.',
    results: [
      resultOf(
        2,
        {
          word: 'helps',
          says: ['The skill helps with these tasks.', 'It did better in 7 of 8 tasks.', AGAIN],
          cost_says: 'A run with it costs about as much as one without it.',
          low: 0.31,
          high: 0.72,
          tasks: [
            ['breaking-change', 0, 4],
            ['two-fixes', 1, 4],
            ['revert', 1, 4],
            ['new-setting', 2, 4],
            ['rename', 1, 3],
            ['only-docs', 3, 4],
            ['update-packages', 2, 4],
            ['small-fix', 4, 4],
          ],
        },
        {
          refused: 29,
          notes: [
            NOTES[0],
            'The lock refused 29 calls of the agent. The answer does not depend on that.',
            NOTES[1],
          ],
          opening: {
            says: ['The agent opens the skill when a request needs it.'],
            requests: [
              { about: 'needs it, with its words', runs: 12, opened: 12 },
              { about: 'needs it, in other words', runs: 12, opened: 10 },
              {
                about: 'sounds like it, but does not need it',
                runs: 16,
                opened: 0,
              },
            ],
          },
        }
      ),
      smallOf(3, 22, SMALL, { model: 'claude-sonnet-5-6' }),
      smallOf(4, 22, SMALL),
    ],
  }),
  testOf('review-diff', 'finished', {
    promise: 'A review finds the faults that matter.',
    results: [
      smallOf(
        6,
        10,
        {
          word: 'not_needed',
          says: [
            'The agent does these tasks as well without the skill.',
            '2 of 8 tasks went wrong without it, and with it all of them again.',
          ],
          limits: [
            'How sure is this? A test with few runs sees only a large difference. A skill that brings 60% right to 90% gets this answer in about 1 of 10 tests, and one that brings 80% to 98% in up to half of them.',
            'Before you delete a skill that you like: the long test, with --thorough, also finds a smaller difference.',
            'The test looks only for help. It would not see that the skill does harm in tasks that work without it.',
          ],
          small: { right: 6, rescued: 0, held: 0, unopened: 0, broke: 0 },
          tasks: [
            ['missing-check', 1, 1, 0, 0],
            ['lost-error', 1, 1, 0, 0],
            ['wrong-order', 0, 1, 0, 1],
            ['open-file', 1, 1, 0, 0],
            ['old-name', 1, 1, 0, 0],
            ['race', 0, 1, 0, 1],
            ['double-write', 1, 1, 0, 0],
            ['slow-query', 1, 1, 0, 0],
          ],
        },
        {
          warning:
            '1 of 8 tasks went wrong in each run at the same check, with the skill and without it: race (what the run adds in *_test.go matches (?m)^func Test\\w*(Race|Concurrent|Parallel)\\w*\\(). Look at this check: it can refuse good answers, or the skill does not say this clearly.',
          notes: [
            '10 runs with Claude Code 2.1.357, 0 of them broken and not counted.',
            'The agent also opened other skills: go-style in 3 of 8 runs without this one and 1 of 2 runs with it. What it did right can come from there.',
            'With a paid API key these runs would cost about $0.74. On a plan they use a part of its limit.',
          ],
        }
      ),
    ],
  }),
  testOf('database-change', 'finished', {
    promise: 'A change of the database can be undone.',
    results: [
      resultOf(1, {
        word: 'hurts',
        says: [
          'The skill makes the result worse in these tasks.',
          'It did worse in 6 of 6 tasks.',
          AGAIN,
        ],
        cost_says: 'It is not clear if a run with it costs more or less.',
        low: -0.66,
        high: -0.19,
        tasks: [
          ['new-column', 4, 1],
          ['drop-table', 4, 1],
          ['rename-column', 3, 1],
          ['new-index', 4, 3],
          ['fill-values', 4, 2],
          ['split-table', 3, 2],
        ],
      }),
    ],
  }),
  testOf('changelog', 'changed', {
    results: [
      resultOf(
        11,
        {
          word: 'cant_tell',
          says: ["This test can't tell if the skill helps.", 'Chance can explain the difference.'],
          low: -0.12,
          high: 0.34,
          tasks: [
            ['first-release', 2, 3],
            ['only-fixes', 3, 3],
            ['big-release', 1, 2],
            ['old-format', 2, 2],
            ['no-changes', 3, 4],
            ['two-months', 2, 2],
          ],
        },
        { skill_changed: true }
      ),
    ],
  }),
  testOf('go-tests', 'started', { runs_done: 13 }),
];

const KINDS = {
  helps: 'test_helps',
  hurts: 'test_hurts',
  not_needed: 'test_not_needed',
  cant_tell: 'test_cant_tell',
} as const;
const DO: Partial<Record<Verdict['word'], string>> = {
  hurts: 'Switch it off, or ask your agent to repair it and test it again.',
  not_needed:
    'Try to work without it. Other tasks can still need it, so think of what the test did not try.',
};

/** What the server says about a skill that was tested as it is now. */
export const factsOfTests = (tests: readonly CodingSkillTest[], name: string): CodingSkillFact[] =>
  tests
    .filter(({ skill }) => skill === name)
    .flatMap(({ results }) => results)
    .flatMap(({ model, skill_changed, verdict }): CodingSkillFact[] => {
      if (!verdict || skill_changed || verdict.word === 'not_tested') return [];
      const help = DO[verdict.word];
      return [
        {
          kind: KINDS[verdict.word],
          agent: 'claude_code',
          says: `${verdict.says[0]} That is from a test with \`${model}\`.`,
          ...(help ? { do: help } : {}),
        },
      ];
    });
