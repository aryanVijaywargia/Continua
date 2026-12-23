import type { CodingSkillTest, CodingSkillTestResult } from '../../../api/coding';
import type { ChipTone } from '../kit';
import { useCodingSkills, useCodingSkillTests } from '../queries';
import { useAllTime } from '../view';
import { modelName } from '../words';

/** What the tests of a skill showed with one model. */
export interface SkillResult extends CodingSkillTestResult {
  test: CodingSkillTest;
  /** Tells the results of a skill apart: the model, and the project when two of them have a skill of this name. */
  label: string;
  /** The long test when this is a small one, and the other way round. */
  other?: Omit<SkillResult, 'other'>;
}

type Verdict = NonNullable<CodingSkillTestResult['verdict']>;
type Word = Verdict['word'];
type ResultChip = { text: string; tone: ChipTone };

const WORDS: Record<Word, ResultChip | undefined> = {
  helps: { text: 'Helps', tone: 'good' },
  hurts: { text: 'Hurts', tone: 'bad' },
  not_needed: { text: 'Not needed', tone: 'look' },
  cant_tell: { text: 'Can’t tell', tone: 'plain' },
  not_tested: undefined,
};

/** What to do with the skill, before the sentence that says why. */
export const ADVICE: Record<Verdict['advice'], string> = {
  keep: 'Keep it.',
  drop: 'Try to work without it.',
  not_sure: 'Not sure yet.',
};

const OLD: ResultChip = { text: 'Old result', tone: 'plain' };

/** One word for a result, and nothing for a check that only looked if the agent opens the skill. */
export function chipOf({ skill_changed, verdict }: CodingSkillTestResult): ResultChip | undefined {
  const chip = verdict && WORDS[verdict.word];
  return chip && (skill_changed ? OLD : chip);
}

/** What the tests say about a skill as it is now, with all models. */
export interface TestAnswer {
  is: Word | 'differs';
  /** The result that the answer is from, or the first one when they differ. */
  from: SkillResult & { verdict: Verdict };
}

/** Undefined when no test says something about the skill as it is now. */
export function answerOf(results: readonly SkillResult[]): TestAnswer | undefined {
  const now = results.filter(
    (result): result is TestAnswer['from'] => result.verdict !== undefined && !result.skill_changed
  );
  const clear = now.filter(({ verdict }) => verdict.word !== 'not_tested');
  const from =
    clear.find(({ verdict }) => verdict.word === 'hurts') ??
    clear.find(({ verdict }) => verdict.word === 'not_needed') ??
    clear[0] ??
    now[0];
  if (!from) return undefined;
  const differs = clear.some(({ verdict }) => verdict.advice !== from.verdict.advice);
  return { from, is: differs ? 'differs' : from.verdict.word };
}

/** Is the only answer from before a change of the skill? */
export const isOutdated = (results: readonly SkillResult[]) =>
  !answerOf(results) && results.some(({ skill_changed, verdict }) => skill_changed && verdict);

export interface TestsOfSkill {
  tests: CodingSkillTest[];
  /** One for each model, the newest first. */
  results: SkillResult[];
}

/** The test of a skill that somebody has to go on with: one that runs, or the only one there is. */
export const waitingOf = ({ results, tests }: TestsOfSkill) =>
  tests.find(({ state }) => state === 'started') ??
  (results.length === 0
    ? tests.find(({ state }) => state === 'invalid' || state === 'over' || state === 'ready')
    : undefined);

const NONE: TestsOfSkill = { tests: [], results: [] };

/** The tests of each skill, by its name. `isReady` is false until the server answered. */
export function useSkillTests() {
  const tests = useCodingSkillTests();
  const skills = useCodingSkills(useAllTime());
  const { data } = tests;
  const { data: advice } = skills;
  const byName = new Map<string, TestsOfSkill>();
  const add = (skill: string, names: readonly string[]) => {
    const tests = data?.tests.filter(({ name }) => names.includes(name)) ?? [];
    if (tests.length > 0) byName.set(skill, { tests, results: resultsOf(tests) });
  };
  for (const { name, tests } of advice?.skills ?? []) add(name, tests);
  // Skills that are switched off or gone have no advice. Their tests know the name.
  const others = data?.tests.filter(({ name }) => advice?.other_tests.includes(name)) ?? [];
  for (const skill of new Set(others.map((test) => test.skill))) {
    if (skill) {
      add(
        skill,
        others.filter((test) => test.skill === skill).map(({ name }) => name)
      );
    }
  }
  const failed = [tests, skills].filter(({ data: found, isError }) => isError && !found);
  return {
    /** The name is that of the skill, and not of its folder, which a test has. */
    all: [...byName].map(([name, found]) => ({ name, ...found })),
    /** Why there is no answer, and how to ask again. */
    failed: failed[0]?.error && {
      error: failed[0].error,
      retry: () => failed.forEach(({ refetch }) => void refetch()),
    },
    isReady: data !== undefined && advice !== undefined,
    of: (name: string) => byName.get(name) ?? NONE,
  };
}

/** What is about the skill and the test as they are now goes first, then the long test, which sees more than a small one. */
const byWorth = (a: SkillResult, b: SkillResult) =>
  Number(a.skill_changed) - Number(b.skill_changed) ||
  Number(a.test_changed) - Number(b.test_changed) ||
  Number(isSmall(a)) - Number(isSmall(b)) ||
  byAge(a, b);
export const isSmall = ({ verdict }: CodingSkillTestResult) => verdict?.small !== undefined;
const byAge = (a: SkillResult, b: SkillResult) => b.finished_at.localeCompare(a.finished_at);

export function resultsOf(tests: readonly CodingSkillTest[]): SkillResult[] {
  const places = [...new Set(tests.map(placeOf))];
  const all = tests
    .flatMap((test) =>
      test.results.map((result) => ({
        ...result,
        test,
        label:
          places.length > 1
            ? `${modelName(result.model)}, ${shortPlace(placeOf(test), places)}`
            : modelName(result.model),
      }))
    )
    .sort(byWorth);
  return [...new Set(all.map(({ label }) => label))]
    .map((label) => {
      const own = all.filter((result) => result.label === label);
      // A check of the opening is a part of the answer, and does not take the place of a verdict.
      const withOpening = (result: SkillResult) => ({
        ...result,
        opening:
          result.opening ??
          own.find(
            (one) =>
              one.opening &&
              one.skill_changed === result.skill_changed &&
              one.test_changed === result.test_changed
          )?.opening,
      });
      const best = own.find(chipOf) ?? own[0];
      const others = own.filter(
        (one) => best.verdict && one.verdict && isSmall(one) !== isSmall(best)
      );
      const other = others.find(chipOf) ?? others[0];
      return { ...withOpening(best), other: other && withOpening(other) };
    })
    .sort(byAge);
}

export interface TaskPart {
  /** Without a color, it is an empty cell with a line around it. */
  color?: string;
  count: number;
  /** After the count, such as in "4 right without it". */
  text: string;
}

/** What became of all tasks of a small test. Each task is in one part. */
export function partsOf({ small, tasks }: Verdict): TaskPart[] {
  if (!small) return [];
  const { broke, held, rescued, right, unopened } = small;
  const parts = [
    { color: 'var(--bar)', count: right - broke, text: 'right without it' },
    { color: 'var(--series-1)', count: held, text: 'more with it' },
    {
      color: 'color-mix(in srgb, var(--series-1) 50%, var(--heat-0))',
      count: rescued - held,
      text: 'not clear',
    },
    {
      color: 'color-mix(in srgb, var(--bar) 50%, var(--heat-0))',
      count: unopened,
      text: 'right, but it was not opened',
    },
    {
      count: tasks.length - right - rescued - unopened,
      text: 'wrong with it and without it',
    },
    { color: 'var(--err)', count: broke, text: 'wrong only with it' },
  ];
  return parts.filter(({ count }) => count > 0);
}

/** The project of a skill, or nothing for one that the person has in all projects. */
const placeOf = ({ project, skill_in_project }: CodingSkillTest) =>
  skill_in_project === false ? '' : (project ?? '');

function shortPlace(place: string, places: readonly string[]) {
  const last = (path: string) => path.split('/').at(-1);
  const isUnique = places.filter((other) => last(other) === last(place)).length === 1;
  return (isUnique ? last(place) : place) || 'all projects';
}
