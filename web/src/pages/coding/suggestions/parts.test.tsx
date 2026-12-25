import { render } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { Agents } from '../listCells';
import { Change } from './parts';

type Into = Parameters<typeof Change>[0]['into'];

const boxOf = (into?: Into) =>
  render(<Change file="CLAUDE.md" into={into} text="Run it." />).container;

describe('a line for a file', () => {
  const file = '~/shop/CLAUDE.md';

  it('says which file Continua writes, and if it makes it', () => {
    expect(boxOf({ file })).toHaveTextContent(
      /^Continua writes into this file: ~\/shop\/CLAUDE\.md\+Run it\.$/
    );
    expect(boxOf({ file, file_is_new: true })).toHaveTextContent(
      /^Continua makes this new file: ~\/shop\/CLAUDE\.md\+Run it\.$/
    );
    expect(boxOf()).toHaveTextContent(/^CLAUDE\.md\+Run it\.$/);
  });

  it('says who gets the line only after a merge', () => {
    expect(boxOf({ file, checkout: { branch: 'main', has_worktrees: true } })).toHaveTextContent(
      'This folder is on the branch main, so other worktrees get the line only after you commit and merge it.'
    );
    expect(boxOf({ file, checkout: { branch: 'fix/x', has_worktrees: false } })).toHaveTextContent(
      'This folder is on the branch fix/x, so other branches get the line only after you commit and merge it.'
    );
    expect(boxOf({ file, checkout: { has_worktrees: true } })).toHaveTextContent(
      'No branch is open in this folder, so other worktrees get the line only'
    );
  });
});

it('names two agents in a row of a table, and counts the others', () => {
  const { container, rerender } = render(<Agents agents={['codex', 'claude_code']} />);
  expect(container).toHaveTextContent(/^Claude Code, Codex$/);
  rerender(<Agents agents={['codex', 'gemini_cli', 'claude_code']} />);
  expect(container).toHaveTextContent(/^Claude Code, Codex \+1$/);
  expect(container.firstElementChild).toHaveAttribute('title', 'Claude Code, Codex, Gemini CLI');
});
