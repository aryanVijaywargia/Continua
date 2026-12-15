import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it } from 'vitest';
import { DateTime } from './DateTime';
import { PageHeader, PageHeaderStats } from './PageHeader';
import { SpanKindTag } from './SpanKindTag';
import { StatusPill } from './StatusPill';

describe('StatusPill', () => {
  it.each([
    ['COMPLETED', 'Completed'],
    ['failed', 'Failed'],
    ['STARTED', 'Running'],
    ['WAITING', 'Waiting'],
    ['CANCELLED', 'Cancelled'],
  ])('labels %s as %s', (status, label) => {
    render(<StatusPill status={status} />);
    expect(screen.getByText(label)).toHaveAttribute('data-status', status.toUpperCase());
  });

  it('accepts a label override and keeps unknown statuses readable', () => {
    render(
      <>
        <StatusPill status="COMPLETED" label="OK" />
        <StatusPill status="PAUSED" />
      </>
    );
    expect(screen.getByText('OK')).toHaveAttribute('data-status', 'COMPLETED');
    expect(screen.getByText('PAUSED')).toBeInTheDocument();
  });
});

describe('SpanKindTag', () => {
  it.each([
    ['LLM', 'LLM'],
    ['tool', 'TOOL'],
    ['retrieval', 'RETR'],
    ['GENERATION', 'GEN'],
    ['EVALUATOR', 'EVAL'],
    ['GUARDRAIL', 'GUARD'],
    ['STATE', 'STATE'],
    ['CUSTOM', 'CUSTOM'],
  ])('shows %s as %s', (kind, label) => {
    render(<SpanKindTag kind={kind} />);
    expect(screen.getByText(label)).toBeInTheDocument();
  });
});

describe('DateTime', () => {
  it('shows local time with the UTC ISO value as the tooltip', () => {
    render(<DateTime value="2026-12-10T10:45:22.459Z" />);
    const time = screen.getByText((_, element) => element?.tagName === 'TIME');
    expect(time).toHaveAttribute('dateTime', '2026-12-10T10:45:22.459Z');
    expect(time).toHaveAttribute('title', '2026-12-10T10:45:22.459Z');
    expect(time.textContent).not.toContain('T10:45');
  });

  it('shows a dash for a missing value', () => {
    render(<DateTime value={undefined} />);
    expect(screen.getByText('—')).toBeInTheDocument();
  });
});

describe('PageHeader', () => {
  it('renders breadcrumbs with actions, the title row, and stats', () => {
    render(
      <MemoryRouter>
        <PageHeader
          actions={<button type="button">Export</button>}
          breadcrumbs={[{ label: 'Traces', to: '/traces' }, { label: 'tr_01', mono: true }]}
          description="Today 14:02:11"
          status={<StatusPill boxed status="FAILED" />}
          title="support_agent.run"
        >
          <PageHeaderStats items={[{ label: 'Duration', value: '14.21s' }]} />
        </PageHeader>
      </MemoryRouter>
    );

    const breadcrumb = screen.getByRole('navigation', { name: 'Breadcrumb' });
    expect(screen.getByRole('link', { name: 'Traces' })).toHaveAttribute('href', '/traces');
    expect(breadcrumb).toHaveTextContent('tr_01');
    expect(screen.getByText('tr_01')).toHaveAttribute('aria-current', 'page');
    expect(screen.getByRole('heading', { level: 1, name: 'support_agent.run' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Export' })).toBeInTheDocument();
    expect(screen.getByText('Duration').nextSibling).toHaveTextContent('14.21s');
  });
});
