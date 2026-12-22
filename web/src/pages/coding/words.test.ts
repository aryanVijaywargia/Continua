import { describe, expect, it } from 'vitest';
import type { CodingFact, CodingFinding } from '../../api/coding';
import { findingFor } from './problemFinding';
import { plainSentence, sentenceParts } from './words';

describe('a sentence of the server', () => {
  it('has its commands apart from the words', () => {
    expect(sentenceParts('`go test` failed 3 times. `make` worked.')).toEqual([
      { text: 'go test', isCommand: true },
      { text: ' failed 3 times. ', isCommand: false },
      { text: 'make', isCommand: true },
      { text: ' worked.', isCommand: false },
    ]);
  });

  it('keeps the backticks that a command has itself', () => {
    expect(plainSentence('`` echo `date` `` failed.')).toBe('echo `date` failed.');
    expect(plainSentence('One ` alone.')).toBe('One ` alone.');
  });
});

describe('the finding about a problem', () => {
  const session = { agent: 'codex', repository: { id: 'r1', name: 'one' } } as const;
  const base = { ...session, decision: { state: 'open' } };
  const failed = (failed_command: string) =>
    ({ ...base, kind: 'worked_instead', worked_instead: { failed_command } }) as CodingFinding;
  const again: CodingFact = { kind: 'failed_again', label: 'pnpm test', count: 3 };

  it('is about the same command', () => {
    const other = failed('make lint');
    const same = failed('pnpm test');
    expect(findingFor(again, session, [other, same])).toBe(same);
    expect(findingFor(again, session, [other])).toBeUndefined();
    expect(findingFor({ kind: 'failed_again', count: 3 }, session, [other])).toBeUndefined();
  });

  it('is about a check that failed without a mark in this session', () => {
    const finding = {
      ...base,
      kind: 'unmarked_failures',
      unmarked_failures: { check: 'go test' },
    } as CodingFinding;
    const fact: CodingFact = { kind: 'unmarked_failures', count: 1 };
    const step = { step_id: 's', session_id: 'x', seq: 1 };
    const problem = (title?: string) =>
      [{ kind: 'unmarked_failure', step, at: '2026-12-22T10:00:00Z', title }] as const;
    expect(findingFor(fact, session, [finding], problem('go test ./... | tail'))).toBe(finding);
    expect(findingFor(fact, session, [finding], problem('eslint . | tail'))).toBeUndefined();
    expect(findingFor(fact, session, [finding], problem())).toBeUndefined();
  });
});
