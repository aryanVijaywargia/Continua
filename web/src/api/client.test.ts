import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ApiError,
  backfillEngineProjections,
  clearApiKey,
  deleteProject,
  fetchAPI,
  fetchRuntimeAuthConfig,
  forgetProjectApiKey,
  getFallbackProjectApiKey,
  getKnownProjectApiKey,
  rememberProjectApiKey,
  setAccessTokenProvider,
  setLocalApiKeyMode,
  setLocalSingleUserMode,
  setPublicDemoMode,
  setSelectedProjectIdProvider,
  shouldRetryQuery,
} from './client';

const PROJECT_ID = '11111111-1111-1111-1111-111111111111';

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  window.localStorage.clear();
  clearApiKey();
  setAccessTokenProvider(null);
  setPublicDemoMode(false);
  setLocalSingleUserMode(false);
  setSelectedProjectIdProvider(null);
});

afterEach(() => {
  clearApiKey();
  setAccessTokenProvider(null);
  setPublicDemoMode(false);
  setLocalSingleUserMode(false);
  setSelectedProjectIdProvider(null);
  vi.unstubAllGlobals();
});

describe('client', () => {
  it('sends bearer auth and the selected project_id on debugger requests', async () => {
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ traces: [], total: 0 }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    setAccessTokenProvider(async () => 'operator-token');
    setSelectedProjectIdProvider(() => PROJECT_ID);

    await fetchAPI('/api/traces');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const requestUrl = new URL(
      String(fetchMock.mock.calls[0]?.[0]),
      'http://localhost'
    );
    expect(requestUrl.pathname).toBe('/api/traces');
    expect(requestUrl.searchParams.get('project_id')).toBe(PROJECT_ID);
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).toMatchObject({
      'Content-Type': 'application/json',
      Authorization: 'Bearer operator-token',
    });
  });

  it('sends no Authorization header in local single-user mode', async () => {
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ traces: [], total: 0 }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    setLocalSingleUserMode(true);
    setSelectedProjectIdProvider(() => PROJECT_ID);

    await expect(fetchAPI('/api/traces')).resolves.toBeDefined();

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const requestUrl = new URL(
      String(fetchMock.mock.calls[0]?.[0]),
      'http://localhost'
    );
    expect(requestUrl.searchParams.get('project_id')).toBe(PROJECT_ID);
    const headers = (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)
      ?.headers as Record<string, string> | undefined;
    expect(headers).toBeDefined();
    expect(headers).not.toHaveProperty('Authorization');
  });

  it('sends the selected project_id on engine operator requests', async () => {
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ run_id: 'run-1' }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    setAccessTokenProvider(async () => 'operator-token');
    setSelectedProjectIdProvider(() => PROJECT_ID);

    await fetchAPI('/v1/engine/runs/run-1/pending-work');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const requestUrl = new URL(
      String(fetchMock.mock.calls[0]?.[0]),
      'http://localhost'
    );
    expect(requestUrl.pathname).toBe('/v1/engine/runs/run-1/pending-work');
    expect(requestUrl.searchParams.get('project_id')).toBe(PROJECT_ID);
  });

  it("scopes requests to the page URL's project until the shell selects one", async () => {
    fetchMock.mockResolvedValue(new Response('{}', { status: 200 }));
    setLocalSingleUserMode(true);
    window.history.replaceState(null, '', `/tools/engine-health?project_id=${PROJECT_ID}`);

    try {
      await fetchAPI('/v1/engine/health');
    } finally {
      window.history.replaceState(null, '', '/');
    }

    const requestUrl = new URL(String(fetchMock.mock.calls[0]?.[0]), 'http://localhost');
    expect(requestUrl.searchParams.get('project_id')).toBe(PROJECT_ID);
  });

  it('posts projection backfill requests with the engine preview header', async () => {
    fetchMock.mockResolvedValue(
      new Response(
        JSON.stringify({
          dry_run: true,
          limit: 50,
          eligible_count: 0,
          repair_requested_count: 0,
          skipped_count: 0,
          results: [],
        }),
        {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
          },
        }
      )
    );
    setAccessTokenProvider(async () => 'operator-token');
    setSelectedProjectIdProvider(() => PROJECT_ID);

    await backfillEngineProjections({
      dry_run: true,
      limit: 50,
      engine_projection_state: 'summary_only',
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const requestUrl = new URL(
      String(fetchMock.mock.calls[0]?.[0]),
      'http://localhost'
    );
    const init = fetchMock.mock.calls[0]?.[1] as RequestInit | undefined;
    expect(requestUrl.pathname).toBe('/v1/engine/projections/backfill');
    expect(requestUrl.searchParams.get('project_id')).toBe(PROJECT_ID);
    expect(init?.method).toBe('POST');
    expect(init?.headers).toMatchObject({
      'X-Continua-Engine-Preview': '1',
    });
    expect(JSON.parse(String(init?.body))).toEqual({
      dry_run: true,
      limit: 50,
      engine_projection_state: 'summary_only',
    });
  });

  it('loads runtime auth config from the public endpoint without debugger auth', async () => {
    fetchMock.mockResolvedValue(
      new Response(
        JSON.stringify({
          local_mode_enabled: true,
        }),
        {
          status: 200,
          headers: {
            'Content-Type': 'application/json',
          },
        }
      )
    );

    const config = await fetchRuntimeAuthConfig();

    expect(config).toEqual({
      local_mode_enabled: true,
    });
    expect(fetchMock).toHaveBeenCalledWith('/api/auth/config');
  });

  it('treats an HTML auth config response as a static landing deployment', async () => {
    fetchMock.mockResolvedValue(
      new Response('<!DOCTYPE html><html></html>', {
        status: 200,
        headers: {
          'Content-Type': 'text/html; charset=utf-8',
        },
      })
    );

    const config = await fetchRuntimeAuthConfig();

    expect(config).toEqual({
      console_available: false,
    });
  });

  it('reports missing credentials as a project API-key issue', async () => {
    const rejection = await fetchAPI('/api/traces').then(
      () => {
        throw new Error('expected fetchAPI to reject');
      },
      (error: unknown) => error
    );

    expect(rejection).toBeInstanceOf(ApiError);
    expect(rejection).toMatchObject({
      status: 401,
      code: 'api_key_required',
      message: 'Project API key required',
    } satisfies Partial<ApiError>);
    expect((rejection as ApiError).message).not.toContain('Sign in');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('reports an unresolved token as a project API-key issue', async () => {
    setAccessTokenProvider(async () => null);

    const rejection = await fetchAPI('/api/traces').then(
      () => {
        throw new Error('expected fetchAPI to reject');
      },
      (error: unknown) => error
    );

    expect(rejection).toMatchObject({
      status: 401,
      code: 'api_key_required',
      message: 'Project API key required',
    } satisfies Partial<ApiError>);
    expect((rejection as ApiError).message).not.toContain('Sign in');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('reports a credential-free project delete as a project API-key issue', async () => {
    const rejection = await deleteProject('project-to-delete').then(
      () => {
        throw new Error('expected deleteProject to reject');
      },
      (error: unknown) => error
    );

    expect(rejection).toMatchObject({
      status: 401,
      code: 'api_key_required',
      message: 'Project API key required',
    } satisfies Partial<ApiError>);
    expect((rejection as ApiError).message).not.toContain('Sign in');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('uses a stored local API key when no token provider is installed', async () => {
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ traces: [], total: 0 }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    window.localStorage.setItem('continua_api_key', 'stored-local-key');

    await fetchAPI('/api/traces');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).toMatchObject({
      'Content-Type': 'application/json',
      Authorization: 'Bearer stored-local-key',
    });
  });

  it("sends the selected project's remembered API key in local API-key mode", async () => {
    const selectedProjectId = '22222222-2222-2222-2222-222222222222';
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ traces: [], total: 0 }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    window.localStorage.setItem('continua_api_key', 'pk_A');
    rememberProjectApiKey(selectedProjectId, 'pk_B');
    setSelectedProjectIdProvider(() => selectedProjectId);
    setLocalApiKeyMode(true);

    await fetchAPI('/api/traces');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).toMatchObject({
      Authorization: 'Bearer pk_B',
    });
  });

  it('falls back to the stored API key when the selected project has no remembered key', async () => {
    const selectedProjectId = '33333333-3333-3333-3333-333333333333';
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ traces: [], total: 0 }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    window.localStorage.setItem('continua_api_key', 'pk_A');
    setSelectedProjectIdProvider(() => selectedProjectId);
    setLocalApiKeyMode(true);

    await fetchAPI('/api/traces');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).toMatchObject({
      Authorization: 'Bearer pk_A',
    });
  });

  it('allows unauthenticated demo reads when public demo mode is enabled', async () => {
    fetchMock.mockResolvedValue(
      new Response(JSON.stringify({ traces: [], total: 0 }), {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
        },
      })
    );
    setPublicDemoMode(true);

    await fetchAPI('/api/traces');

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).toMatchObject({
      'Content-Type': 'application/json',
    });
    expect(
      (fetchMock.mock.calls[0]?.[1] as RequestInit | undefined)?.headers
    ).not.toMatchObject({
      Authorization: expect.anything(),
    });
  });

  it('remembers project API keys and exposes a surviving fallback key', () => {
    rememberProjectApiKey('project-a', 'pk_project_a');
    rememberProjectApiKey('project-b', 'pk_project_b');

    expect(getKnownProjectApiKey('project-a')).toBe('pk_project_a');
    forgetProjectApiKey('project-a');
    expect(getKnownProjectApiKey('project-a')).toBeNull();
    expect(getFallbackProjectApiKey()).toBe('pk_project_b');
    expect(getFallbackProjectApiKey('pk_project_b')).toBeNull();
  });

  it('retries server and network failures but never a 4xx answer', () => {
    expect(shouldRetryQuery(0, new ApiError(404, 'not_found', 'Resource not found'))).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(400, 'invalid_request', 'Bad id'))).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(401, 'missing_api_key', 'API key required'))).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(503, 'error', 'Unavailable'))).toBe(true);
    expect(shouldRetryQuery(0, new TypeError('Failed to fetch'))).toBe(true);
    expect(shouldRetryQuery(3, new TypeError('Failed to fetch'))).toBe(false);
  });
});
