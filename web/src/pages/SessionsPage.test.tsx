import { act } from 'react';
import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { downloadJsonFile } from '../utils/downloadJson';
import {
  OTHER_SESSION_ID,
  SESSION_ONE,
  SESSION_TWO,
  buildFetchHandler,
  getRequests,
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
} from './testUtils';

vi.mock('../utils/downloadJson', () => ({
  downloadJsonFile: vi.fn(),
}));

let fetchMock: ReturnType<typeof vi.fn>;

function getSessionListRequests(): URL[] {
  return getRequests(fetchMock, '/api/sessions');
}

function countNarrativeRequests(): number {
  return fetchMock.mock.calls.filter(([input]) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    return /^\/api\/sessions\/[^/]+\/narrative$/.test(url.pathname);
  }).length;
}

async function waitForSessionListFetch(search: string) {
  await waitFor(() => {
    expect(getSessionListRequests().at(-1)?.search).toBe(search);
  });
}

beforeEach(() => {
  fetchMock = vi.fn();
  vi.mocked(downloadJsonFile).mockReset();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('SessionsPage', () => {
  it('sessions query cache is scoped per project', async () => {
    const projectA = '55555555-5555-4555-8555-555555555555';
    const projectB = '66666666-6666-4666-8666-666666666666';
    const sessionA = {
      ...SESSION_ONE,
      id: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa',
      external_id: 'project-a-session',
      name: 'Project A session',
    };
    const sessionB = {
      ...SESSION_TWO,
      id: 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb',
      external_id: 'project-b-session',
      name: 'Project B session',
    };
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionsList: (url) => {
          const session =
            url.searchParams.get('project_id') === projectB ? sessionB : sessionA;
          return jsonResponse({ sessions: [session], total: 1 });
        },
      })
    );

    const { router } = renderTraceRoutes([
      `/sessions?project_id=${projectA}&q=checkout`,
    ]);
    expect(await screen.findByText('project-a-session')).toBeInTheDocument();

    await act(async () => {
      await router.navigate(`/sessions?project_id=${projectB}&q=checkout`);
    });

    expect(await screen.findByText('project-b-session')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText('project-a-session')).not.toBeInTheDocument();
    });
  });

  it('does not introduce engine aggregate badges on the sessions index', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/sessions']);

    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();
    expect(screen.queryByText('Engine')).not.toBeInTheDocument();
  });

  it('exports the current session page as JSON', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/sessions?q=conv&user_id=user-1&limit=50']);

    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Export' }));

    expect(downloadJsonFile).toHaveBeenCalledWith(
      'continua-sessions.json',
      expect.objectContaining({
        source: '/sessions?limit=50&q=conv&user_id=user-1',
        total: 2,
        count: 2,
        filters: expect.objectContaining({
          q: 'conv',
          user_id: 'user-1',
          limit: 50,
        }),
        sessions: expect.arrayContaining([
          expect.objectContaining({ id: SESSION_ONE.id }),
        ]),
      })
    );
  });

  it('rehydrates URL state and fetches with the typed sessions params', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionsList: () => jsonResponse({ sessions: [SESSION_ONE], total: 1 }),
      })
    );

    const { router } = renderTraceRoutes([
      '/sessions?q=conv&user_id=user-42&sort_by=trace_count&sort_dir=desc&limit=50&offset=100',
    ]);

    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();
    await waitForSessionListFetch('?limit=50&offset=100&q=conv&user_id=user-42');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?limit=50&offset=100&q=conv&user_id=user-42');
    });

    expect(screen.getByLabelText('Search')).toHaveValue('conv');
    expect(screen.getByText('user-42')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Clear User filter' })
    ).toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Rows per page' })).toHaveDisplayValue('50');
  });

  it('normalizes malformed params in the URL', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/sessions?sort_by=invalid&limit=999']);
    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();

    await waitForSessionListFetch('?limit=100');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?limit=100');
    });
  });

  it('strips sort params from the URL while search is active', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/sessions?sort_by=trace_count&sort_dir=desc']);
    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();

    await user.type(screen.getByLabelText('Search'), 'conv');
    await waitForSessionListFetch('?limit=20&q=conv');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?q=conv');
    });
    expect(screen.queryByRole('button', { name: 'Traces' })).not.toBeInTheDocument();
  });

  it('repairs stale offsets and keeps external ID first in the row UI', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionsList: (url) => {
          const offset = url.searchParams.get('offset');
          if (offset === '40') {
            return jsonResponse({ sessions: [], total: 21 });
          }
          if (offset === '20') {
            return jsonResponse({ sessions: [SESSION_TWO], total: 21 });
          }
          return jsonResponse({ sessions: [SESSION_ONE], total: 21 });
        },
      })
    );

    const { router } = renderTraceRoutes(['/sessions?offset=40']);
    expect(await screen.findByText('conv-latency-456')).toBeInTheDocument();

    await waitFor(() => {
      expect(getSessionListRequests().map((request) => request.search)).toEqual([
        '?limit=20&offset=40',
        '?limit=20&offset=20',
      ]);
    });
    expect(router.state.location.search).toBe('?offset=20');
    expect(screen.getByText('conv-latency-456')).toBeInTheDocument();
    expect(screen.getByTitle(OTHER_SESSION_ID)).toHaveTextContent(/^14174001$/);
  });

  it('shows a different short ID for sessions whose IDs start the same', async () => {
    // The fixture IDs share their first 8 characters, like UUIDv7 IDs from one minute.
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/sessions']);

    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();
    expect(screen.getByTitle(SESSION_ONE.id)).toHaveTextContent(/^14174000$/);
    expect(screen.getByTitle(SESSION_TWO.id)).toHaveTextContent(/^14174001$/);
  });

  it('names a session with a blank name and external ID "Unnamed session" (#674)', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionsList: () =>
          jsonResponse({
            sessions: [{ ...SESSION_ONE, name: undefined, external_id: '   ' }],
            total: 1,
          }),
      })
    );

    renderTraceRoutes(['/sessions']);

    const link = await screen.findByRole('link', { name: 'Unnamed session' });
    expect(link).toHaveAttribute('href', `/sessions/${SESSION_ONE.id}`);
    expect(screen.getByText('Unnamed session')).toHaveClass('text-fg-3');
  });

  it('opens a session from anywhere on its row and filters by its user', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(buildFetchHandler());

    const { router } = renderTraceRoutes(['/sessions']);

    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Filter by user user-456' }));
    await waitFor(() => {
      expect(router.state.location.search).toBe('?user_id=user-456');
    });

    await user.keyboard('{Meta>}');
    await user.click(screen.getByTitle(SESSION_ONE.id));
    await user.keyboard('{/Meta}');
    expect(router.state.location.pathname).toBe('/sessions');

    await user.click(screen.getByTitle(SESSION_ONE.id));
    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/sessions/${SESSION_ONE.id}`);
    });
  });

  it('does not fan out narrative requests while rendering the session index', async () => {
    fetchMock.mockImplementation(buildFetchHandler());

    renderTraceRoutes(['/sessions']);

    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();
    await waitFor(() => {
      expect(countNarrativeRequests()).toBe(0);
    });
  });

  it('resets offset when sort and page size change', async () => {
    const user = userEvent.setup();
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionsList: (url) =>
          jsonResponse({
            sessions: url.searchParams.get('offset') === '20' ? [SESSION_TWO] : [SESSION_ONE],
            total: 60,
          }),
      })
    );

    const { router } = renderTraceRoutes(['/sessions']);
    expect(await screen.findByText('conv-checkout-123')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Next page' }));
    await waitForSessionListFetch('?limit=20&offset=20');

    await user.click(screen.getByRole('button', { name: 'Created' }));
    await waitForSessionListFetch('?limit=20&sort_by=created_at&sort_dir=asc');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?sort_by=created_at&sort_dir=asc');
    });

    await user.selectOptions(screen.getByRole('combobox', { name: 'Rows per page' }), '50');
    await waitForSessionListFetch('?limit=50&sort_by=created_at&sort_dir=asc');
    await waitFor(() => {
      expect(router.state.location.search).toBe('?limit=50&sort_by=created_at&sort_dir=asc');
    });
  });
});
