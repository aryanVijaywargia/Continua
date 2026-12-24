import { describe, expect, it } from 'vitest';
import type { CodingSkillAdvice, CodingSkillUse } from '../../../api/coding';
import {
  faultRows,
  moveRows,
  startCost,
  testRows,
  unusedRows,
  usedRows,
  withUses,
} from './skillNumbers';
import type { SkillResult } from './testWords';

const repository = (name: string) => ({ id: name, name, path: `~/projects/${name}` });

const skill = (name: string, more: Partial<CodingSkillAdvice> = {}): CodingSkillAdvice => ({
  name,
  group: 'fine',
  facts: [{ kind: 'in_use', agent: 'claude_code', says: 'Sessions use it.' }],
  files: [`~/.claude/skills/${name}/SKILL.md`],
  clean_up: false,
  can_test: true,
  tests: [],
  seen: [],
  origin: { kind: 'user' },
  ...more,
});

const use = (name: string, by: Partial<CodingSkillUse> = {}): CodingSkillUse => {
  const { by_agent = 0, by_user = 0 } = by;
  return {
    agent: 'claude_code',
    name,
    sessions: 20,
    opened_sessions: by_agent + by_user,
    by_agent,
    by_user,
    models: [],
    used_in: [],
    uses_over_time: [],
    ...by,
  };
};

const NO_DESCRIPTION = {
  group: 'fix',
  facts: [{ kind: 'no_description', agent: 'claude_code', says: 'It has no description.' }],
} as const satisfies Partial<CodingSkillAdvice>;

describe('usedRows', () => {
  it('has the most used first, and tells what only the user started', () => {
    const skills = withUses(
      [
        skill('asked'),
        skill('both'),
        skill('command', { files: ['~/.claude/commands/command.md'] }),
        skill('idle'),
      ],
      [
        use('asked', { by_user: 3 }),
        // The same session can have a use by the agent and one by the user.
        use('both', { by_agent: 4, by_user: 3, opened_sessions: 5 }),
        use('command', { by_user: 1 }),
        use('idle'),
      ]
    );
    expect(
      usedRows(skills).map(({ isAsked, name, onlyByUser, opened }) => [
        name,
        opened,
        onlyByUser,
        isAsked,
      ])
    ).toEqual([
      ['both', 5, 1, false],
      ['asked', 3, 3, true],
      // Nobody but the user can start a command.
      ['command', 1, 1, false],
    ]);
    // For some uses, nothing says who it was.
    const [row] = usedRows(
      withUses([skill('old')], [use('old', { opened_sessions: 6, by_user: 2 })])
    );
    expect(row).toMatchObject({ onlyByUser: 2, unknown: 4 });
  });
});

describe('unusedRows', () => {
  it('has what can go first, then what costs most, and counts what nobody knows', () => {
    const skills = withUses(
      [
        skill('used', { start_tokens: 500 }),
        skill('small', { start_tokens: 20 }),
        skill('large', { start_tokens: 200 }),
        skill('kit:one', { origin: { kind: 'plugin', plugin: 'kit' } }),
        skill('gone', {
          group: 'try_without',
          clean_up: true,
          start_tokens: 10,
          facts: [{ kind: 'unused', agent: 'claude_code', says: 'No session used it.' }],
        }),
      ],
      [use('used', { by_agent: 1 }), use('gone')]
    );
    const { all, rows, unknown } = unusedRows(skills);
    expect({ all, unknown }).toEqual({ all: 4, unknown: 1 });
    expect(rows.map(({ canGo, had, name, tokens }) => [name, canGo, had, tokens])).toEqual([
      ['gone', true, 20, 10],
      ['large', false, 0, 200],
      ['small', false, 0, 20],
    ]);
  });
});

describe('what a hook or a subagent can load', () => {
  it('is not called unused, because no session shows such a use', () => {
    const skills = withUses(
      [
        skill('loaded', { hidden_use: true, start_tokens: 90 }),
        skill('idle', { start_tokens: 10 }),
      ],
      []
    );
    expect(unusedRows(skills)).toMatchObject({ all: 1, hidden: 1, rows: [{ name: 'idle' }] });
    expect(startCost(skills, false)).toMatchObject({ all: 100, unused: 10 });
  });
});

describe('startCost', () => {
  it('is that of one agent, because none loads the skills of another one', () => {
    const inCodex = (name: string, start_tokens: number) =>
      skill(name, {
        start_tokens,
        facts: [{ kind: 'in_use', agent: 'codex', says: 'Sessions use it.' }],
      });
    const skills = withUses(
      [skill('one', { start_tokens: 100 }), inCodex('two', 70), inCodex('three', 60)],
      []
    );
    expect(startCost(skills, false)).toEqual({ agent: 'codex', all: 130, unused: 130 });
  });

  it('has the skills of a project only when it is the chosen one', () => {
    const skills = withUses(
      [
        skill('used', { start_tokens: 100 }),
        skill('idle', { start_tokens: 60 }),
        skill('there', {
          start_tokens: 40,
          origin: { kind: 'project', repository: repository('shop') },
        }),
        skill('kit:one', { origin: { kind: 'plugin', plugin: 'kit' } }),
      ],
      [use('used', { by_agent: 1 })]
    );
    expect(startCost(skills, false)).toEqual({ all: 160, unused: 60 });
    expect(startCost(skills, true)).toEqual({ all: 200, unused: 100 });
  });
});

describe('faultRows', () => {
  it('names each skill with its fault, the most used first', () => {
    const skills = withUses(
      [
        skill('one', { ...NO_DESCRIPTION, facts: [...NO_DESCRIPTION.facts] }),
        skill('two', {
          group: 'fix',
          facts: [{ kind: 'gone', agent: 'claude_code', says: 'It points to `x`.' }],
        }),
        skill('three'),
      ],
      [use('two', { by_agent: 2 }), use('three', { by_agent: 9 })]
    );
    expect(faultRows(skills)).toEqual([
      { name: 'two', fault: 'Names a missing file' },
      { name: 'one', fault: 'No description' },
    ]);
  });
});

describe('moveRows', () => {
  it('names the user’s own skills that only one project used, and that project', () => {
    const [shop, api] = [repository('shop'), repository('api')];
    const skills = withUses(
      [
        skill('both'),
        skill('one'),
        skill('chat'),
        skill('try'),
        skill('rare'),
        skill('there', { origin: { kind: 'project', repository: api } }),
      ],
      [
        use('both', {
          by_agent: 9,
          used_in: [
            { repository: shop, opened_sessions: 6 },
            { repository: api, opened_sessions: 3 },
          ],
        }),
        // Two agents, but the same project.
        use('one', { by_agent: 2, used_in: [{ repository: api, opened_sessions: 2 }] }),
        use('one', {
          agent: 'codex',
          by_agent: 1,
          used_in: [{ repository: api, opened_sessions: 1 }],
        }),
        // A chat and a folder for a test are no place for a skill.
        use('chat', {
          by_agent: 4,
          used_in: [{ repository: repository('none'), opened_sessions: 4 }],
        }),
        use('try', {
          by_agent: 4,
          used_in: [{ repository: { ...repository('tmp'), temporary: true }, opened_sessions: 4 }],
        }),
        // One session is too few to say that no other project needs it.
        use('rare', { by_agent: 1, used_in: [{ repository: api, opened_sessions: 1 }] }),
        use('there', { by_agent: 5, used_in: [{ repository: api, opened_sessions: 5 }] }),
      ]
    );
    expect(moveRows(skills)).toEqual([{ name: 'one', opened: 3, repository: api }]);
  });
});

describe('testRows', () => {
  const small = (right: number, held: number, broke: number) =>
    ({
      skill_changed: false,
      verdict: {
        word: 'helps',
        advice: 'keep',
        tasks: Array.from({ length: 8 }),
        small: { right, held, broke, rescued: held, unopened: 0 },
      },
    }) as unknown as SkillResult;

  it('compares the tasks with and without the skill, the largest difference first', () => {
    const results: Record<string, SkillResult[]> = {
      same: [small(6, 0, 0)],
      better: [small(4, 3, 0)],
      worse: [small(8, 0, 2)],
      old: [{ ...small(2, 6, 0), skill_changed: true }],
    };
    const rows = testRows(
      Object.keys(results).map((name) => skill(name)),
      (name) => ({ tests: [], results: results[name] })
    );
    expect(rows).toEqual([
      { name: 'better', without: 0.5, with: 0.875, word: '+3 of 8' },
      { name: 'worse', without: 1, with: 0.75, word: '−2 of 8' },
      { name: 'same', without: 0.75, with: 0.75, word: 'Same' },
    ]);
  });
});
