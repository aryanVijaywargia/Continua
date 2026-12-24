import { describe, expect, it } from 'vitest';
import { filesAfter, filesNow, openPairs, type Choices } from './files';
import { SETUP_PROJECTS } from './sample';

const [quill, harbor, tidepool] = SETUP_PROJECTS;
const START: Choices = { places: {}, picks: {}, isCompared: false, dropsClaudeFile: false };

describe('one file for all agents', () => {
  it.each([quill, harbor, tidepool])('loses no rule of $name', (project) => {
    const { claude = '', shared = '' } = filesAfter(project, START);
    for (const { text } of project.rules) {
      expect((shared + claude).split(`- ${text}\n`)).toHaveLength(2);
    }
  });

  it('keeps what only one agent can follow below its own heading', () => {
    const { claude, shared } = filesAfter(quill, START);
    expect(claude).toBe(
      '@AGENTS.md\n\n## Only for Claude Code\n\n- Use the Explore subagent to search in more than three folders.\n'
    );
    expect(shared).toContain('## Only for Codex\n\n- Leave the sandbox');
  });

  it('waits for a decision about rules that contradict each other', () => {
    const compared = { ...START, isCompared: true };
    expect(openPairs(quill, compared).map(({ id }) => id)).toEqual(['deps', 'log']);
    const picked: Choices = { ...compared, picks: { deps: 'claude_code', log: 'codex' } };
    expect(openPairs(quill, picked)).toEqual([]);
    const { shared } = filesAfter(quill, picked);
    expect(shared).toContain('Ask before you add a dependency.');
    expect(shared).not.toContain('Add small dependencies');
  });

  it('removes CLAUDE.md only when nothing else is in it', () => {
    expect(filesAfter(harbor, { ...START, dropsClaudeFile: true }).claude).toBeUndefined();
    const places = { utc: 'claude_code' as const };
    expect(filesAfter(harbor, { ...START, dropsClaudeFile: true, places }).claude).toContain('UTC');
  });

  it('says what each file has now', () => {
    expect(filesNow(harbor).shared).toBeUndefined();
    expect(filesNow(tidepool).claude).toMatch(/^@AGENTS.md\n/);
  });
});
