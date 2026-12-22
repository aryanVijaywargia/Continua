import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from './App';
import {
  SESSION_ID,
  TRACE_ONE,
  buildFetchHandler,
  jsonResponse,
  readRequestUrl,
  type RequestInput,
} from './pages/testUtils';

const PRIMARY_PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const SECONDARY_PROJECT_ID = '22222222-2222-2222-2222-222222222222';
const SERVER_TOKEN = 'server-token';
const PROJECTS = [
  {
    id: PRIMARY_PROJECT_ID,
    name: 'Primary Project',
    created_at: '2026-03-15T10:00:00.000Z',
    updated_at: '2026-03-15T10:00:00.000Z',
  },
  {
    id: SECONDARY_PROJECT_ID,
    name: 'Secondary Project',
    created_at: '2026-03-14T10:00:00.000Z',
    updated_at: '2026-03-14T10:00:00.000Z',
  },
];
const ENGINE_HEALTH = {
  generated_at: '2026-03-14T10:00:00.000Z',
  projector: { lag_rows: 0, runs_catching_up: 0 },
  queues: { runs_ready: 0, activity_tasks_pending: 0, inbox_pending: 0 },
  workers: [],
  retention: { summary_only_runs: 0, journal_expired_runs: 0 },
};

interface SeenRequest {
  url: URL;
  authorization?: string;
}

let requests: SeenRequest[];
/** The token the fake server requires; null serves every request (loopback). */
let serverToken: string | null;

function fakeServer() {
  const pages = buildFetchHandler();
  return async (input: RequestInput, init?: RequestInit) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    const authorization = (init?.headers as Record<string, string> | undefined)?.Authorization;
    requests.push({ url, authorization });

    if (serverToken !== null && authorization !== `Bearer ${serverToken}`) {
      return jsonResponse({ code: 'unauthorized', message: 'A valid bearer token is required' }, 401);
    }
    if (url.pathname === '/api/projects') {
      return jsonResponse({ projects: PROJECTS });
    }
    if (url.pathname === '/v1/engine/health') {
      return jsonResponse(ENGINE_HEALTH);
    }
    return pages(input, init);
  };
}

function renderApp(path: string) {
  window.history.replaceState(null, '', path);
  return render(<App />);
}

function pageLocation(): string {
  return `${window.location.pathname}${window.location.search}`;
}

/** Every request but those that belong to no project: the project list and the coding agents. */
function pageRequests(from = 0): SeenRequest[] {
  return requests
    .slice(from)
    .filter(({ url }) => url.pathname !== '/api/projects' && !url.pathname.startsWith('/api/coding/'));
}

beforeEach(() => {
  requests = [];
  serverToken = null;
  vi.stubGlobal('fetch', vi.fn(fakeServer()));
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  window.history.replaceState(null, '', '/');
  window.sessionStorage.clear();
  window.localStorage.clear();
});

describe('App', () => {
  it('shows the traces list at / and sends no page request before the project is known (#414)', async () => {
    renderApp('/');

    expect(await screen.findByRole('heading', { name: 'Traces' })).toBeInTheDocument();
    expect(pageLocation()).toBe(`/traces?project_id=${PRIMARY_PROJECT_ID}`);
    // The start page also asks whether to open the coding agents, which belong to no project.
    expect(
      requests.map(({ url }) => url.pathname).find((path) => path !== '/api/coding/status')
    ).toBe('/api/projects');
    await waitFor(() => {
      expect(pageRequests().some((request) => request.url.pathname === '/api/traces')).toBe(true);
    });
    expect(
      pageRequests().every(
        (request) => request.url.searchParams.get('project_id') === PRIMARY_PROJECT_ID
      )
    ).toBe(true);
    expect(requests.every((request) => request.authorization === undefined)).toBe(true);
    expect(screen.queryByRole('heading', { name: 'Enter access token' })).not.toBeInTheDocument();
  });

  it('sends the project picked in the dropdown on every later request', async () => {
    const user = userEvent.setup();
    renderApp(`/traces?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    await waitFor(() => {
      expect(pageRequests().some((request) => request.url.pathname === '/v1/engine/health')).toBe(true);
    });
    const beforeSwitch = requests.length;

    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);

    await waitFor(() => {
      const paths = pageRequests(beforeSwitch).map((request) => request.url.pathname);
      expect(paths).toContain('/api/traces');
      expect(paths).toContain('/v1/engine/health');
    });
    expect(pageLocation()).toBe(`/traces?project_id=${SECONDARY_PROJECT_ID}`);
    expect(
      pageRequests(beforeSwitch).every(
        (request) => request.url.searchParams.get('project_id') === SECONDARY_PROJECT_ID
      )
    ).toBe(true);
  });

  it.each([
    [`/traces/${TRACE_ONE.id}`, '/traces', 'Traces'],
    [`/sessions/${SESSION_ID}`, '/sessions', 'Sessions'],
  ])('switching project on %s opens %s of the new project (#410)', async (detail, list, heading) => {
    const user = userEvent.setup();
    renderApp(`${detail}?project_id=${PRIMARY_PROJECT_ID}`);

    expect(await screen.findByDisplayValue('Primary Project')).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText('Active project'), SECONDARY_PROJECT_ID);

    expect(await screen.findByRole('heading', { name: heading })).toBeInTheDocument();
    expect(pageLocation()).toBe(`${list}?project_id=${SECONDARY_PROJECT_ID}`);
  });

  it('asks for the access token on a 401 and makes no further API calls', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    serverToken = SERVER_TOKEN;
    renderApp('/traces');

    expect(await screen.findByRole('heading', { name: 'Enter access token' })).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    const requestsAtPrompt = requests.length;
    expect(requests.map((request) => request.url.pathname)).toEqual(['/api/projects']);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });

    expect(requests).toHaveLength(requestsAtPrompt);
  });

  it('asks again after a wrong token and sends the right one on every request', async () => {
    const user = userEvent.setup();
    serverToken = SERVER_TOKEN;
    renderApp('/traces');

    await user.type(await screen.findByLabelText('Access token'), 'wrong-token');
    await user.click(screen.getByRole('button', { name: 'Continue' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The server did not accept that token.'
    );
    expect(window.sessionStorage.getItem('continua_access_token')).toBeNull();

    const beforeRightToken = requests.length;
    await user.type(screen.getByLabelText('Access token'), SERVER_TOKEN);
    await user.click(screen.getByRole('button', { name: 'Continue' }));

    expect(await screen.findByRole('heading', { name: 'Traces' })).toBeInTheDocument();
    await waitFor(() => {
      expect(pageRequests(beforeRightToken).some((request) => request.url.pathname === '/api/traces')).toBe(true);
    });
    expect(
      requests
        .slice(beforeRightToken)
        .every((request) => request.authorization === `Bearer ${SERVER_TOKEN}`)
    ).toBe(true);
  });

  it('shows the token screen when the server starts to refuse the polls, and polls no more', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderApp(`/traces?project_id=${PRIMARY_PROJECT_ID}`);
    expect(await screen.findByRole('heading', { name: 'Traces' })).toBeInTheDocument();

    serverToken = SERVER_TOKEN;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });

    expect(await screen.findByRole('heading', { name: 'Enter access token' })).toBeInTheDocument();
    const requestsAtPrompt = requests.length;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(requests).toHaveLength(requestsAtPrompt);
  });

  it('forgets the token from Settings and asks for it again', async () => {
    const user = userEvent.setup();
    serverToken = SERVER_TOKEN;
    window.sessionStorage.setItem('continua_access_token', SERVER_TOKEN);
    renderApp(`/settings?project_id=${PRIMARY_PROJECT_ID}`);

    await user.click(await screen.findByRole('button', { name: 'Forget token' }));

    expect(await screen.findByRole('heading', { name: 'Enter access token' })).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(window.sessionStorage.getItem('continua_access_token')).toBeNull();
  });
});
