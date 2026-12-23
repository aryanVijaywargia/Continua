import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { AgentHealth } from './AgentHealth';

const healthOf = (versions: number) => ({
  agent: 'claude_code' as const,
  records: 10,
  known_records: 10,
  files_read: 2,
  files_failed: 0,
  skipped_lines: 0,
  unknown: [],
  versions: Array.from({ length: versions }, (_, i) => ({
    version: `2.1.${i}`,
    checked: i === 0,
    session_count: 1,
  })),
});

it('folds a long list of versions, and says how many are not checked', () => {
  render(<AgentHealth health={healthOf(30)} />);
  expect(screen.getByText('30 versions, 29 not checked yet')).toBeVisible();
  expect(screen.getByText('2.1.7')).not.toBeVisible();
  expect(screen.getByText(/Sessions of 29 versions are marked/)).toBeVisible();
});

it('shows a short list as it is', () => {
  render(<AgentHealth health={healthOf(2)} />);
  expect(screen.getByText('2.1.1')).toBeVisible();
  expect(screen.getByText(/Sessions of version 2.1.1 are marked/)).toBeVisible();
  render(<AgentHealth health={healthOf(4)} />);
  expect(screen.getByText(/Sessions of versions 2.1.1, 2.1.2, and 2.1.3 are marked/)).toBeVisible();
});
