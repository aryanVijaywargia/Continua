import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  clearApiKey,
  getKnownProjectApiKey,
  rememberProjectApiKey,
  setApiKey,
} from '../api/client';
import {
  RuntimeAuthStateProvider,
  type RuntimeAuthState,
} from '../auth/runtime';
import { ThemeProvider } from '../hooks/ThemeProvider';
import { setMatchMediaMatches } from '../test/matchMedia';
import { AppShell } from './AppShell';

const PRIMARY_PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const SECONDARY_PROJECT_ID = '22222222-2222-2222-2222-222222222222';

function findProjectChip(name = 'Primary Project') {
  return screen.findByRole('button', { name: `Active project: ${name}` });
}

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        gcTime: Infinity,
        retry: false,
      },
    },
  });
}

function LocationProbe() {
  const location = useLocation();

  return (
    <div data-testid="location-probe">
      {location.pathname}
      {location.search}
      {location.hash}
    </div>
  );
}

async function renderShell(
  initialEntry = `/dashboard?project_id=${PRIMARY_PROJECT_ID}`,
  auth?: Partial<RuntimeAuthState>
) {
  const queryClient = createQueryClient();
  const runtimeAuth: RuntimeAuthState = {
    status: 'ready',
    ...auth,
  };

  return {
    queryClient,
    ...render(
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <RuntimeAuthStateProvider auth={runtimeAuth}>
            <MemoryRouter initialEntries={[initialEntry]}>
              <Routes>
                <Route element={<AppShell />}>
                  <Route
                    path="/dashboard"
                    element={
                      <>
                        <div>Overview content</div>
                        <LocationProbe />
                      </>
                    }
                  />
                  <Route
                    path="/traces"
                    element={
                      <>
                        <div>Trace list content</div>
                        <LocationProbe />
                      </>
                    }
                  />
                  <Route
                    path="/engine/runs"
                    element={
                      <>
                        <div>Engine runs content</div>
                        <LocationProbe />
                      </>
                    }
                  />
                  <Route
                    path="/sessions"
                    element={
                      <>
                        <div>Session list content</div>
                        <LocationProbe />
                      </>
                    }
                  />
                  <Route
                    path="/settings"
                    element={
                      <>
                        <div>Settings content</div>
                        <LocationProbe />
                      </>
                    }
                  />
                  <Route
                    path="/projects"
                    element={
                      <>
                        <div>Projects content</div>
                        <LocationProbe />
                      </>
                    }
                  />
                </Route>
              </Routes>
            </MemoryRouter>
          </RuntimeAuthStateProvider>
        </ThemeProvider>
      </QueryClientProvider>
    ),
  };
}

const HEALTHY_ENGINE = {
  generated_at: '2026-03-14T10:00:00.000Z',
  projector: { lag_rows: 0, runs_catching_up: 0 },
  queues: { runs_ready: 0, activity_tasks_pending: 0, inbox_pending: 0 },
  workers: [],
  retention: { summary_only_runs: 0, journal_expired_runs: 0 },
};

let fetchMock: ReturnType<typeof vi.fn>;
let engineHealthMock: ReturnType<typeof vi.fn>;

function requestPath(input: RequestInfo | URL): string {
  const requestUrl =
    typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
  return new URL(requestUrl, 'http://localhost').pathname;
}

beforeEach(() => {
  window.localStorage.clear();
  fetchMock = vi.fn(async (input, init) => {
    const requestUrl =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const url = new URL(requestUrl, 'http://localhost');

    if (url.pathname === '/api/projects') {
      return new Response(
        JSON.stringify({
          projects: [
            {
              id: PRIMARY_PROJECT_ID,
              name: 'Primary Project',
              created_at: '2026-03-14T10:00:00.000Z',
              updated_at: '2026-03-14T10:00:00.000Z',
            },
            {
              id: SECONDARY_PROJECT_ID,
              name: 'Secondary Project',
              created_at: '2026-03-15T10:00:00.000Z',
              updated_at: '2026-03-15T10:00:00.000Z',
            },
          ],
        }),
        {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
          },
        }
      );
    }

    throw new Error(`Unhandled request: ${url.pathname} ${String(init?.method ?? 'GET')}`);
  });
  engineHealthMock = vi.fn(
    async () =>
      new Response(JSON.stringify(HEALTHY_ENGINE), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
  );
  // The shell's engine status pill polls /v1/engine/health; keep those
  // requests out of fetchMock so project-request assertions stay exact.
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) =>
    requestPath(input) === '/v1/engine/health'
      ? engineHealthMock(input, init)
      : fetchMock(input, init)
  );
  clearApiKey();
  setApiKey('test-key');
});

afterEach(() => {
  cleanup();
  clearApiKey();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('AppShell', () => {
  it('renders the console shell, project switcher, and project-aware navigation', async () => {
    await renderShell(`/sessions?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await findProjectChip()).toBeInTheDocument();
    expect(screen.getByText('Session list content')).toBeInTheDocument();
    expect(screen.getByText('Session list content').closest('.console-theme')).not.toBeNull();

    const primaryNav = screen.getByRole('navigation', { name: 'Primary' });
    expect(within(primaryNav).getByText('Overview').closest('a')).toHaveAttribute(
      'href',
      `/dashboard?project_id=${PRIMARY_PROJECT_ID}`
    );
    expect(within(primaryNav).getByText('Traces').closest('a')).toHaveAttribute(
      'href',
      `/traces?project_id=${PRIMARY_PROJECT_ID}`
    );
    expect(within(primaryNav).getByText('Runs').closest('a')).toHaveAttribute(
      'href',
      `/engine/runs?project_id=${PRIMARY_PROJECT_ID}`
    );
    expect(
      await within(primaryNav).findByRole('link', { name: /Engine healthy\s*lag 0/ })
    ).toHaveAttribute('href', `/tools/engine-health?project_id=${PRIMARY_PROJECT_ID}`);
    expect(within(primaryNav).getByText('Settings').closest('a')).toHaveAttribute(
      'href',
      `/settings?project_id=${PRIMARY_PROJECT_ID}`
    );
    expect(within(primaryNav).queryByText('Projects')).not.toBeInTheDocument();
    expect(within(primaryNav).getByText('Sessions').closest('a')).toHaveAttribute(
      'aria-current',
      'page'
    );
    expect(within(primaryNav).queryByText('Definitions')).not.toBeInTheDocument();
    expect(within(primaryNav).queryByText('Schedules')).not.toBeInTheDocument();
    expect(
      within(primaryNav).queryByRole('link', { name: /^Engine$/ })
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('location-probe')).toHaveTextContent(
      `/sessions?project_id=${PRIMARY_PROJECT_ID}`
    );

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(
      new URL(String(fetchMock.mock.calls[0]?.[0]), 'http://localhost').pathname
    ).toBe('/api/projects');
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).toMatchObject({
      'Content-Type': 'application/json',
      Authorization: 'Bearer test-key',
    });
  });

  it('links the console brand back to the landing page', async () => {
    await renderShell('/sessions');

    expect(await findProjectChip()).toBeInTheDocument();
    const brandLink = screen.getByRole('link', { name: 'Go to landing page' });

    expect(brandLink).toHaveAttribute('href', '/');
    expect(brandLink).toHaveTextContent('Continua');
    expect(brandLink.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
  });

  it('switches the active project and keeps the selected project in route state', async () => {
    const user = userEvent.setup();
    await renderShell(`/dashboard?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await findProjectChip()).toBeInTheDocument();
    await user.click(await findProjectChip());
    expect(screen.getByRole('menu', { name: 'Switch project' })).toBeInTheDocument();
    expect(screen.getByRole('menuitemradio', { name: 'Primary Project' })).toHaveAttribute(
      'aria-checked',
      'true'
    );
    expect(screen.getByRole('menuitem', { name: 'Manage projects' })).toHaveAttribute(
      'href',
      `/projects?project_id=${PRIMARY_PROJECT_ID}`
    );
    await user.click(screen.getByRole('menuitemradio', { name: 'Secondary Project' }));

    await waitFor(() => {
      expect(screen.getByTestId('location-probe')).toHaveTextContent(
        `/dashboard?project_id=${SECONDARY_PROJECT_ID}`
      );
    });
    expect(screen.getByRole('link', { name: 'Traces' })).toHaveAttribute(
      'href',
      `/traces?project_id=${SECONDARY_PROJECT_ID}`
    );
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(await findProjectChip('Secondary Project')).toHaveFocus();
  });

  it('selects the first project and canonicalizes the URL on first protected visit', async () => {
    await renderShell('/dashboard');

    expect(await findProjectChip()).toBeInTheDocument();
    expect(screen.getByText('Overview content')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('location-probe')).toHaveTextContent(
        `/dashboard?project_id=${PRIMARY_PROJECT_ID}`
      );
    });
  });

  it('keeps the URL hash when it adds the project to the URL', async () => {
    await renderShell('/dashboard#projection-repair');

    await waitFor(() => {
      expect(screen.getByTestId('location-probe')).toHaveTextContent(
        `/dashboard?project_id=${PRIMARY_PROJECT_ID}#projection-repair`
      );
    });
  });

  it('shows the projects route for local first-run when no key exists', async () => {
    clearApiKey();
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ projects: [] }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );

    await renderShell('/projects');

    expect(await screen.findByText('Projects content')).toBeInTheDocument();
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).not.toMatchObject({
      Authorization: expect.anything(),
    });
  });

  it('shows project loading failures instead of staying on the loading state', async () => {
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ code: 'internal_error', message: 'Database unreachable' }), {
        status: 500,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );

    await renderShell('/dashboard');

    expect(await screen.findByText('Project loading failed')).toBeInTheDocument();
    expect(screen.getByText('Database unreachable')).toBeInTheDocument();
    expect(screen.queryByText('Loading projects')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /retry/i })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /open settings/i })).toBeInTheDocument();
  });

  it('auto-clears a stale local API key when the projects fetch returns 401', async () => {
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ code: 'invalid_api_key', message: 'Invalid API key' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })
    );

    setApiKey('stale-key');

    await renderShell('/dashboard');

    await waitFor(() => {
      expect(window.localStorage.getItem('continua_api_key')).toBeNull();
    });
    expect(await screen.findByText('Local API key required')).toBeInTheDocument();
  });

  it('switches to a remembered fallback key when the current local key goes stale', async () => {
    fetchMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ code: 'invalid_api_key', message: 'Invalid API key' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })
    );

    setApiKey('stale-key');
    rememberProjectApiKey(SECONDARY_PROJECT_ID, 'pk_fallback');

    await renderShell('/dashboard');

    await waitFor(() => {
      expect(window.localStorage.getItem('continua_api_key')).toBe('pk_fallback');
    });
  });

  it('learns a pasted local key when the deployment has exactly one project', async () => {
    setApiKey('pk_manually_pasted');
    fetchMock.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          projects: [
            {
              id: PRIMARY_PROJECT_ID,
              name: 'Primary Project',
              created_at: '2026-03-14T10:00:00.000Z',
              updated_at: '2026-03-14T10:00:00.000Z',
            },
          ],
        }),
        {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }
      )
    );

    await renderShell('/dashboard');

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
    await waitFor(() => {
      expect(getKnownProjectApiKey(PRIMARY_PROJECT_ID)).toBe('pk_manually_pasted');
    });
  });

  it('learns the active local key owner from project metadata when multiple projects exist', async () => {
    setApiKey('pk_manually_pasted');
    fetchMock.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          authenticated_project_id: SECONDARY_PROJECT_ID,
          projects: [
            {
              id: PRIMARY_PROJECT_ID,
              name: 'Primary Project',
              created_at: '2026-03-14T10:00:00.000Z',
              updated_at: '2026-03-14T10:00:00.000Z',
            },
            {
              id: SECONDARY_PROJECT_ID,
              name: 'Secondary Project',
              created_at: '2026-03-15T10:00:00.000Z',
              updated_at: '2026-03-15T10:00:00.000Z',
            },
          ],
        }),
        {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }
      )
    );

    await renderShell('/dashboard');

    expect(await findProjectChip()).toBeInTheDocument();
    await waitFor(() => {
      expect(getKnownProjectApiKey(SECONDARY_PROJECT_ID)).toBe('pk_manually_pasted');
    });
  });

  it('auto-clears a stale local API key when a project-list refetch returns 401', async () => {
    fetchMock
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            projects: [
              {
                id: PRIMARY_PROJECT_ID,
                name: 'Primary Project',
                created_at: '2026-03-14T10:00:00.000Z',
                updated_at: '2026-03-14T10:00:00.000Z',
              },
            ],
          }),
          {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }
        )
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ code: 'invalid_api_key', message: 'Invalid API key' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        })
      );

    setApiKey('stale-key');

    const { queryClient } = await renderShell('/dashboard');

    expect(await screen.findByText('Overview content')).toBeInTheDocument();

    await act(async () => {
      await queryClient.invalidateQueries({ queryKey: ['projects'] });
    });

    await waitFor(() => {
      expect(window.localStorage.getItem('continua_api_key')).toBeNull();
    });
  });

  it('refetches projects when the local API key changes', async () => {
    fetchMock.mockImplementation(async (_input, init) => {
      const headers = init?.headers as Record<string, string> | undefined;
      const token = headers?.Authorization;
      const project =
        token === 'Bearer next-key'
          ? {
              id: SECONDARY_PROJECT_ID,
              name: 'Secondary Project',
              created_at: '2026-03-15T10:00:00.000Z',
              updated_at: '2026-03-15T10:00:00.000Z',
            }
          : {
              id: PRIMARY_PROJECT_ID,
              name: 'Primary Project',
              created_at: '2026-03-14T10:00:00.000Z',
              updated_at: '2026-03-14T10:00:00.000Z',
            };

      return new Response(JSON.stringify({ projects: [project] }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      });
    });

    await renderShell('/dashboard');

    await waitFor(() => {
      expect(screen.getByTestId('location-probe')).toHaveTextContent(
        `/dashboard?project_id=${PRIMARY_PROJECT_ID}`
      );
    });

    act(() => {
      setApiKey('next-key');
    });

    await waitFor(() => {
      expect(screen.getByTestId('location-probe')).toHaveTextContent(
        `/dashboard?project_id=${SECONDARY_PROJECT_ID}`
      );
    });
    expect(fetchMock).toHaveBeenLastCalledWith(
      expect.any(String),
      expect.objectContaining({
        headers: expect.objectContaining({
          Authorization: 'Bearer next-key',
        }),
      })
    );
  });

  it('leaves the mounted shell when the local API key is cleared', async () => {
    await renderShell('/dashboard');

    expect(await findProjectChip()).toBeInTheDocument();

    act(() => {
      clearApiKey();
    });

    expect(await screen.findByText('Local API key required')).toBeInTheDocument();
  });

  it('opens the command palette from the shell control', async () => {
    const user = userEvent.setup();
    await renderShell();

    expect(await findProjectChip()).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toBeInTheDocument();
  });

  it('keeps primary navigation available in the fixed sidebar on wide screens', async () => {
    setMatchMediaMatches(true);

    await renderShell();

    expect(await findProjectChip()).toBeInTheDocument();
    expect(screen.getByRole('navigation', { name: 'Primary' })).toBeInTheDocument();
    expect(screen.queryByRole('navigation', { name: 'Mobile primary' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('button', { name: /^Active project:/ })).toHaveLength(1);
  });

  it('keeps full navigation in the drawer on mobile breakpoints', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);

    await renderShell();

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
    expect(screen.queryByRole('navigation', { name: 'Primary' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Open navigation' }));

    expect(screen.getByRole('navigation', { name: 'Mobile primary' })).toBeInTheDocument();
    expect(await findProjectChip()).toHaveAttribute('aria-haspopup', 'menu');
  });

  it('switches the shell into read-only demo mode without loading projects', async () => {
    setMatchMediaMatches(true);

    await renderShell('/dashboard', {
      public_demo_enabled: true,
      public_demo_label: 'Sample data',
    });

    expect(screen.getByText('Overview content')).toBeInTheDocument();
    expect(screen.getAllByText('Sample data').length).toBeGreaterThan(0);
    expect(screen.getByText(/read-only demo: sample traces are hosted here/i)).toBeInTheDocument();
    expect(
      screen.getByRole('link', { name: 'Run locally' })
    ).toBeInTheDocument();
    expect(screen.queryByText(/Active project/)).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Settings' })).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /^Engine/ })).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
    expect(engineHealthMock).not.toHaveBeenCalled();
  });

  it('shows a read-only project chip when the deployment has one project', async () => {
    fetchMock.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          projects: [
            {
              id: PRIMARY_PROJECT_ID,
              name: 'Primary Project',
              created_at: '2026-03-14T10:00:00.000Z',
              updated_at: '2026-03-14T10:00:00.000Z',
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } }
      )
    );

    await renderShell('/dashboard');

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
    expect(screen.getByText('Primary Project')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Active project/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

  it('polls engine health and stops once the engine API reports disabled', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    engineHealthMock.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          ...HEALTHY_ENGINE,
          projector: { lag_rows: 12, runs_catching_up: 2 },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } }
      )
    );

    await renderShell();

    const primaryNav = screen.getByRole('navigation', { name: 'Primary' });
    expect(
      await within(primaryNav).findByRole('link', { name: /Engine lagging\s*lag 12/ })
    ).toBeInTheDocument();

    engineHealthMock.mockResolvedValueOnce(
      new Response(JSON.stringify({ code: 'not_found', message: 'Not found' }), {
        status: 404,
        headers: { 'Content-Type': 'application/json' },
      })
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });

    expect(
      await within(primaryNav).findByRole('link', { name: 'Engine off' })
    ).toHaveAttribute('href', `/tools/engine-health?project_id=${PRIMARY_PROJECT_ID}`);

    const callsWhenDisabled = engineHealthMock.mock.calls.length;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(90_000);
    });
    expect(engineHealthMock).toHaveBeenCalledTimes(callsWhenDisabled);
  });

  it('switches the theme mode from the command palette', async () => {
    const user = userEvent.setup();
    await renderShell();

    expect(await findProjectChip()).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    await user.click(screen.getByRole('option', { name: /Theme: Light/ }));

    expect(document.documentElement).not.toHaveClass('dark');
    expect(window.localStorage.getItem('continua_theme_mode')).toBe('light');
  });
});
