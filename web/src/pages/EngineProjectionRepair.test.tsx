import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router-dom';
import { clearApiKey, setApiKey } from '../api/client';
import { ThemeProvider } from '../hooks/ThemeProvider';
import {
  createDeferredResponse,
  jsonResponse,
  readRequestUrl,
  type RequestInput,
} from './testUtils';
import { EngineProjectionRepair } from './EngineProjectionRepair';

let fetchMock: ReturnType<typeof vi.fn>;

const RESULT_ROWS = [
  {
    run_id: 'run-repair-1',
    trace_id: 'trace-repair-1',
    projection_state: 'summary_only',
    action: 'would_repair',
    reason: 'repair_requested',
  },
  {
    run_id: 'run-repair-2',
    trace_id: 'trace-repair-2',
    projection_state: 'summary_only',
    action: 'would_repair',
    reason: 'no_events_to_project',
  },
];

function backfillResponse({
  dryRun = true,
  eligibleCount = 2,
  results = RESULT_ROWS,
}: {
  dryRun?: boolean;
  eligibleCount?: number;
  results?: typeof RESULT_ROWS;
} = {}) {
  return {
    dry_run: dryRun,
    limit: 50,
    eligible_count: eligibleCount,
    repair_requested_count: dryRun ? 0 : eligibleCount,
    skipped_count: 0,
    results,
  };
}

function renderRepair(projectId?: string) {
  return render(
    <ThemeProvider>
      <MemoryRouter>
        <EngineProjectionRepair projectId={projectId} />
      </MemoryRouter>
    </ThemeProvider>
  );
}

function backfillCalls(): Array<[RequestInput, RequestInit]> {
  return fetchMock.mock.calls.filter(([input, init]) => {
    const url = new URL(readRequestUrl(input as RequestInput), 'http://localhost');
    return (
      url.pathname === '/v1/engine/projections/backfill' &&
      (init as RequestInit | undefined)?.method === 'POST'
    );
  }) as Array<[RequestInput, RequestInit]>;
}

function requestBody(call: [RequestInput, RequestInit]) {
  return JSON.parse(call[1].body as string) as Record<string, unknown>;
}

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
  setApiKey('test-key');
});

afterEach(() => {
  clearApiKey();
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('EngineProjectionRepair', () => {
  it('renders the section with the summary_only default and helper copy', () => {
    renderRepair();

    const section = screen.getByRole('region', { name: 'Projection repair' });
    expect(section).toHaveAttribute('id', 'projection-repair');
    expect(screen.getByLabelText(/^Projection state/)).toHaveValue('summary_only');
    expect(
      screen.getByText(
        /Default repair target is summary_only; the other states return zero eligible rows\./
      )
    ).toBeInTheDocument();
    expect(screen.getByText(/Times entered are converted to UTC before submission\./)).toBeInTheDocument();
    expect(
      screen.getByText('Run a dry run to preview eligible projection repairs.')
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Repair/ })).not.toBeInTheDocument();
  });

  it('posts an exact dry-run body then an exact apply body through the confirmation modal', async () => {
    const user = userEvent.setup();
    fetchMock
      .mockResolvedValueOnce(jsonResponse(backfillResponse()))
      .mockResolvedValueOnce(
        jsonResponse(backfillResponse({ dryRun: false }))
      );
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    expect(await screen.findByText('run-repair-1')).toBeInTheDocument();
    expect(backfillCalls()).toHaveLength(1);
    expect(requestBody(backfillCalls()[0])).toEqual({
      dry_run: true,
      limit: 50,
      engine_projection_state: 'summary_only',
    });

    expect(
      screen.getByText('The dry run completed successfully. It found 2 repair targets.')
    ).toBeInTheDocument();
    const applyButton = screen.getByRole('button', { name: 'Repair 2 projections' });
    expect(applyButton).toBeEnabled();
    await user.click(applyButton);

    const dialog = screen.getByRole('dialog', { name: 'Repair projections' });
    expect(
      within(dialog).getByText(/^Last dry run found 2 eligible runs\./)
    ).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: 'Repair 2 projections' }));

    await waitFor(() => expect(backfillCalls()).toHaveLength(2));
    expect(requestBody(backfillCalls()[1])).toEqual({
      dry_run: false,
      limit: 50,
      engine_projection_state: 'summary_only',
    });
  });

  it('renders a successful empty result when zero runs are eligible', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(
      jsonResponse(backfillResponse({ eligibleCount: 0, results: [] }))
    );
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    expect(
      await screen.findByText('The dry run completed successfully. It found no repair targets.')
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Repair projections' })).toBeDisabled();
    expect(screen.getByText('No eligible runs to repair.')).toBeInTheDocument();
    expect(screen.queryByText('Backend failure')).not.toBeInTheDocument();
  });

  it('converts older_than local input to a UTC ISO-8601 string', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(
      jsonResponse(backfillResponse({ eligibleCount: 0, results: [] }))
    );
    renderRepair();
    const localValue = '2026-03-14T10:00';

    fireEvent.change(screen.getByLabelText(/^Older than/), {
      target: { value: localValue },
    });
    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    await waitFor(() => expect(backfillCalls()).toHaveLength(1));
    expect(requestBody(backfillCalls()[0]).older_than).toBe(
      new Date(localValue).toISOString()
    );
  });

  it('blocks submission client-side when limit exceeds 100', async () => {
    const user = userEvent.setup();
    renderRepair();
    const limit = screen.getByLabelText(/^Limit/);

    await user.clear(limit);
    await user.type(limit, '150');

    expect(screen.getByText('Limit must be 100 or less.')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Run dry run' }));
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('clears results and disables apply when a filter changes after a dry run', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(jsonResponse(backfillResponse()));
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));
    expect(await screen.findByText('run-repair-1')).toBeInTheDocument();

    await user.type(screen.getByLabelText(/^Instance key/), 'instance-filter');

    expect(screen.queryByText('run-repair-1')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Run dry run' })).toBeEnabled();
    expect(screen.getByRole('button', { name: 'Repair projections' })).toBeDisabled();
    expect(screen.getByText('Run a fresh dry run to repair.')).toBeInTheDocument();
  });

  it('prevents double submission and locks the form during the dry run and the repair', async () => {
    const user = userEvent.setup();
    const dryRunDeferred = createDeferredResponse();
    const applyDeferred = createDeferredResponse();
    fetchMock
      .mockImplementationOnce(() => dryRunDeferred.promise)
      .mockImplementationOnce(() => applyDeferred.promise);
    renderRepair();

    const dryRunButton = screen.getByRole('button', { name: 'Run dry run' });
    await user.click(dryRunButton);
    await user.click(dryRunButton);

    expect(backfillCalls()).toHaveLength(1);
    expect(screen.getByRole('button', { name: 'Running…' })).toBeDisabled();
    expect(screen.getByLabelText(/^Instance key/)).toBeDisabled();

    await act(async () => {
      dryRunDeferred.resolve(jsonResponse(backfillResponse()));
    });
    expect(await screen.findByText('run-repair-1')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Repair 2 projections' }));
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', { name: 'Repair 2 projections' })
    );

    expect(screen.getByLabelText(/^Instance key/)).toBeDisabled();
    expect(screen.getByLabelText(/^Definition name/)).toBeDisabled();
    expect(screen.getByLabelText(/^Projection state/)).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Run dry run again' })).toBeDisabled();
    const applyingButtons = screen.getAllByRole('button', { name: 'Repairing…' });
    expect(applyingButtons).toHaveLength(2);
    applyingButtons.forEach((button) => expect(button).toBeDisabled());

    await act(async () => {
      applyDeferred.resolve(
        jsonResponse(backfillResponse({ dryRun: false }))
      );
    });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(backfillCalls().filter((call) => requestBody(call).dry_run === false)).toHaveLength(1);
    expect(
      screen.getByText('The repair completed. It requested repair for 2 runs.')
    ).toBeInTheDocument();
  });

  it('maps backend 400 failures to a correction error without retrying or clearing form values', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ code: 'invalid_request', message: 'Choose a supported filter.' }, 400)
    );
    renderRepair();
    const instanceKey = screen.getByLabelText(/^Instance key/);
    const definitionName = screen.getByLabelText(/^Definition name/);

    await user.type(instanceKey, 'instance-400');
    await user.type(definitionName, 'definition-400');
    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    expect(await screen.findByText('Request needs correction')).toBeInTheDocument();
    expect(screen.getByText(/Choose a supported filter\./)).toBeInTheDocument();
    expect(instanceKey).toHaveValue('instance-400');
    expect(definitionName).toHaveValue('definition-400');
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('maps backend 401 failures to the authentication banner', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ code: 'invalid_api_key', message: 'Invalid API key' }, 401)
    );
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Authentication required');
    expect(alert).toHaveTextContent('Invalid API key');
  });

  it('maps backend 404 failures to the engine-disabled state', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ code: 'not_found', message: 'Not found' }, 404)
    );
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    expect(await screen.findByText('Engine API disabled')).toBeInTheDocument();
    expect(
      screen.getByText(/The projection repair endpoint is not available on this server\./)
    ).toBeInTheDocument();
  });

  it('maps backend 500 failures to the backend-failure state', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ code: 'internal', message: 'Database unavailable' }, 500)
    );
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    expect(await screen.findByText('Backend failure')).toBeInTheDocument();
  });

  it('links result rows to project-scoped trace URLs', async () => {
    const user = userEvent.setup();
    const projectId = '123e4567-e89b-12d3-a456-426614174999';
    fetchMock.mockResolvedValueOnce(
      jsonResponse({
        ...backfillResponse({ eligibleCount: 1, results: [RESULT_ROWS[0]] }),
        results: [
          {
            ...RESULT_ROWS[0],
            run_id: 'run-x',
            trace_id: 'trace-x',
          },
        ],
      })
    );
    renderRepair(projectId);

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    expect(await screen.findByRole('link', { name: 'trace-x' })).toHaveAttribute(
      'href',
      `/traces/trace-x?project_id=${projectId}`
    );
  });

  it('shows the result counts and the action for each run', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(jsonResponse(backfillResponse()));
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));

    const targets = await screen.findByRole('list', { name: 'Repair targets' });
    expect(within(targets).getAllByRole('listitem')).toHaveLength(2);
    expect(within(targets).getAllByText('Would repair')).toHaveLength(2);
    expect(within(targets).getByText('no_events_to_project')).toBeInTheDocument();
    const counts = screen.getByText('Eligible').closest('dl') as HTMLElement;
    expect(counts).toHaveTextContent('Eligible2Skipped0Repair requested0');
  });

  it('closes the confirmation on Escape without repairing', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(jsonResponse(backfillResponse()));
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));
    await user.click(await screen.findByRole('button', { name: 'Repair 2 projections' }));
    const dialog = screen.getByRole('dialog', { name: 'Repair projections' });
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus();

    await user.keyboard('{Escape}');

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(backfillCalls()).toHaveLength(1);
  });

  it('closes the confirmation when a filter changes behind it', async () => {
    const user = userEvent.setup();
    fetchMock.mockResolvedValueOnce(jsonResponse(backfillResponse()));
    renderRepair();

    await user.click(screen.getByRole('button', { name: 'Run dry run' }));
    await user.click(await screen.findByRole('button', { name: 'Repair 2 projections' }));
    expect(screen.getByRole('dialog')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText(/^Instance key/), { target: { value: 'other' } });

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Repair projections' })).toBeDisabled();
    expect(backfillCalls()).toHaveLength(1);
  });
});
