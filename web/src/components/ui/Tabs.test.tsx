import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it } from 'vitest';
import { TabPanel, Tabs } from './Tabs';

type Section = 'execution' | 'events' | 'metrics';

function SectionTabs() {
  const [value, setValue] = useState<Section>('execution');
  return (
    <>
      <Tabs
        idPrefix="test"
        label="Trace sections"
        tabs={[
          { id: 'execution', label: 'Execution' },
          { id: 'events', label: 'Events', count: 42 },
          { id: 'metrics', label: 'Metrics' },
        ]}
        value={value}
        onChange={setValue}
      />
      <TabPanel id={value} idPrefix="test">
        {value} panel
      </TabPanel>
    </>
  );
}

describe('Tabs', () => {
  it('exposes a tablist with one selected, focusable tab and a labelled panel', () => {
    render(<SectionTabs />);

    expect(screen.getByRole('tablist', { name: 'Trace sections' })).toBeInTheDocument();
    const execution = screen.getByRole('tab', { name: 'Execution' });
    expect(execution).toHaveAttribute('aria-selected', 'true');
    expect(execution).toHaveAttribute('tabindex', '0');
    expect(screen.getByRole('tab', { name: 'Events 42' })).toHaveAttribute('tabindex', '-1');
    expect(screen.getByRole('tabpanel', { name: 'Execution' })).toHaveTextContent(
      'execution panel'
    );
  });

  it('keeps the first tab reachable when the value matches no tab', () => {
    render(
      <Tabs
        idPrefix="test"
        label="Trace sections"
        tabs={[
          { id: 'execution', label: 'Execution' },
          { id: 'events', label: 'Events' },
        ]}
        value="engine"
        onChange={() => {}}
      />
    );

    expect(screen.getByRole('tab', { name: 'Execution' })).toHaveAttribute('tabindex', '0');
    expect(screen.getByRole('tab', { name: 'Events' })).toHaveAttribute('tabindex', '-1');
  });

  it('moves selection and focus with arrow, Home, and End keys', async () => {
    const user = userEvent.setup();
    render(<SectionTabs />);

    await user.click(screen.getByRole('tab', { name: 'Execution' }));
    await user.keyboard('{ArrowRight}');
    expect(screen.getByRole('tab', { name: 'Events 42' })).toHaveFocus();
    expect(screen.getByRole('tab', { name: 'Events 42' })).toHaveAttribute('aria-selected', 'true');

    await user.keyboard('{End}');
    expect(screen.getByRole('tab', { name: 'Metrics' })).toHaveFocus();
    await user.keyboard('{ArrowRight}');
    expect(screen.getByRole('tab', { name: 'Execution' })).toHaveFocus();
    await user.keyboard('{ArrowLeft}');
    expect(screen.getByRole('tab', { name: 'Metrics' })).toHaveAttribute('aria-selected', 'true');
    await user.keyboard('{Home}');
    expect(screen.getByRole('tabpanel')).toHaveTextContent('execution panel');
  });
});
