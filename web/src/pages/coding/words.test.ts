import { describe, expect, it } from 'vitest';
import type { CodingFact, CodingFinding, CodingSession } from '../../api/coding';
import { findingFor } from './problemFinding';
import { differenceText, problemShareText } from './home/compare';
import { fullName, hintOf } from './projectLook';
import {
  ageText,
  factText,
  modelName,
  noProblemText,
  plainSentence,
  requestLength,
  sentenceParts,
  serverName,
  sessionLength,
  shortAge,
  toolName,
} from './words';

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

describe('a fact of a session', () => {
  it('says what the last test run showed when the agent said that the tests pass', () => {
    const said = (shown: CodingFact['shown']) => factText({ kind: 'said_passed', count: 1, shown });
    expect(said('failed')).toBe('Said that the tests pass, but the last run had failed');
    expect(said('no_tests')).toBe('Said that the tests pass, but the last run had no test in it');
    expect(said('not_run')).toBe('Said that the tests pass, but no test ran');
  });
});

describe('the name of an MCP server', () => {
  it('says that a server with only an id is a connector', () => {
    const id = '1b2c3d4e-0000-4000-8000-0123456789ab';
    expect(serverName(id)).toBe('claude.ai connector 1b2c3d4e…');
    expect(toolName(`mcp__${id}__list_events`)).toBe(
      'list_events of claude.ai connector 1b2c3d4e…'
    );
    expect(toolName('mcp__tracker__list_events')).toBe('list_events of tracker');
    expect(toolName('Bash')).toBe('Bash');
  });
});

describe('the difference to the time before', () => {
  it('has fewer things, and less of an amount', () => {
    expect(differenceText(1, 2, '7d')).toBe('1 fewer than in the 7 days before');
    expect(differenceText(1, 2, '7d', (cost) => `$${cost}`)).toBe(
      '$1 less than in the 7 days before'
    );
    expect(differenceText(3, 2, '7d')).toBe('1 more than in the 7 days before');
    expect(differenceText(3, 2, 'today')).toBe('1 more than at this time yesterday');
  });

  it('is a part of a number that is large enough', () => {
    expect(differenceText(15, 20, '30d')).toBe('−25% from the 30 days before');
    expect(differenceText(15, 9, '30d')).toBe('6 more than in the 30 days before');
    expect(differenceText(20, 20, 'today')).toBe('Same as this time yesterday');
    expect(differenceText(2001, 2000, '7d')).toBe('About the same as the 7 days before');
    expect(differenceText(20, 10, 'all')).toBeUndefined();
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

describe('two projects of one name', () => {
  const shop = { id: 'r-1', name: 'shop' };

  it('are named with the folder above, or with the time of the last session', () => {
    expect(fullName({ ...shop, parent: 'dev/work' })).toBe('dev/work/shop');
    expect(hintOf({ ...shop, parent: 'dev/work' })).toBe('dev/work');
    expect(fullName({ ...shop, parent: '/' })).toBe('/shop');
    const last_used_at = new Date(2025, 4, 3, 12).toISOString();
    expect(fullName({ ...shop, last_used_at })).toBe('shop, last used Sat 3 May 2025, 12:00');
    expect(hintOf({ ...shop, last_used_at })).toBe('Sat 3 May 2025, 12:00');
  });

  it('need no more than the name when no other project has it', () => {
    expect(fullName(shop)).toBe('shop');
    expect(hintOf(shop)).toBeUndefined();
  });
});

it('says how long ago in a few letters', () => {
  const now = new Date('2026-12-15T12:00:00Z');
  const ages = ['2026-12-15T11:59:40Z', '2026-12-15T11:36:00Z', '2026-12-15T09:00:00Z'];
  expect(ages.map((time) => shortAge(time, now))).toEqual(['now', '24m', '3h']);
  expect(shortAge('2026-12-10T11:00:00Z', now)).toBe('5d');
  expect(ages.map((time) => ageText(time, now))).toEqual(['just now', '24m ago', '3h ago']);
});

describe('the length of what an agent did', () => {
  it('is not known when no step has a time', () => {
    expect([requestLength(1500), sessionLength(90_000)]).toEqual(['1.50s', '2 min']);
    expect([requestLength(0), sessionLength(0)]).toEqual(['Time not known', 'Not known']);
  });
});

describe('what the history of an agent leaves out', () => {
  it('is not called good or zero', () => {
    const of = (agent: string) => noProblemText({ agent } as CodingSession);
    expect(of('codex')).toBe('Continua saw no problem in this session.');
    expect(of('cursor')).toBe('Cursor keeps no results, so Continua cannot see what went wrong.');
    expect(modelName('unknown')).toBe('Model not recorded');
  });
});

describe('the share of the sessions with a problem', () => {
  it('leaves out those whose agent keeps no results', () => {
    const now = { sessions: 30, with_problems: 5, without_results: 10 };
    expect(problemShareText(now, { sessions: 20, with_problems: 5 }, '7d')).toEqual({
      text: '25% of sessions with results, before 25%',
      isBetter: false,
    });
  });
});
