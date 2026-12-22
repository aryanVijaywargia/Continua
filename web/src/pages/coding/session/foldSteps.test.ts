import { describe, expect, it } from 'vitest';
import type { CodingStep } from '../../../api/coding';
import { foldSteps, isSilent } from './foldSteps';

const step = (seq: number, over: Partial<CodingStep>): CodingStep => ({
  id: `1-${seq}`,
  seq,
  session_id: 's',
  kind: 'TOOL',
  name: 'Read',
  mark: 'ok',
  started_at: '2026-12-01T10:00:00Z',
  tokens: { input: 0, cache_write: 0, cache_read: 0, output: 0 },
  has_input: true,
  has_output: true,
  inherited: false,
  ...over,
});
const silent = (seq: number) => step(seq, { kind: 'LLM', name: 'model', has_output: false });

describe('foldSteps', () => {
  it('puts the answers without words into the line of the tools that they called', () => {
    const groups = foldSteps([
      silent(1),
      step(2, {}),
      silent(3),
      step(4, { name: 'Edit' }),
      step(5, { kind: 'LLM', title: 'Done.' }),
    ]);
    expect(groups.map((group) => group.kind)).toEqual(['folded', 'step']);
    expect(groups[0]).toMatchObject({ summary: 'Read, Edit', tools: [{ seq: 2 }, { seq: 4 }] });
  });

  it('folds nothing around one tool or a problem', () => {
    const groups = foldSteps([
      silent(1),
      step(2, { mark: 'error', problem: 'error' }),
      silent(3),
      step(4, {}),
    ]);
    expect(groups.map((group) => group.kind)).toEqual(['step', 'step', 'step', 'step']);
  });

  it('takes an answer whose words are hidden for one with words', () => {
    expect(isSilent(silent(1))).toBe(true);
    expect(isSilent(step(1, { kind: 'LLM' }))).toBe(false);
  });
});
