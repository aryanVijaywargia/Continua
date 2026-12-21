import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import {
  cancelEngineRun,
  signalEngineRun,
  type EngineRunStatus,
  type EngineRunSummary,
} from '../api/client';
import { STATUS_TONE } from '../components/statusTone';
import { EngineControlBar } from './EngineControlBar';

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client');
  return {
    ...actual,
    cancelEngineRun: vi.fn(),
    signalEngineRun: vi.fn(),
  };
});

const RUN_ID = '123e4567-e89b-12d3-a456-426614174100';

function renderEngineControlBar(status: EngineRunStatus) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        gcTime: Infinity,
        retry: false,
      },
    },
  });
  const engine: EngineRunSummary = {
    run_id: RUN_ID,
    instance_key: 'instance-quarantined',
    definition_name: 'demo',
    definition_version: 'v1',
    projection_state: 'up_to_date',
    status,
    created_at: '2026-03-14T10:00:00.000Z',
    updated_at: '2026-03-14T10:00:03.000Z',
    pending_work: {
      pending_activity_tasks: 0,
      pending_inbox_items: 0,
    },
    failure: {
      error_code: 'replay_mismatch',
      error_message: 'activity scheduling did not match recorded history',
      status: 'quarantined',
    },
    wait_state: {
      kind: 'replay_mismatch',
      detail: 'activity scheduling did not match recorded history',
    } as EngineRunSummary['wait_state'],
  };

  render(
    <QueryClientProvider client={queryClient}>
      <EngineControlBar engine={engine} traceId="trace-quarantined" />
    </QueryClientProvider>
  );
  return queryClient;
}

describe('EngineControlBar', () => {
  it('enables resume and exposes a status tone for quarantined runs', () => {
    renderEngineControlBar('QUARANTINED' as EngineRunStatus);

    expect(screen.getByRole('button', { name: 'Resume' })).toBeEnabled();
    expect(
      (STATUS_TONE as Record<string, { label: string }>).QUARANTINED
    ).toMatchObject({ label: 'Quarantined' });
  });

  it('invalidates every cached engine history page after a signal', async () => {
    const user = userEvent.setup();
    vi.mocked(signalEngineRun).mockResolvedValue({
      run_id: RUN_ID,
      instance_key: 'instance-quarantined',
      accepted: true,
      wake_applied: true,
    });
    const queryClient = renderEngineControlBar('WAITING');
    const historyPage = { events: [], has_more: false, expired: false };
    queryClient.setQueryData(['engineRunHistory', RUN_ID, null], historyPage);
    queryClient.setQueryData(['engineRunHistory', RUN_ID, 50], historyPage);

    await user.click(screen.getByRole('button', { name: 'Signal' }));
    await user.type(screen.getByLabelText('Signal name'), 'go');
    await user.click(screen.getByRole('button', { name: 'Send signal' }));

    await waitFor(() => expect(screen.getByText('Signal accepted')).toBeInTheDocument());
    expect(queryClient.getQueryState(['engineRunHistory', RUN_ID, null])?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(['engineRunHistory', RUN_ID, 50])?.isInvalidated).toBe(true);
  });

  it('gives the focus back to the button of a dialog that closes on Escape', async () => {
    const user = userEvent.setup();
    renderEngineControlBar('WAITING');

    await user.click(screen.getByRole('button', { name: 'Signal' }));
    expect(screen.getByRole('dialog', { name: 'Send signal' })).toBeInTheDocument();
    expect(screen.getByLabelText('Signal name')).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Signal' })).toHaveFocus();

    await user.click(screen.getByRole('button', { name: 'Terminate' }));
    expect(screen.getByRole('dialog', { name: 'Terminate run' })).toHaveAccessibleDescription(
      'Confirm before forcefully terminating this engine run.'
    );
    expect(screen.getByRole('button', { name: 'Close' })).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Terminate' })).toHaveFocus();
  });

  it('keeps the dialog open while the request runs, then gives the focus to the actions', async () => {
    const user = userEvent.setup();
    let answer!: (response: Awaited<ReturnType<typeof cancelEngineRun>>) => void;
    vi.mocked(cancelEngineRun).mockReturnValue(new Promise((resolve) => (answer = resolve)));
    renderEngineControlBar('WAITING');

    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await user.click(screen.getByRole('button', { name: 'Confirm cancel' }));
    await user.keyboard('{Escape}');
    expect(screen.getByRole('dialog', { name: 'Cancel run' })).toBeInTheDocument();

    answer({
      run_id: RUN_ID,
      instance_key: 'instance-quarantined',
      accepted: true,
      wake_applied: true,
    });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(screen.getByRole('group', { name: 'Engine run actions' })).toHaveFocus();
  });
});
