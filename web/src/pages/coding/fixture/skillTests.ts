import type { CodingSkillFact, CodingSkillTest, CodingSkillTestResult } from '../../../api/coding';

const DAY = 86_400_000;
const AGAIN = 'New runs showed the same again. The numbers are from these new runs.';
const NOTES = [
  '128 runs with Claude Code 2.1.357, 1 of them broken and not counted.',
  'With a paid API key these runs would cost about $9.40. On a plan they use a part of its limit.',
];

type Verdict = NonNullable<CodingSkillTestResult['verdict']>;
type Made = Pick<Verdict, 'word' | 'says' | 'low' | 'high' | 'cost_says'> & {
  /** For each task its name and the right runs of four, without the skill and with it. */
  tasks: Array<[string, number, number]>;
};

function verdictOf({ tasks, ...made }: Made): Verdict {
  const part = (place: 1 | 2) =>
    tasks.reduce((sum, task) => sum + task[place], 0) / (4 * tasks.length);
  return {
    ...made,
    passed_without: part(1),
    passed_with: part(2),
    tasks: tasks.map(([name, passed_without, passed_with]) => ({
      name,
      runs: 4,
      passed_without,
      passed_with,
      opened: 4,
    })),
  };
}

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
  fewest_runs: 32,
  most_runs: 128,
  ...more,
  results: (more.results ?? []).map((result) => ({
    ...result,
    again: `continua skills test ${skill} --model ${result.model} --again`,
  })),
});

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
            'The lock refused 29 calls of the agent. If the skill needs the internet or files outside of the project, this test is not fair to it.',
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
      resultOf(
        3,
        {
          word: 'helps',
          says: ['The skill helps with these tasks.', 'It did better in 6 of 6 tasks.', AGAIN],
          cost_says: "A run with it costs about 14% more, of a plan's limit or in money.",
          low: 0.4,
          high: 0.81,
          tasks: [
            ['breaking-change', 0, 4],
            ['two-fixes', 0, 4],
            ['revert', 1, 4],
            ['new-setting', 1, 3],
            ['rename', 1, 3],
            ['only-docs', 2, 4],
          ],
        },
        { model: 'claude-sonnet-5-6' }
      ),
    ],
  }),
  testOf('review-diff', 'finished', {
    promise: 'A review finds the faults that matter.',
    results: [
      resultOf(6, {
        word: 'not_needed',
        says: [
          'The agent does these tasks as well without the skill.',
          'Most tasks work without the skill, so there is little that it could make better.',
        ],
        cost_says: "A run with it costs about 18% more, of a plan's limit or in money.",
        low: -0.09,
        high: 0.06,
        tasks: [
          ['missing-check', 4, 4],
          ['lost-error', 4, 4],
          ['wrong-order', 4, 3],
          ['open-file', 4, 4],
          ['old-name', 3, 4],
          ['race', 4, 4],
        ],
      }),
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
  testOf('go-tests', 'started', { runs_done: 41 }),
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
