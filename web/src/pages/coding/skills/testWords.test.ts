import { describe, expect, it } from 'vitest';
import type { CodingSkillTest, CodingSkillTestResult } from '../../../api/coding';
import { sampleSkillTests } from '../fixture/skillTests';
import { chipOfAll, chipOfNow, resultsOf } from './testWords';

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

describe('the results of a skill', () => {
  it('shows what is so now before what is newer', () => {
    const [result, ...more] = resultsOf([
      testOf([{ finished_at: at(1) }]),
      testOf([{ ...hurts.results[0], finished_at: at(2), skill_changed: true }]),
    ]);
    expect(more).toEqual([]);
    expect(result.verdict?.word).toBe('helps');
    expect(chipOfAll([result])?.text).toBe('Helps');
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

  it('tells two skills of one name apart by their projects', () => {
    const results = resultsOf([
      testOf([{}], { skill_in_project: true, project: '~/code/a' }),
      testOf([hurts.results[0]], { skill_in_project: true, project: '~/code/b' }),
    ]);
    expect(results.map(({ label }) => label).sort()).toEqual(['Opus 5.6, a', 'Opus 5.6, b']);
    expect(chipOfAll(results)?.text).toBe('Differs');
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
    expect(chipOfNow(old)).toBeUndefined();
    expect(chipOfAll(old)?.text).toBe('Old result');
  });
});
