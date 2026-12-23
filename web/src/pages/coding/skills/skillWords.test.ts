import { describe, expect, it } from 'vitest';
import type { CodingSkillAdvice, CodingSkillFact } from '../../../api/coding';
import { skillsOf, requestFor, tasksOf } from './skillWords';
import { repairKindOf } from '../work/repairs';

const skill = (
  name: string,
  kind: CodingSkillFact['kind'],
  group: CodingSkillAdvice['group'] = 'fix',
  says = ''
): CodingSkillAdvice => ({
  name,
  group,
  facts: [{ kind, agent: 'claude_code', says }],
  files: [`~/.claude/skills/${name}/SKILL.md`],
  seen: [],
  tests: [],
  can_test: true,
  clean_up: false,
});

describe('what to do with the skills', () => {
  it('has a fault of many skills once, before what needs one repair', () => {
    const tasks = tasksOf([
      skill('notes', 'command_fails', 'fix', 'It says to run `npm run notes`. That failed.'),
      skill('one', 'no_description'),
      skill('two', 'no_description'),
      skill('old', 'unused', 'try_without'),
      skill('worse', 'test_hurts', 'try_without'),
      skill('good', 'in_use', 'fine'),
    ]);
    expect(tasks.map(({ part, title, why }) => [part, title ?? why])).toEqual([
      ['repair', '2 skills have no description'],
      ['repair', 'It says to run `npm run notes`, which failed.'],
      ['can_go', 'It does harm. In a test, the results were worse with it.'],
      ['can_go', 'No session used it.'],
    ]);
    expect(skillsOf(tasks)).toHaveLength(5);
  });

  it('asks the agent for all skills with one fault at once', () => {
    const text = requestFor('no_description', [
      skill('one', 'no_description'),
      skill('two', 'no_description'),
    ]);
    expect(text).toContain('- one (~/.claude/skills/one/SKILL.md)\n- two (');
    expect(text).toContain('Show me the sentences before you save them.');
  });

  it('calls the file of a slash command a command', () => {
    const command = (name: string) => ({
      ...skill(name, 'no_description'),
      files: [`~/shop/.claude/commands/${name}.md`],
    });
    const both = [command('plan'), command('ship')];
    expect(tasksOf(both)[0].title).toBe('2 commands have no description');
    expect(requestFor('no_description', both)).toContain(
      'This is about 2 commands of mine:\n- plan'
    );
    expect(requestFor('no_description', [command('plan')])).toMatch(
      /^This is about my command plan \(~\/shop\/\.claude\/commands\/plan\.md\)\. /
    );
    const inFolder = { ...skill('one', 'no_description'), files: ['~/commands/a/SKILL.md'] };
    expect(tasksOf([inFolder, inFolder])[0].title).toBe('2 skills have no description');
    const mixed = [...both, skill('one', 'no_description')];
    expect(tasksOf(mixed)[0].title).toBe('3 skills and commands have no description');
  });

  it('does not say that a description behind a comment is missing', () => {
    const says =
      'It has a description, but a comment stands before it. So the agent sees only that.';
    const hidden = (name: string) => skill(name, 'no_description', 'fix', says);
    const tasks = tasksOf([hidden('a'), hidden('b'), skill('c', 'no_description')]);
    expect(tasks.map(({ title, why }) => [title, why])).toEqual([
      ['Your agent can’t see the description of 2 skills', 'A comment stands before it.'],
      [undefined, 'It has no description, so your agent can’t tell when to use it.'],
    ]);
    // The agent can repair both here.
    expect(tasks.map(({ kind }) => repairKindOf(kind))).toEqual(Array(2).fill('no_description'));
    expect(tasks[0].request).toContain('move that up');
    expect(tasks[0].request).not.toContain(says);
    expect(tasksOf([hidden('a')])[0].why).toBe(
      'A comment stands before its description, so your agent does not see it.'
    );
  });

  it('asks for the repair of all faults of a skill', () => {
    const one = skill('notes', 'gone', 'fix', 'It names `lint`.');
    const text = requestFor('gone', [
      {
        ...one,
        facts: [
          ...one.facts,
          { kind: 'gone', agent: 'claude_code', says: 'It names `b.sh`.' },
          { kind: 'command_fails', agent: 'claude_code', says: 'It says to run `make x`.' },
          { kind: 'test_hurts', agent: 'claude_code', says: 'Worse.' },
        ],
      },
    ]);
    expect(text).toContain('It names `lint`. It names `b.sh`. It says to run `make x`. Find out');
    expect(text).toContain('run the command to check it');
    expect(text).not.toContain('Worse');
  });

  it('never deletes a skill', () => {
    for (const kind of ['test_hurts', 'test_not_needed'] as const) {
      expect(requestFor(kind, [skill('worse', kind)])).toContain('where I can get it back');
    }
  });
});
