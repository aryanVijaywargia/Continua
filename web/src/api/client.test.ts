import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  backfillEngineProjections,
  fetchAPI,
  fetchProjects,
  forgetAccessToken,
  getAccessToken,
  onUnauthorized,
  setAccessToken,
  shouldRetryQuery,
} from './client';

const PROJECT_ID = '11111111-1111-1111-1111-111111111111';

let fetchMock: ReturnType<typeof vi.fn>;

function jsonResponse(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function unauthorized(): Response {
  return jsonResponse({ code: 'unauthorized', message: 'A valid bearer token is required' }, 401);
}

function requestUrl(call = 0): URL {
  return new URL(String(fetchMock.mock.calls[call]?.[0]), 'http://localhost');
}

function requestHeaders(call = 0): Record<string, string> {
  return (fetchMock.mock.calls[call]?.[1] as RequestInit).headers as Record<string, string>;
}

beforeEach(() => {
  fetchMock = vi.fn(async () => jsonResponse({}));
  vi.stubGlobal('fetch', fetchMock);
  window.sessionStorage.clear();
  window.history.replaceState(null, '', `/traces?project_id=${PROJECT_ID}`);
});

afterEach(() => {
  window.sessionStorage.clear();
  window.history.replaceState(null, '', '/');
  vi.unstubAllGlobals();
});

describe('client', () => {
  it("scopes debugger and engine requests to the page URL's project", async () => {
    await fetchAPI('/api/traces');
    await fetchAPI('/v1/engine/runs/run-1/pending-work');
    await fetchAPI('/v1/gates/gate-1/decision');

    expect(requestUrl(0).pathname).toBe('/api/traces');
    expect(requestUrl(0).searchParams.get('project_id')).toBe(PROJECT_ID);
    expect(requestUrl(1).pathname).toBe('/v1/engine/runs/run-1/pending-work');
    expect(requestUrl(1).searchParams.get('project_id')).toBe(PROJECT_ID);
    expect(requestUrl(2).pathname).toBe('/v1/gates/gate-1/decision');
    expect(requestUrl(2).searchParams.get('project_id')).toBe(PROJECT_ID);
  });

  it('keeps a project_id the request names itself', async () => {
    const otherProjectId = '22222222-2222-2222-2222-222222222222';

    await fetchAPI(`/api/traces/trace-1?project_id=${otherProjectId}`);

    expect(requestUrl().searchParams.getAll('project_id')).toEqual([otherProjectId]);
  });

  it('follows the page URL when the project changes', async () => {
    const otherProjectId = '22222222-2222-2222-2222-222222222222';
    await fetchAPI('/v1/engine/health');

    window.history.replaceState(null, '', `/traces?project_id=${otherProjectId}`);
    await fetchAPI('/v1/engine/health');

    expect(requestUrl(0).searchParams.get('project_id')).toBe(PROJECT_ID);
    expect(requestUrl(1).searchParams.get('project_id')).toBe(otherProjectId);
  });

  it('does not scope the project list, which a deleted project_id would break', async () => {
    fetchMock.mockResolvedValue(jsonResponse({ projects: [] }));

    await fetchProjects();

    expect(requestUrl().pathname).toBe('/api/projects');
    expect(requestUrl().searchParams.has('project_id')).toBe(false);
  });

  it('posts projection backfill requests for the page project', async () => {
    await backfillEngineProjections({
      dry_run: true,
      limit: 50,
      engine_projection_state: 'summary_only',
    });

    const init = fetchMock.mock.calls[0]?.[1] as RequestInit | undefined;
    expect(requestUrl().pathname).toBe('/v1/engine/projections/backfill');
    expect(requestUrl().searchParams.get('project_id')).toBe(PROJECT_ID);
    expect(init?.method).toBe('POST');
    expect(JSON.parse(String(init?.body))).toEqual({
      dry_run: true,
      limit: 50,
      engine_projection_state: 'summary_only',
    });
  });

  it('refuses a path that leaves this origin, so the token never goes off-site', async () => {
    setAccessToken('server-token');

    await expect(fetchAPI('//elsewhere.example/api/traces')).rejects.toThrow(
      'API path leaves this origin: //elsewhere.example/api/traces'
    );
    await expect(fetchAPI('https://elsewhere.example/api/traces')).rejects.toThrow(
      'API path leaves this origin'
    );

    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('sends no Authorization header without an access token', async () => {
    await fetchAPI('/api/traces');

    expect(requestHeaders()).toEqual({ 'Content-Type': 'application/json' });
  });

  it('sends the access token as a bearer on every request once set', async () => {
    setAccessToken('  server-token  ');

    await fetchAPI('/api/traces');
    await fetchAPI('/v1/engine/health');
    await fetchProjects();

    expect(getAccessToken()).toBe('server-token');
    expect(fetchMock).toHaveBeenCalledTimes(3);
    for (const call of [0, 1, 2]) {
      expect(requestHeaders(call)).toMatchObject({ Authorization: 'Bearer server-token' });
    }
  });

  it('reports a 401 without a token as a missing token', async () => {
    const listener = vi.fn();
    const unsubscribe = onUnauthorized(listener);
    fetchMock.mockResolvedValue(unauthorized());

    await expect(fetchAPI('/api/traces')).rejects.toMatchObject({
      status: 401,
      code: 'unauthorized',
    });

    expect(listener.mock.calls).toEqual([[false]]);
    unsubscribe();
  });

  it('drops a token the server rejects and reports it as rejected', async () => {
    const listener = vi.fn();
    const unsubscribe = onUnauthorized(listener);
    setAccessToken('wrong-token');
    fetchMock.mockResolvedValue(unauthorized());

    await expect(fetchAPI('/api/traces')).rejects.toBeInstanceOf(ApiError);

    expect(listener.mock.calls).toEqual([[true]]);
    expect(getAccessToken()).toBeNull();
    unsubscribe();
  });

  it('ignores a 401 for a token the user has replaced since the request went out', async () => {
    const listener = vi.fn();
    const unsubscribe = onUnauthorized(listener);
    setAccessToken('old-token');
    let answer: (response: Response) => void = () => {};
    fetchMock.mockReturnValue(new Promise<Response>((resolve) => (answer = resolve)));

    const request = fetchAPI('/api/traces');
    setAccessToken('new-token');
    answer(unauthorized());
    await expect(request).rejects.toBeInstanceOf(ApiError);

    expect(listener).not.toHaveBeenCalled();
    expect(getAccessToken()).toBe('new-token');
    unsubscribe();
  });

  it('forgets the token and tells the listeners the console has none', () => {
    const listener = vi.fn();
    const unsubscribe = onUnauthorized(listener);
    setAccessToken('server-token');

    forgetAccessToken();

    expect(getAccessToken()).toBeNull();
    expect(listener.mock.calls).toEqual([[false]]);
    unsubscribe();
  });

  it('stops calling a listener after it unsubscribes', async () => {
    const listener = vi.fn();
    onUnauthorized(listener)();
    fetchMock.mockResolvedValue(unauthorized());

    await expect(fetchAPI('/api/traces')).rejects.toBeInstanceOf(ApiError);

    expect(listener).not.toHaveBeenCalled();
  });

  it('retries server and network failures but never a 4xx answer', () => {
    expect(shouldRetryQuery(0, new ApiError(404, 'not_found', 'Resource not found'))).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(400, 'invalid_request', 'Bad id'))).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(401, 'unauthorized', 'A valid bearer token is required'))).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(503, 'error', 'Unavailable'))).toBe(true);
    expect(shouldRetryQuery(0, new ApiError(501, 'engine_unavailable', 'Go workflows need Postgres'))).toBe(false);
    expect(shouldRetryQuery(0, new TypeError('Failed to fetch'))).toBe(true);
    expect(shouldRetryQuery(3, new TypeError('Failed to fetch'))).toBe(false);
  });

  it('keeps the code, message and detail of a JSON error answer', async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({ code: 'comparison_too_large', message: 'Too many spans', detail: { max_spans: 5 } }, 422)
    );

    await expect(fetchAPI('/api/traces')).rejects.toMatchObject({
      status: 422,
      code: 'comparison_too_large',
      message: 'Too many spans',
      detail: { max_spans: 5 },
    });
  });

  it('reports the text of a plain-text error answer, trimmed and limited', async () => {
    const reason = "Invalid format for parameter id: error unmarshaling 'not-a-uuid' text as *uuid.UUID";
    fetchMock.mockResolvedValueOnce(
      new Response(`${reason}\n`, { status: 400, headers: { 'Content-Type': 'text/plain' } })
    );
    fetchMock.mockResolvedValueOnce(
      new Response('x'.repeat(500), { status: 500, headers: { 'Content-Type': 'text/plain' } })
    );

    await expect(fetchAPI('/api/traces/not-a-uuid')).rejects.toMatchObject({
      status: 400,
      message: reason,
    });
    await expect(fetchAPI('/api/traces')).rejects.toMatchObject({
      status: 500,
      message: `${'x'.repeat(200)}…`,
    });
  });

  it('reports the status of an error answer with no text or an HTML page', async () => {
    fetchMock.mockResolvedValueOnce(new Response('', { status: 502, statusText: 'Bad Gateway' }));
    fetchMock.mockResolvedValueOnce(
      new Response('<html><body>Proxy error</body></html>', {
        status: 503,
        headers: { 'Content-Type': 'text/html' },
      })
    );

    await expect(fetchAPI('/api/traces')).rejects.toMatchObject({
      status: 502,
      message: 'HTTP 502 Bad Gateway',
    });
    await expect(fetchAPI('/api/traces')).rejects.toMatchObject({
      status: 503,
      message: 'HTTP 503',
    });
  });
});
