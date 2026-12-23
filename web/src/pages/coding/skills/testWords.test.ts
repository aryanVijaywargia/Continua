import { describe, expect, it } from 'vitest';
import type { CodingSkillTest, CodingSkillTestResult } from '../../../api/coding';
import { sampleSkillTests } from '../fixture/skillTests';
import { answerOf, isOutdated, partsOf, resultsOf } from './testWords';

const [helps, , hurts] = sampleSkillTests();
const at = (day: number) => new Date(Date.UTC(2026, 0, day)).toISOString();
const testOf = (
  results: Array<Partial<CodingSkillTestResult>>,
  more: Partial<CodingSkillTest> = {}
): CodingSkillTest => ({
  ...helps,
  ...more,
  results: results.map((result) => ({ ...helps.results[0], ...result })),
});

describe('the bar of a small test', () => {
  const { verdict } = helps.results[1];
  const words = (small: Partial<NonNullable<NonNullable<typeof verdict>['small']>>) =>
    partsOf({ ...verdict!, small: { ...verdict!.small!, ...small } }).map(
      ({ count, text }) => `${count} ${text}`
    );

  it('has each task once', () => {
    expect(words({})).toEqual([
      '4 right without it',
      '3 more with it',
      '1 wrong with it and without it',
    ]);
    expect(words({ right: 3, rescued: 3, held: 2, unopened: 1, broke: 1 })).toEqual([
      '2 right without it',
      '2 more with it',
      '1 not clear',
      '1 right, but it was not opened',
      '1 wrong with it and without it',
      '1 wrong only with it',
    ]);
    expect(words({ right: 8, rescued: 0, held: 0 })).toEqual(['8 right without it']);
  });

  it('is only for a small test', () => {
    expect(partsOf(helps.results[0].verdict!)).toEqual([]);
  });
});

describe('the results of a skill', () => {
  it('shows what is so now before what is newer', () => {
    const [result, ...more] = resultsOf([
      testOf([{ finished_at: at(1) }]),
      testOf([{ ...hurts.results[0], finished_at: at(2), skill_changed: true }]),
    ]);
    expect(more).toEqual([]);
    expect(result.verdict?.word).toBe('helps');
    expect(answerOf([result])?.is).toBe('helps');
  });

  it('keeps the verdict when a later check looked only if the agent opens the skill', () => {
    const { opening } = helps.results[0];
    const [result] = resultsOf([
      testOf([{ finished_at: at(1), opening: undefined }]),
      testOf([{ finished_at: at(2), verdict: undefined }]),
    ]);
    expect(result.verdict?.word).toBe('helps');
    expect(result.opening).toEqual(opening);
  });

  it('believes a long test more than a newer small one', () => {
    const [, small] = helps.results;
    const model = 'claude-opus-5-6';
    const [result] = resultsOf([
      testOf([{ finished_at: at(1) }, { ...small, model, finished_at: at(2) }]),
    ]);
    expect(small.verdict?.small).toBeDefined();
    expect(result.finished_at).toBe(at(1));
    expect(result.other?.finished_at).toBe(at(2));
    const [changed] = resultsOf([
      testOf([
        { finished_at: at(1), skill_changed: true },
        { ...small, model, finished_at: at(2) },
      ]),
    ]);
    expect(changed.finished_at).toBe(at(2));
    const [repaired] = resultsOf([
      testOf([
        { finished_at: at(1), test_changed: true },
        { ...small, model, finished_at: at(2) },
      ]),
    ]);
    expect(repaired.finished_at).toBe(at(2));
  });

  it('names the other kind of test by its answer, not by a newer one without any', () => {
    const [long, small] = helps.results;
    const model = long.model;
    const none = { ...small.verdict!, word: 'not_tested', advice: 'not_sure' } as const;
    const [result] = resultsOf([
      testOf([
        { finished_at: at(1) },
        { ...small, model, finished_at: at(2) },
        { ...small, model, finished_at: at(3), verdict: none },
      ]),
    ]);
    expect(result.other?.finished_at).toBe(at(2));
  });

  it('tells two skills of one name apart by their projects', () => {
    const results = resultsOf([
      testOf([{}], { skill_in_project: true, project: '~/code/a' }),
      testOf([hurts.results[0]], { skill_in_project: true, project: '~/code/b' }),
    ]);
    expect(results.map(({ label }) => label).sort()).toEqual(['Opus 5.6, a', 'Opus 5.6, b']);
    expect(answerOf(results)?.is).toBe('differs');
  });

  it('tells them apart also when their folders have the same last name', () => {
    const results = resultsOf([
      testOf([{}], { skill_in_project: true, project: '~/old/shop' }),
      testOf([hurts.results[0]], { skill_in_project: true, project: '~/work/shop' }),
    ]);
    expect(results.map(({ label }) => label).sort()).toEqual([
      'Opus 5.6, ~/old/shop',
      'Opus 5.6, ~/work/shop',
    ]);
  });

  it('puts no old check of the opening under a verdict of today', () => {
    const [result] = resultsOf([
      testOf([{ opening: undefined }]),
      testOf([{ verdict: undefined, skill_changed: true }]),
    ]);
    expect(result.verdict?.word).toBe('helps');
    expect(result.opening).toBeUndefined();
  });

  it('does not count an old result as one of today', () => {
    const old = resultsOf([testOf([{ skill_changed: true }])]);
    expect(answerOf(old)).toBeUndefined();
    expect(isOutdated(old)).toBe(true);
  });

  it('has one answer for models that ask for the same, the worst first', () => {
    const not = { ...hurts.results[0].verdict!, word: 'not_needed' } as const;
    const results = resultsOf([
      testOf([
        { ...hurts.results[0], model: 'claude-sonnet-5-6', verdict: not },
        { ...hurts.results[0], model: 'claude-opus-5-6' },
      ]),
    ]);
    const answer = answerOf(results);
    expect(answer?.is).toBe('hurts');
    expect(answer?.from.label).toBe('Opus 5.6');
  });

  it('does not take a check of the opening for an old result', () => {
    const results = resultsOf([testOf([{ verdict: undefined }])]);
    expect(answerOf(results)).toBeUndefined();
    expect(isOutdated(results)).toBe(false);
  });
});
