import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import { BuiltInTools } from './ToolTables';

const row = (name: string) => screen.getByText(name).closest('tr');

it('counts failures only among the calls whose result is known', () => {
  render(
    <MemoryRouter>
      <BuiltInTools
        tools={[
          {
            name: 'Read',
            agents: ['claude_code', 'cursor'],
            calls: 8,
            failed: 1,
            without_result: 4,
          },
          { name: 'ApplyPatch', agents: ['cursor'], calls: 3, failed: 0, without_result: 3 },
        ]}
      />
    </MemoryRouter>
  );
  expect(row('Read')).toHaveTextContent('25%');
  expect(row('ApplyPatch')).toHaveTextContent('Not known');
  expect(row('ApplyPatch')).not.toHaveTextContent('0%');
});
