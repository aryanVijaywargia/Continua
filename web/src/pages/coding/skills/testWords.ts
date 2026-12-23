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

type Word = NonNullable<CodingSkillTestResult['verdict']>['word'];
type ResultChip = { text: string; tone: ChipTone };

const WORDS: Record<Word, ResultChip | undefined> = {
  helps: { text: 'Helps', tone: 'good' },
  hurts: { text: 'Hurts', tone: 'bad' },
  not_needed: { text: 'Not needed', tone: 'look' },
  cant_tell: { text: 'Can’t tell', tone: 'plain' },
  not_tested: undefined,
};

/** What to do with the skill, before the sentence that says why. */
export const ADVICE: Record<NonNullable<CodingSkillTestResult['verdict']>['advice'], string> = {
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

/** One word for the skill as it is now, with all models. */
export function chipOfNow(results: readonly SkillResult[]): ResultChip | undefined {
  const chips = results.flatMap((result) => (result.skill_changed ? [] : (chipOf(result) ?? [])));
  return chips.some(({ text }) => text !== chips[0].text)
    ? { text: 'Differs', tone: 'look' }
    : chips[0];
}

/** The same for a list, where a skill can have only a result from before it was changed. */
export const chipOfAll = (results: readonly SkillResult[]): ResultChip | undefined =>
  chipOfNow(results) ?? (results.some(chipOf) ? OLD : undefined);

export interface TestsOfSkill {
  tests: CodingSkillTest[];
  /** One for each model, the newest first. */
  results: SkillResult[];
}

const NONE: TestsOfSkill = { tests: [], results: [] };

/** The tests of each skill, by its name. `isReady` is false until the server answered. */
export function useSkillTests() {
  const { data } = useCodingSkillTests();
  const { data: advice } = useCodingSkills(useAllTime());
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
  return {
    all: [...byName.values()],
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

type Verdict = NonNullable<CodingSkillTestResult['verdict']>;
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
