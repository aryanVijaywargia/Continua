import { describe, expect, it } from 'vitest';
import type { CodingSkillAdvice, CodingSkillFact } from '../../../api/coding';
import { countOf, requestFor, tasksOf } from './skillWords';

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
    expect(countOf(tasks)).toBe(5);
  });

  it('asks the agent for all skills with one fault at once', () => {
    const text = requestFor('no_description', [
      skill('one', 'no_description'),
      skill('two', 'no_description'),
    ]);
    expect(text).toContain('- one (~/.claude/skills/one/SKILL.md)\n- two (');
    expect(text).toContain('Show me the sentences before you save them.');
  });

  it('never deletes a skill', () => {
    for (const kind of ['test_hurts', 'test_not_needed'] as const) {
      expect(requestFor(kind, [skill('worse', kind)])).toContain('where I can get it back');
    }
  });
});
