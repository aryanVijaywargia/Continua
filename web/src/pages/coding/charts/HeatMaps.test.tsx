import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { expect, it } from 'vitest';
import { DayMap, HourMap, type HeatCell } from './HeatMaps';

const cell = (name: string, sessions: number): HeatCell => ({
  name,
  sessions,
  withProblems: 0,
  to: sessions > 0 ? `/${name}` : undefined,
});

it('is one stop of the Tab key, and the arrow keys go from day to day', async () => {
  const week = (number: number, busy: readonly number[]) => ({
    key: `${number}`,
    days: Array.from({ length: 7 }, (_, day) =>
      cell(`week ${number} day ${day}`, busy.includes(day) ? 1 : 0)
    ),
  });
  render(
    <MemoryRouter>
      <DayMap by="sessions" label="Sessions" weeks={[week(1, [0, 3]), week(2, []), week(3, [3])]} />
    </MemoryRouter>
  );
  const user = userEvent.setup();
  await user.tab();
  expect(screen.getByRole('link', { name: 'week 3 day 3' })).toHaveFocus();
  // Days without a session are nothing to stop at.
  await user.keyboard('{ArrowLeft}');
  expect(screen.getByRole('link', { name: 'week 1 day 3' })).toHaveFocus();
  await user.keyboard('{ArrowUp}{ArrowUp}');
  expect(screen.getByRole('link', { name: 'week 1 day 0' })).toHaveFocus();
  await user.tab();
  expect(document.body).toHaveFocus();
});

it('lists the hours with work for a screen reader', () => {
  const days = Array.from({ length: 7 }, (_, day) =>
    Array.from({ length: 24 }, (_, hour) => cell(`day ${day}, ${hour}:00`, day === hour ? 2 : 0))
  );
  render(<HourMap by="sessions" days={days} label="Hours" />);
  expect(screen.getAllByRole('listitem').map((item) => item.textContent)).toHaveLength(7);
});
