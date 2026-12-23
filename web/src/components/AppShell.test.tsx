import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ThemeProvider } from '../hooks/ThemeProvider';
import { setMatchMediaMatches } from '../test/matchMedia';
import { AppShell } from './AppShell';

const PRIMARY_PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const SECONDARY_PROJECT_ID = '22222222-2222-2222-2222-222222222222';
const SESSION_UUID = '33333333-3333-3333-3333-333333333333';
const RUN_UUID = '44444444-4444-4444-4444-444444444444';
const PROJECTS = [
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
];

const HEALTHY_ENGINE = {
  generated_at: '2026-03-14T10:00:00.000Z',
  projector: { lag_rows: 0, runs_catching_up: 0 },
  queues: { runs_ready: 0, activity_tasks_pending: 0, inbox_pending: 0 },
  workers: [],
  retention: { summary_only_runs: 0, journal_expired_runs: 0 },
};

let fetchMock: ReturnType<typeof vi.fn>;
let engineHealthMock: ReturnType<typeof vi.fn>;
let gateCountMock: ReturnType<typeof vi.fn>;
let pageRenders: string[];
let aiPreview: boolean;
let scrollToMock: ReturnType<typeof vi.fn>;

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function requestPath(input: RequestInfo | URL): string {
  const requestUrl =
    typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
  return new URL(requestUrl, 'http://localhost').pathname;
}

/** A route page that records the URL it rendered with. */
function Page({ label }: { label: string }) {
  const location = useLocation();
  const navigate = useNavigate();
  pageRenders.push(`${location.pathname}${location.search}`);

  return (
    <>
      <div>{label}</div>
      <button type="button" onClick={() => navigate(-1)}>
        Browser back
      </button>
      <div data-testid="location-probe">
        {location.pathname}
        {location.search}
        {location.hash}
      </div>
      <div data-testid="state-probe">{JSON.stringify(location.state)}</div>
    </>
  );
}

function BrokenPage(): never {
  throw new Error('tree too deep');
}

function renderShell(initialEntry = `/dashboard?project_id=${PRIMARY_PROJECT_ID}`) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { gcTime: Infinity, retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <MemoryRouter initialEntries={[initialEntry]}>
          <Routes>
            <Route element={<AppShell />}>
              <Route path="/dashboard" element={<Page label="Overview content" />} />
              <Route path="/traces" element={<Page label="Trace list content" />} />
              <Route path="/traces/:id" element={<Page label="Trace detail content" />} />
              <Route path="/engine/runs" element={<Page label="Engine runs content" />} />
              <Route path="/approvals" element={<Page label="Approvals content" />} />
              <Route path="/engine/policy" element={<Page label="Policy content" />} />
              <Route path="/engine/runs/compare" element={<Page label="Compare runs content" />} />
              <Route path="/sessions" element={<Page label="Session list content" />} />
              <Route path="/sessions/:id" element={<Page label="Session detail content" />} />
              <Route
                path="/sessions/:id/compare"
                element={<Page label="Session compare content" />}
              />
              <Route path="/settings" element={<Page label="Settings content" />} />
              <Route path="/investigate/bad" element={<BrokenPage />} />
              <Route path="/investigate/:threadId?" element={<Page label="Investigate content" />} />
              <Route path="/broken" element={<BrokenPage />} />
              <Route path="/tools/engine-health" element={<textarea aria-label="Question" autoFocus />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </ThemeProvider>
    </QueryClientProvider>
  );
}

function currentLocation(): string {
  return screen.getByTestId('location-probe').textContent ?? '';
}

beforeEach(() => {
  pageRenders = [];
  scrollToMock = vi.fn();
  vi.stubGlobal('scrollTo', scrollToMock);
  fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    if (requestPath(input) === '/api/projects') {
      return jsonResponse({ projects: PROJECTS });
    }
    throw new Error(`Unhandled request: ${requestPath(input)}`);
  });
  engineHealthMock = vi.fn(async () => jsonResponse(HEALTHY_ENGINE));
  gateCountMock = vi.fn(async () => jsonResponse({ count: 0 }));
  aiPreview = false;
  // The shell's engine status pill polls /v1/engine/health and the Approvals badge
  // /v1/gates/count, and the shell reads /api/health once; keep those requests out of fetchMock so project-request
  // assertions stay exact.
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    switch (requestPath(input)) {
      case '/v1/engine/health':
        return engineHealthMock(input, init);
      case '/v1/gates/count':
        return gateCountMock(input, init);
      case '/api/health':
        return jsonResponse({ status: 'ok', version: 'test', ai: aiPreview });
      default:
        return fetchMock(input, init);
    }
  });
});

afterEach(() => {
  window.localStorage.clear();
  vi.unstubAllGlobals();
});

describe('AppShell', () => {
  it('renders the console shell, project dropdown, and project-aware navigation', async () => {
    renderShell(`/sessions?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    expect(screen.getByText('Session list content')).toBeInTheDocument();
    expect(screen.getByText('Session list content').closest('.console-theme')).not.toBeNull();

    const primaryNav = screen.getByRole('navigation', { name: 'Primary' });
    for (const [label, path] of [
      ['Overview', '/dashboard'],
      ['Traces', '/traces'],
      ['Sessions', '/sessions'],
      ['Runs', '/engine/runs'],
      ['Settings', '/settings'],
    ]) {
      expect(within(primaryNav).getByText(label).closest('a')).toHaveAttribute(
        'href',
        `${path}?project_id=${PRIMARY_PROJECT_ID}`
      );
    }
    expect(
      await within(primaryNav).findByRole('link', { name: /Engine healthy\s*lag 0/ })
    ).toHaveAttribute('href', `/tools/engine-health?project_id=${PRIMARY_PROJECT_ID}`);
    expect(within(primaryNav).queryByText('Projects')).not.toBeInTheDocument();
    expect(within(primaryNav).getByText('Sessions').closest('a')).toHaveAttribute(
      'aria-current',
      'page'
    );
    expect(currentLocation()).toBe(`/sessions?project_id=${PRIMARY_PROJECT_ID}`);

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(requestPath(fetchMock.mock.calls[0]?.[0])).toBe('/api/projects');
  });

  it('shows no engine status on a server without the Go workflow engine (SQLite mode)', async () => {
    engineHealthMock.mockResolvedValue(
      jsonResponse({ code: 'engine_unavailable', message: 'No engine.' }, 501)
    );
    renderShell();

    const primaryNav = await screen.findByRole('navigation', { name: 'Primary' });
    await waitFor(() => expect(engineHealthMock).toHaveBeenCalled());
    await waitFor(() =>
      expect(within(primaryNav).queryByTitle('Open engine health')).not.toBeInTheDocument()
    );
    expect(within(primaryNav).getByRole('link', { name: 'Runs' })).toBeInTheDocument();
  });

  it('opens a linked page at its top and leaves the scroll alone on a tab or Back', async () => {
    const user = userEvent.setup();
    renderShell(`/engine/runs?project_id=${PRIMARY_PROJECT_ID}`);
    expect(await screen.findByText('Engine runs content')).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);
    expect(currentLocation()).toBe(`/engine/runs?project_id=${SECONDARY_PROJECT_ID}`);
    expect(scrollToMock).not.toHaveBeenCalled();

    await user.click(screen.getByRole('link', { name: 'Traces' }));
    expect(screen.getByText('Trace list content')).toBeInTheDocument();
    expect(scrollToMock).toHaveBeenCalledOnce();
    expect(scrollToMock).toHaveBeenCalledWith(0, 0);

    await user.click(screen.getByRole('button', { name: 'Browser back' }));
    expect(screen.getByText('Engine runs content')).toBeInTheDocument();
    expect(scrollToMock).toHaveBeenCalledOnce();
  });

  it('counts the pending approvals of the project and links to them', async () => {
    let pending = 3;
    gateCountMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = new URL(String(input), 'http://localhost');
      expect(url.searchParams.get('status')).toBe('pending');
      const isPrimary = url.searchParams.get('project_id') === PRIMARY_PROJECT_ID;
      return jsonResponse({ count: isPrimary ? pending : 120 });
    });
    window.history.replaceState(null, '', `/dashboard?project_id=${PRIMARY_PROJECT_ID}`);
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      renderShell();
      const link = await screen.findByRole('link', { name: 'Approvals 3 pending' });

      pending = 0;
      await act(() => vi.advanceTimersByTimeAsync(10_000));
      expect(await screen.findByRole('link', { name: 'Approvals' })).toBe(link);

      await user.click(link);
      expect(currentLocation()).toBe(`/approvals?project_id=${PRIMARY_PROJECT_ID}`);
      window.history.replaceState(null, '', `/approvals?project_id=${SECONDARY_PROJECT_ID}`);
      await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);
      expect(await screen.findByRole('link', { name: 'Approvals 99+ pending' })).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
      window.history.replaceState(null, '', '/');
    }
  });

  it('asks a server without approvals (Postgres mode) for their count only once', async () => {
    gateCountMock.mockImplementation(async () =>
      jsonResponse({ code: 'engine_unavailable', message: 'No journal.' }, 501)
    );
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      renderShell();
      expect(await screen.findByRole('link', { name: 'Approvals' })).toBeInTheDocument();
      await act(() => vi.advanceTimersByTimeAsync(60_000));
      expect(gateCountMock).toHaveBeenCalledOnce();
    } finally {
      vi.useRealTimers();
    }
  });

  it('opens the policy page from the navigation and from the command palette', async () => {
    const user = userEvent.setup();
    renderShell();
    await user.click(await screen.findByRole('link', { name: 'Policy' }));
    expect(currentLocation()).toBe(`/engine/policy?project_id=${PRIMARY_PROJECT_ID}`);

    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);
    expect(currentLocation()).toBe(`/engine/policy?project_id=${SECONDARY_PROJECT_ID}`);

    await user.click(screen.getByRole('link', { name: 'Traces' }));
    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    await user.type(screen.getByRole('combobox', { name: 'Search commands' }), 'policy{Enter}');
    expect(currentLocation()).toBe(`/engine/policy?project_id=${SECONDARY_PROJECT_ID}`);
  });

  it('links the console brand to the traces list of the project', async () => {
    renderShell(`/sessions?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    const brandLink = screen.getByRole('link', { name: 'Go to traces' });

    expect(brandLink).toHaveAttribute('href', `/traces?project_id=${PRIMARY_PROJECT_ID}`);
    expect(brandLink).toHaveTextContent('Continua');
  });

  it('shows the project dropdown with a single project', async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({ projects: [PROJECTS[0]] }));

    renderShell('/dashboard');

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
    expect(screen.getByLabelText('Active project')).toHaveValue(PRIMARY_PROJECT_ID);
    expect(within(screen.getByLabelText('Active project')).getAllByRole('option')).toHaveLength(1);
  });

  it('switches the active project and keeps it in the URL', async () => {
    const user = userEvent.setup();
    renderShell(`/dashboard?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);

    await waitFor(() => {
      expect(currentLocation()).toBe(`/dashboard?project_id=${SECONDARY_PROJECT_ID}`);
    });
    expect(screen.getByRole('link', { name: 'Traces' })).toHaveAttribute(
      'href',
      `/traces?project_id=${SECONDARY_PROJECT_ID}`
    );
  });

  it.each([
    [`/traces/trace-1?project_id=${PRIMARY_PROJECT_ID}&span=span-1`, '/traces', 'Trace list content'],
    [`/sessions/session-1?project_id=${PRIMARY_PROJECT_ID}`, '/sessions', 'Session list content'],
    [
      `/sessions/session-1/compare?project_id=${PRIMARY_PROJECT_ID}&baseline_trace_id=a`,
      '/sessions',
      'Session list content',
    ],
    [`/investigate/chat-1?project_id=${PRIMARY_PROJECT_ID}`, '/investigate', 'Investigate content'],
    [
      `/engine/runs/compare?project_id=${PRIMARY_PROJECT_ID}&source=a&fork=b`,
      '/engine/runs',
      'Engine runs content',
    ],
  ])('switching project on %s opens %s of the new project (#410)', async (from, to, content) => {
    const user = userEvent.setup();
    renderShell(from);

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);

    expect(await screen.findByText(content)).toBeInTheDocument();
    expect(currentLocation()).toBe(`${to}?project_id=${SECONDARY_PROJECT_ID}`);
  });

  it.each([
    [
      `/traces?project_id=${PRIMARY_PROJECT_ID}&status=failed&q=checkout&session_id=${SESSION_UUID}&engine_run_id=${RUN_UUID}&offset=40&range=24h`,
      `/traces?project_id=${SECONDARY_PROJECT_ID}&status=failed&q=checkout&range=24h`,
    ],
    [
      `/sessions?project_id=${PRIMARY_PROJECT_ID}&user_id=user-1&sort_by=last_activity&offset=20`,
      `/sessions?project_id=${SECONDARY_PROJECT_ID}&user_id=user-1&sort_by=last_activity`,
    ],
    [
      `/engine/runs?project_id=${PRIMARY_PROJECT_ID}&engine_run_status=failed&engine_root_run_id=${RUN_UUID}&trace=trace-1`,
      `/engine/runs?project_id=${SECONDARY_PROJECT_ID}&engine_run_status=failed`,
    ],
    [
      `/engine/runs?project_id=${PRIMARY_PROJECT_ID}&status=completed&offset=20&run=${RUN_UUID}`,
      `/engine/runs?project_id=${SECONDARY_PROJECT_ID}&status=completed`,
    ],
  ])(
    'switching project on the list %s keeps its filters and drops ids of the old project',
    async (from, to) => {
      const user = userEvent.setup();
      renderShell(from);

      expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
      await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);

      await waitFor(() => expect(currentLocation()).toBe(to));
    }
  );

  it('selects the first listed project and adds it to the URL before the page renders (#414)', async () => {
    renderShell('/dashboard?status=failed');

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
    expect(currentLocation()).toBe(`/dashboard?status=failed&project_id=${PRIMARY_PROJECT_ID}`);
    expect(pageRenders.length).toBeGreaterThan(0);
    expect(pageRenders.every((url) => url.includes(`project_id=${PRIMARY_PROJECT_ID}`))).toBe(true);
    expect(engineHealthMock).toHaveBeenCalled();
  });

  it('opens the project with the newest trace when the URL names none (#704)', async () => {
    const projects = [
      { ...PROJECTS[1], name: 'default' },
      { ...PROJECTS[0], last_trace_at: '2026-03-01T10:00:00.000Z' },
    ];
    fetchMock.mockImplementation(async () => jsonResponse({ projects }));
    renderShell('/traces');

    expect(await screen.findByText('Trace list content')).toBeInTheDocument();
    expect(currentLocation()).toBe(`/traces?project_id=${PRIMARY_PROJECT_ID}`);
    expect(pageRenders.every((url) => url.includes(PRIMARY_PROJECT_ID))).toBe(true);
  });

  it('replaces a project_id that no listed project has', async () => {
    renderShell('/traces?project_id=33333333-3333-3333-3333-333333333333');

    expect(await screen.findByText('Trace list content')).toBeInTheDocument();
    expect(currentLocation()).toBe(`/traces?project_id=${PRIMARY_PROJECT_ID}`);
    expect(pageRenders.every((url) => url.includes(PRIMARY_PROJECT_ID))).toBe(true);
  });

  it('keeps the URL hash when it adds the project to the URL', async () => {
    renderShell('/dashboard#projection-repair');

    await waitFor(() => {
      expect(currentLocation()).toBe(`/dashboard?project_id=${PRIMARY_PROJECT_ID}#projection-repair`);
    });
  });

  it('shows project loading failures with a retry instead of the page', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({ code: 'internal_error', message: 'Database unreachable' }, 500)
    );

    renderShell('/dashboard');

    expect(await screen.findByText('Project loading failed')).toBeInTheDocument();
    expect(screen.getByText('Database unreachable')).toBeInTheDocument();
    expect(screen.queryByText('Overview content')).not.toBeInTheDocument();
    expect(engineHealthMock).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole('button', { name: 'Retry' }));

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
  });

  it('says when the server lists no projects and renders no page', async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({ projects: [] }));

    renderShell('/dashboard');

    expect(await screen.findByText('No projects')).toBeInTheDocument();
    expect(screen.queryByText('Overview content')).not.toBeInTheDocument();
    expect(engineHealthMock).not.toHaveBeenCalled();
  });

  it('shows a page render error inside the shell instead of a blank app (#320)', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
    renderShell(`/broken?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await screen.findByRole('alert')).toHaveTextContent('tree too deep');
    expect(screen.getByRole('navigation', { name: 'Primary' })).toBeInTheDocument();
    consoleError.mockRestore();
  });

  it('clears a page error in one chat when the user goes to another chat or project', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
    aiPreview = true;
    const user = userEvent.setup();
    const openBadChat = async () => {
      const shell = renderShell(`/investigate/bad?project_id=${PRIMARY_PROJECT_ID}`);
      expect(await screen.findByRole('alert')).toHaveTextContent('tree too deep');
      return shell;
    };

    const { unmount } = await openBadChat();
    await user.click(await screen.findByRole('link', { name: 'Investigate' }));
    expect(await screen.findByText('Investigate content')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    unmount();

    await openBadChat();
    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);
    expect(await screen.findByText('Investigate content')).toBeInTheDocument();
    consoleError.mockRestore();
  });

  it('opens the command palette from the shell control', async () => {
    const user = userEvent.setup();
    renderShell();

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    expect(screen.getByRole('combobox', { name: 'Search commands' })).toBeInTheDocument();
  });

  it('has no way to Investigate on a server without the AI features', async () => {
    const user = userEvent.setup();
    renderShell();
    await screen.findByText('Overview content');
    expect(screen.queryByRole('link', { name: 'Investigate' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    await user.type(screen.getByRole('combobox', { name: 'Search commands' }), 'investigate why');
    expect(screen.getByText('No commands match your search.')).toBeInTheDocument();
  });

  it('takes the typed question to Investigate, after the commands that match', async () => {
    aiPreview = true;
    const user = userEvent.setup();
    renderShell();
    expect(await screen.findByRole('link', { name: 'Investigate' })).toHaveAttribute(
      'href',
      `/investigate?project_id=${PRIMARY_PROJECT_ID}`
    );

    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    expect(screen.queryByRole('option', { name: /Ask Continua/ })).not.toBeInTheDocument();
    const input = screen.getByRole('combobox', { name: 'Search commands' });
    await user.type(input, 'traces');
    const matches = within(screen.getByRole('listbox')).getAllByRole('option');
    expect(matches.map((option) => option.textContent)).toEqual([
      expect.stringContaining('Go to Traces'),
      expect.stringContaining('Ask Continua: traces'),
    ]);
    await user.clear(input);
    await user.type(input, 'Why is checkout slow?{Enter}');
    expect(currentLocation()).toBe(`/investigate?project_id=${PRIMARY_PROJECT_ID}`);
    expect(screen.getByTestId('state-probe')).toHaveTextContent(
      '{"question":"Why is checkout slow?"}'
    );
  });

  it('keeps primary navigation available in the fixed sidebar on wide screens', async () => {
    setMatchMediaMatches(true);

    renderShell();

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    expect(screen.getByRole('navigation', { name: 'Primary' })).toBeInTheDocument();
    expect(screen.queryByRole('navigation', { name: 'Mobile primary' })).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Project')).not.toBeInTheDocument();
  });

  it('keeps full navigation in the drawer on mobile breakpoints', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);

    renderShell();

    expect(await screen.findByText('Overview content')).toBeInTheDocument();
    expect(screen.queryByRole('navigation', { name: 'Primary' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Open navigation' }));

    expect(screen.getByRole('navigation', { name: 'Mobile primary' })).toBeInTheDocument();
    expect(screen.getByLabelText('Project')).toHaveValue(PRIMARY_PROJECT_ID);
  });

  it('keeps the focus in the open drawer and closes it on Escape', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);

    renderShell();

    const opener = await screen.findByRole('button', { name: 'Open navigation' });
    await user.click(opener);
    const drawer = screen.getByRole('dialog', { name: 'Navigation' });
    for (let presses = 0; presses < 20; presses += 1) {
      await user.tab();
      expect(drawer).toContainElement(document.activeElement as HTMLElement);
    }

    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(opener).toHaveFocus();
  });

  it('closes the drawer on a link to the page that is open', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);
    renderShell();

    await user.click(await screen.findByRole('button', { name: 'Open navigation' }));
    await user.click(screen.getByRole('link', { name: 'Overview' }));

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('leaves the focus to the page that a link in the drawer opens', async () => {
    const user = userEvent.setup();
    setMatchMediaMatches(false);
    renderShell();

    await user.click(await screen.findByRole('button', { name: 'Open navigation' }));
    await user.click(await screen.findByTitle('Open engine health'));

    expect(await screen.findByLabelText('Question')).toHaveFocus();
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('switches the theme mode from the command palette', async () => {
    const user = userEvent.setup();
    renderShell();

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /Search or jump to/i }));
    await user.click(screen.getByRole('option', { name: /Theme: Light/ }));

    expect(document.documentElement).not.toHaveClass('dark');
    expect(window.localStorage.getItem('continua_theme_mode')).toBe('light');
  });
});
