import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import { lettersOf } from '../projectLook';
import { linePaths, nameStep, scaleOf } from './scale';
import { StackedChart } from './StackedChart';
import { WeekLine } from './WeekLine';

describe('the scale of a chart', () => {
  it('ends on a round value that no column passes', () => {
    expect(scaleOf(17, 1)).toEqual({ top: 20, ticks: [0, 5, 10, 15, 20] });
    expect(scaleOf(9.4).top).toBe(10);
    expect(scaleOf(0.31).top).toBeCloseTo(0.4);
  });

  it('has no half sessions, and stands without any', () => {
    expect(scaleOf(1, 1).ticks).toEqual([0, 1, 2, 3, 4]);
    expect(scaleOf(9, 1).ticks.every(Number.isInteger)).toBe(true);
    expect(scaleOf(0)).toEqual({ top: 1, ticks: [0] });
  });

  it('has no line between two cents', () => {
    expect(scaleOf(0.003, 0.01).ticks).toEqual([0, 0.01, 0.02, 0.03, 0.04]);
    expect(scaleOf(0.1, 0.01).ticks.at(1)).toBeCloseTo(0.05);
    expect(scaleOf(1, 0.01).ticks.at(1)).toBeCloseTo(0.25);
  });

  it('draws one value without a number that is none', () => {
    expect(linePaths([3], 3, 100, 10).line).toBe('M0.0 0.0');
  });

  it('names every day of a week, and fewer of a month', () => {
    expect(nameStep(7)).toBe(1);
    expect(nameStep(30)).toBe(5);
  });
});

describe('a stacked chart', () => {
  const slots = ['Monday', 'Tuesday', 'Wednesday'].map((name) => ({
    key: name,
    name,
    label: name,
  }));
  const series = [
    { id: 'a', name: 'harbor-api', color: 'red', values: [1, 0, 2] },
    { id: 'b', name: 'harbor-web', color: 'blue', values: [2, 0, 1] },
    { id: 'c', name: 'never used', color: 'grey', values: [0, 0, 0] },
  ];
  const chart = (onPick = vi.fn()) => {
    render(
      <StackedChart
        label="Sessions"
        marks={[{ slot: 1, text: 'New: Opus 5.6' }]}
        onPick={onPick}
        series={series}
        slots={slots}
        least={1}
        write={String}
      />
    );
    return { onPick, user: userEvent.setup() };
  };

  it('says each total and what happened, and leaves out a series without a value', () => {
    chart();
    expect(screen.getByRole('button', { name: 'Monday: 3' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Tuesday: 0. New: Opus 5.6' })).toBeInTheDocument();
    expect(screen.queryByText('never used')).not.toBeInTheDocument();
  });

  it('is one stop for the Tab key, and the arrows go through the days', async () => {
    const { onPick, user } = chart();
    await user.tab();
    expect(screen.getByRole('button', { name: /^Wednesday/ })).toHaveFocus();
    await user.keyboard('{ArrowLeft}{Enter}');
    expect(onPick).not.toHaveBeenCalled();
    await user.keyboard('{ArrowLeft}{Enter}');
    expect(onPick).toHaveBeenCalledWith(0);
    await user.tab();
    expect(document.body).toHaveFocus();
  });
});

it('leaves out a week without a session in the line of the weeks', () => {
  render(
    <MemoryRouter>
      <WeekLine
        label="Weeks"
        points={[
          { key: '1', name: 'First', to: '/1' },
          { key: '2', name: 'Second', share: 0.5, to: '/2' },
          { key: '3', name: 'Third', share: 0.2, to: '/3' },
        ]}
      />
    </MemoryRouter>
  );
  expect(screen.getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual([
    '/2',
    '/3',
  ]);
  expect(screen.getByText('60%')).toBeInTheDocument();
});

it('makes two letters of any project name', () => {
  expect(['harbor-api', 'continua', 'x', '~', 'my_notes.2026'].map(lettersOf)).toEqual([
    'HA',
    'CO',
    'X',
    '?',
    'MN',
  ]);
});
