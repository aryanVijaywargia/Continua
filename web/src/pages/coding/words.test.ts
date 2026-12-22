import { describe, expect, it } from 'vitest';
import type { CodingFact, CodingFinding } from '../../api/coding';
import { findingFor } from './problemFinding';
import { columnsOf } from './home/columns';
import { differenceText } from './home/compare';
import { projectHints } from './projectLook';
import { factText, plainSentence, sentenceParts, serverName, shortAge, toolName } from './words';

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

describe('the columns of all time', () => {
  it('count a session once, however many days it went on', () => {
    const now = new Date(2026, 11, 22, 12);
    const totals = {
      sessions: 1,
      with_problems: 1,
      active_ms: 1000,
      tokens: { input: 1, cache_write: 0, cache_read: 0, output: 0 },
    };
    const day = (date: string, last: number) => ({
      day: date,
      totals,
      last_sessions: last,
      last_with_problems: last,
    });
    const columns = columnsOf(
      'all',
      [day('2026-10-01', 0), day('2026-10-02', 0), day('2026-10-03', 1)],
      now
    );
    const sum = (key: 'sessions' | 'tokens' | 'withProblems') =>
      columns.reduce((all, column) => all + column[key], 0);
    expect([sum('sessions'), sum('withProblems'), sum('tokens')]).toEqual([1, 1, 3]);
  });
});

describe('two projects of one name', () => {
  const hintsOf = (...paths: Array<string | undefined>) => {
    const hints = projectHints(paths.map((path, index) => ({ id: `${index}`, name: 'api', path })));
    return paths.map((_, index) => hints.get(`${index}`));
  };

  it('have the folder above as a hint when it tells them apart', () => {
    expect(hintsOf('~/work/api', '~/copies/api')).toEqual(['work', 'copies']);
    expect(hintsOf('C:\\work\\api', 'C:\\old\\api')).toEqual(['work', 'old']);
    expect(hintsOf('~/a/src/api', '~/b/src/api', '~/work/api')).toEqual([
      undefined,
      undefined,
      'work',
    ]);
  });

  it('have no hint when a folder is not known, and neither has a name of its own', () => {
    expect(hintsOf('~/work/api', undefined)).toEqual([undefined, undefined]);
    expect(hintsOf('~/work/api')).toEqual([undefined]);
  });
});

it('says how long ago in a few letters', () => {
  const now = new Date('2026-12-15T12:00:00Z');
  const ages = ['2026-12-15T11:59:40Z', '2026-12-15T11:36:00Z', '2026-12-15T09:00:00Z'];
  expect(ages.map((time) => shortAge(time, now))).toEqual(['now', '24m', '3h']);
  expect(shortAge('2026-12-10T11:00:00Z', now)).toBe('5d');
});
