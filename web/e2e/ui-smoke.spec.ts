import { expect, test, type Page, type Request, type Route, type TestInfo } from '@playwright/test';
import {
  OTHER_SESSION_ID,
  SESSION_COMPARE,
  SESSION_ID,
  SESSION_NARRATIVE,
  SESSION_ONE,
  SESSION_TWO,
  TRACE_DETAIL,
  TRACE_ONE,
  TRACE_THREE,
  TRACE_TWO,
  RUNNING_SESSION_NARRATIVE,
} from '../src/test/traceFixtures';

const PRIMARY_PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const SECONDARY_PROJECT_ID = '22222222-2222-2222-2222-222222222222';
const RUN_ID = '33333333-3333-4333-8333-333333333333';

/** One run of the engine: a read that completed and a write whose result did not come. */
const RUN = {
  id: RUN_ID,
  project_id: PRIMARY_PROJECT_ID,
  origin: 'gateway',
  name: 'release-agent',
  status: 'running',
  mode: 'live',
  replay_released: false,
  trace_id: TRACE_ONE.id,
  created_at: '2026-03-14T10:00:00.000Z',
  updated_at: '2026-03-14T10:00:02.000Z',
};
const RUN_DETAIL = {
  ...RUN,
  gates: [],
  steps: [
    ['get_issue', 'read', 'completed'],
    ['merge_pull_request', 'write', 'in_doubt'],
  ].map(([tool, effect, status], index) => ({
    run_id: RUN_ID,
    seq: index + 1,
    step_key: `github/${tool}:${index}#1`,
    kind: 'mcp',
    server: 'github',
    tool,
    effect,
    status,
    is_error: false,
    attempt: 1,
    diverged: false,
    undo_state: 'none',
    span_id: `run-span-${index + 1}`,
    started_at: '2026-03-14T10:00:01.000Z',
    ended_at: status === 'completed' ? '2026-03-14T10:00:02.000Z' : undefined,
  })),
};

const TRACE_DETAILS = new Map([
  [TRACE_ONE.id, TRACE_DETAIL],
  [
    TRACE_TWO.id,
    {
      ...TRACE_DETAIL,
      ...TRACE_TWO,
      trace_id: 'external-trace-latency',
      user_id: 'user-456',
      tags: ['latency'],
      input: { prompt: 'latency check' },
      output: { answer: 'running' },
    },
  ],
  [
    TRACE_THREE.id,
    {
      ...TRACE_DETAIL,
      ...TRACE_THREE,
      trace_id: 'external-trace-alpha',
      user_id: 'user-123',
      tags: ['alpha'],
      input: { prompt: 'alpha' },
      output: { answer: 'complete' },
    },
  ],
]);

const ALL_TRACES = [TRACE_ONE, TRACE_TWO, TRACE_THREE];
const TRACE_SPANS = {
  spans: [
    {
      id: 'span-root',
      trace_id: TRACE_ONE.id,
      span_id: 'root',
      name: 'Checkout root',
      kind: 'CHAIN',
      status: 'FAILED',
      started_at: TRACE_ONE.started_at,
      ended_at: TRACE_ONE.ended_at,
      latency_ms: 2000,
      tokens_in: 120,
      tokens_out: 80,
      cost_usd: 0.12,
      metadata: { phase: 'checkout' },
    },
    {
      id: 'span-tool',
      trace_id: TRACE_ONE.id,
      span_id: 'tool-call',
      parent_span_id: 'root',
      name: 'Checkout tool',
      kind: 'TOOL',
      status: 'FAILED',
      started_at: '2026-03-14T10:00:01.000Z',
      ended_at: '2026-03-14T10:00:02.000Z',
      latency_ms: 1000,
      error_message: 'Gateway timeout',
      metadata: { tool: 'charge-card' },
    },
  ],
};
const TRACE_TIMELINE = {
  events: [
    {
      id: 'timeline-error',
      trace_id: TRACE_ONE.id,
      span_id: 'tool-call',
      span_name: 'Checkout tool',
      event_type: 'error',
      timestamp: '2026-03-14T10:00:02.000Z',
      source: 'explicit',
      level: 'error',
      message: 'Gateway timeout',
      payload: { code: 'gateway_timeout' },
    },
  ],
  trace_status: 'FAILED',
  has_more: false,
};

const ACCESS_TOKEN = 'server-access-token';

// The console keeps only the theme in localStorage; it stores no credential.
async function bootstrapConsole(page: Page) {
  await page.addInitScript(() => {
    window.localStorage.setItem('continua_theme_mode', 'light');
  });
}

// A server that binds a non-loopback address: every API route answers 401
// unless the request carries the access token (#536). Pages stay open.
async function requireAccessToken(page: Page) {
  const guard = async (route: Route) => {
    if (route.request().headers().authorization !== `Bearer ${ACCESS_TOKEN}`) {
      return fulfillJson(
        route,
        { code: 'unauthorized', message: 'A valid bearer token is required' },
        401
      );
    }
    return route.fallback();
  };
  // Playwright runs the newest matching handler first, so the guard answers
  // before the data mocks that the test registered earlier.
  await page.route('**/api/**', guard);
  await page.route('**/v1/**', guard);
}

function isApiRequest(request: Request) {
  const { pathname } = new URL(request.url());
  return pathname.startsWith('/api/') || pathname.startsWith('/v1/');
}

async function mockLoopbackRoutes(page: Page) {
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());

    // A loopback server needs no credential, so none leaves the browser.
    expectNoCredential(route);

    if (url.pathname === '/api/projects') {
      return fulfillJson(route, {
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
      });
    }

    if (url.pathname === '/api/traces') {
      const projectId = url.searchParams.get('project_id');
      if (!projectId) {
        // Mirror the server: with no bound project, project_id is the only
        // thing that scopes the read, so an unscoped read is rejected.
        return fulfillJson(
          route,
          { code: 'missing_project_id', message: 'project_id is required' },
          400
        );
      }
      const isSecondary = projectId === SECONDARY_PROJECT_ID;
      const trace = isSecondary
        ? { ...TRACE_TWO, name: 'Secondary project trace' }
        : { ...TRACE_ONE, name: 'Primary project trace' };
      return fulfillJson(route, { traces: [trace], total: 1 });
    }

    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
}

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({
    status,
    contentType: 'application/json',
    body: JSON.stringify(data),
  });
}

// Without a stored token the console sends no credential; with one it sends
// exactly that token.
function expectNoCredential(route: Route, token?: string) {
  expect(route.request().headers().authorization).toBe(token ? `Bearer ${token}` : undefined);
}

function filterTraces(url: URL) {
  let traces = [...ALL_TRACES];
  const sessionId = url.searchParams.get('session_id');
  const status = url.searchParams.get('status');
  const q = url.searchParams.get('q')?.toLowerCase();
  const userId = url.searchParams.get('user_id');
  const hasErrors = url.searchParams.get('has_errors') === 'true';
  const minDurationMs = Number(url.searchParams.get('min_duration_ms') ?? '');

  if (sessionId) {
    traces = traces.filter((trace) => trace.session_id === sessionId);
  }

  if (status) {
    traces = traces.filter((trace) => trace.status.toLowerCase() === status);
  }

  if (q) {
    traces = traces.filter((trace) => {
      const detail = TRACE_DETAILS.get(trace.id);
      return (
        trace.name.toLowerCase().includes(q) ||
        detail?.user_id?.toLowerCase().includes(q) ||
        trace.session_external_id?.toLowerCase().includes(q)
      );
    });
  }

  if (userId) {
    traces = traces.filter((trace) => TRACE_DETAILS.get(trace.id)?.user_id === userId);
  }

  if (hasErrors) {
    traces = traces.filter((trace) => (trace.error_count ?? 0) > 0);
  }

  if (!Number.isNaN(minDurationMs) && minDurationMs > 0) {
    traces = traces.filter((trace) => {
      if (!trace.ended_at) {
        return false;
      }

      return (
        new Date(trace.ended_at).getTime() - new Date(trace.started_at).getTime() >= minDurationMs
      );
    });
  }

  const offset = Number(url.searchParams.get('offset') ?? '0');
  const limit = Number(url.searchParams.get('limit') ?? '20');

  return {
    total: traces.length,
    traces: traces.slice(offset, offset + limit),
  };
}

function filterSessions(url: URL) {
  let sessions = [SESSION_ONE, SESSION_TWO];
  const q = url.searchParams.get('q')?.toLowerCase();
  const userId = url.searchParams.get('user_id');

  if (q) {
    sessions = sessions.filter(
      (session) =>
        session.external_id.toLowerCase().includes(q) ||
        session.name?.toLowerCase().includes(q) ||
        session.user_id?.toLowerCase().includes(q)
    );
  }

  if (userId) {
    sessions = sessions.filter((session) => session.user_id === userId);
  }

  const offset = Number(url.searchParams.get('offset') ?? '0');
  const limit = Number(url.searchParams.get('limit') ?? '20');

  return {
    total: sessions.length,
    sessions: sessions.slice(offset, offset + limit),
  };
}

async function mockApiRoutes(page: Page, token?: string) {
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());
    expectNoCredential(route, token);

    if (url.pathname === '/api/projects') {
      return fulfillJson(route, {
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
      });
    }

    if (url.pathname === '/api/traces') {
      return fulfillJson(route, filterTraces(url));
    }

    if (/^\/api\/traces\/[^/]+\/spans$/.test(url.pathname)) {
      return fulfillJson(route, TRACE_SPANS);
    }

    if (/^\/api\/traces\/[^/]+\/events$/.test(url.pathname)) {
      return fulfillJson(route, TRACE_TIMELINE);
    }

    if (/^\/api\/traces\/[^/]+$/.test(url.pathname)) {
      const traceId = url.pathname.split('/').at(-1) ?? '';
      return fulfillJson(route, TRACE_DETAILS.get(traceId) ?? { ...TRACE_DETAIL, id: traceId });
    }

    if (url.pathname === '/api/sessions') {
      return fulfillJson(route, filterSessions(url));
    }

    if (/^\/api\/sessions\/[^/]+\/narrative$/.test(url.pathname)) {
      const sessionId = url.pathname.split('/').at(-2);
      return fulfillJson(
        route,
        sessionId === SESSION_ID ? SESSION_NARRATIVE : RUNNING_SESSION_NARRATIVE
      );
    }

    if (/^\/api\/sessions\/[^/]+\/compare$/.test(url.pathname)) {
      return fulfillJson(route, SESSION_COMPARE);
    }

    if (/^\/api\/sessions\/[^/]+$/.test(url.pathname)) {
      const sessionId = url.pathname.split('/').at(-1);
      if (sessionId === SESSION_ID) {
        return fulfillJson(route, SESSION_ONE);
      }
      if (sessionId === OTHER_SESSION_ID) {
        return fulfillJson(route, SESSION_TWO);
      }
      return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
    }

    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
}

async function mockRunRoutes(page: Page, token?: string) {
  await page.route(/\/v1\/runs(\/|\?|$)/, async (route) => {
    const { pathname, searchParams } = new URL(route.request().url());
    expectNoCredential(route, token);
    if (pathname === '/v1/runs') {
      const status = searchParams.get('status');
      const runs =
        !searchParams.has('source_run_id') && (!status || status === RUN.status) ? [RUN] : [];
      return fulfillJson(route, { runs, total: runs.length });
    }
    return pathname === `/v1/runs/${RUN_ID}`
      ? fulfillJson(route, RUN_DETAIL)
      : fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
}

async function gotoAndCapture(
  page: Page,
  testInfo: TestInfo,
  path: string,
  waitFor: () => Promise<unknown>,
  screenshotName: string
) {
  await page.goto(path);
  await waitFor();
  await page.evaluate(async () => {
    if ('fonts' in document) {
      await document.fonts.ready;
    }
  });
  const screenshot = await page.screenshot({
    fullPage: true,
    animations: 'disabled',
  });
  await testInfo.attach(screenshotName, {
    body: screenshot,
    contentType: 'image/png',
  });
}

function expectTraceDetail(page: Page, isMobile: boolean) {
  return isMobile
    ? expect(
        page
          .getByRole('tablist', { name: 'Trace detail sections' })
          .getByRole('tab', { name: 'Steps', exact: true })
      ).toHaveAttribute('aria-selected', 'true')
    : expect(page.getByRole('region', { name: 'Execution steps' })).toBeVisible();
}

async function pickProject(page: Page, isMobile: boolean, projectId: string) {
  if (isMobile) {
    await page.getByRole('button', { name: 'Open navigation' }).click();
    await page.getByRole('combobox', { name: 'Project' }).selectOption(projectId);
    return;
  }
  await page.getByLabel('Active project').selectOption(projectId);
}

test('opens the traces list at / and switches the selected project', async ({ page }, testInfo) => {
  const isMobile = testInfo.project.name === 'mobile-chromium';
  if (!isMobile) {
    await page.setViewportSize({ width: 1024, height: 900 });
  }
  await bootstrapConsole(page);
  await mockApiRoutes(page);
  await page.goto('/');

  await expect(page.getByRole('heading', { name: 'Traces' })).toBeVisible();
  await expect(page).toHaveURL(`/traces?project_id=${PRIMARY_PROJECT_ID}`);

  if (isMobile) {
    await page.getByRole('button', { name: 'Open navigation' }).click();
    const projectSwitcher = page.getByRole('combobox', { name: 'Project' });
    await expect(projectSwitcher).toBeVisible();
    await expect(projectSwitcher).toHaveValue(PRIMARY_PROJECT_ID);
    await projectSwitcher.selectOption(SECONDARY_PROJECT_ID);
    await expect(page).toHaveURL(new RegExp(`project_id=${SECONDARY_PROJECT_ID}`));
    await page.getByRole('button', { name: 'Open navigation' }).click();
    await expect(page.getByRole('combobox', { name: 'Project' })).toHaveValue(SECONDARY_PROJECT_ID);
    return;
  }

  const projectSwitcher = page.getByLabel('Active project');
  await expect(projectSwitcher).toBeVisible();
  await expect(projectSwitcher).toHaveValue(PRIMARY_PROJECT_ID);
  await projectSwitcher.selectOption(SECONDARY_PROJECT_ID);
  await expect(page).toHaveURL(new RegExp(`project_id=${SECONDARY_PROJECT_ID}`));
  await expect(projectSwitcher).toHaveValue(SECONDARY_PROJECT_ID);
});

test('switching project on a detail page opens that list in the new project', async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === 'mobile-chromium';
  await bootstrapConsole(page);
  await mockApiRoutes(page);

  await page.goto(`/traces/${TRACE_ONE.id}?project_id=${PRIMARY_PROJECT_ID}`);
  await expectTraceDetail(page, isMobile);
  await pickProject(page, isMobile, SECONDARY_PROJECT_ID);
  await expect(page).toHaveURL(`/traces?project_id=${SECONDARY_PROJECT_ID}`);
  await expect(page.getByRole('heading', { name: 'Traces' })).toBeVisible();

  await page.goto(`/sessions/${SESSION_ID}?project_id=${PRIMARY_PROJECT_ID}`);
  await expect(page.getByRole('heading', { level: 1, name: SESSION_ONE.name })).toBeVisible();
  await pickProject(page, isMobile, SECONDARY_PROJECT_ID);
  await expect(page).toHaveURL(`/sessions?project_id=${SECONDARY_PROJECT_ID}`);
  await expect(page.getByRole('heading', { name: 'Sessions' })).toBeVisible();
});

test('opens the console with no credential on a loopback server and switches projects', async ({
  page,
}, testInfo) => {
  await bootstrapConsole(page);
  await mockLoopbackRoutes(page);
  await page.goto('/traces');

  // No token prompt: the server trusts this loopback console.
  await expect(page.getByRole('heading', { name: 'Enter access token' })).toHaveCount(0);
  await expect(page.getByRole('row').filter({ hasText: 'Primary project trace' })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`project_id=${PRIMARY_PROJECT_ID}`));
  expect(
    await page.evaluate(() => window.sessionStorage.getItem('continua_access_token'))
  ).toBeNull();

  await pickProject(page, testInfo.project.name === 'mobile-chromium', SECONDARY_PROJECT_ID);

  await expect(page).toHaveURL(new RegExp(`project_id=${SECONDARY_PROJECT_ID}`));
  await expect(page.getByRole('row').filter({ hasText: 'Secondary project trace' })).toBeVisible();
  await expect(page.getByRole('row').filter({ hasText: 'Primary project trace' })).toHaveCount(0);
  await testInfo.attach(`${testInfo.project.name}-loopback-switch`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});

test('asks for the access token and makes no further API calls without it', async ({
  page,
}, testInfo) => {
  await page.clock.install();
  await bootstrapConsole(page);
  await mockApiRoutes(page, ACCESS_TOKEN);
  await mockRunRoutes(page, ACCESS_TOKEN);
  await requireAccessToken(page);
  const apiRequests: string[] = [];
  page.on('request', (request) => {
    if (isApiRequest(request)) {
      apiRequests.push(new URL(request.url()).pathname);
    }
  });

  await page.goto('/traces');

  await expect(page.getByRole('heading', { name: 'Enter access token' })).toBeVisible();
  await expect(page.getByLabel('Access token')).toBeFocused();
  await expect(page.getByRole('button', { name: 'Continue' })).toBeDisabled();
  expect(apiRequests).toEqual(['/api/projects']);

  // The trace list polls every few seconds once a page is up.
  await page.clock.runFor(60_000);
  expect(apiRequests).toEqual(['/api/projects']);
  await testInfo.attach(`${testInfo.project.name}-access-token`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});

test('uses every page with the right access token and asks again after a wrong one', async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === 'mobile-chromium';
  await bootstrapConsole(page);
  await mockApiRoutes(page, ACCESS_TOKEN);
  await mockRunRoutes(page, ACCESS_TOKEN);
  await requireAccessToken(page);
  const credentials = new Set<string | undefined>();
  let deniedRequests = 0;
  page.on('request', (request) => {
    if (isApiRequest(request)) {
      credentials.add(request.headers().authorization);
    }
  });
  page.on('response', (response) => {
    if (isApiRequest(response.request()) && response.status() === 401) {
      deniedRequests += 1;
    }
  });

  await page.goto(`/dashboard?project_id=${PRIMARY_PROJECT_ID}`);
  await page.getByLabel('Access token').fill('wrong-token');
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('alert')).toHaveText('The server did not accept that token.');
  await page.getByLabel('Access token').fill(ACCESS_TOKEN);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible();
  const deniedBeforePages = deniedRequests;
  credentials.clear();

  const pages: Array<[string, () => Promise<unknown>]> = [
    [
      `/traces?project_id=${PRIMARY_PROJECT_ID}`,
      () => expect(page.getByRole('heading', { name: 'Traces' })).toBeVisible(),
    ],
    [
      `/traces/${TRACE_ONE.id}?project_id=${PRIMARY_PROJECT_ID}`,
      () => expectTraceDetail(page, isMobile),
    ],
    [
      `/sessions?project_id=${PRIMARY_PROJECT_ID}`,
      () => expect(page.getByRole('heading', { name: 'Sessions' })).toBeVisible(),
    ],
    [
      `/sessions/${SESSION_ID}?project_id=${PRIMARY_PROJECT_ID}`,
      () => expect(page.getByRole('heading', { level: 1, name: SESSION_ONE.name })).toBeVisible(),
    ],
    [
      `/sessions/${SESSION_ID}/compare?project_id=${PRIMARY_PROJECT_ID}&baseline_trace_id=${SESSION_COMPARE.baseline.id}&candidate_trace_id=${SESSION_COMPARE.candidate.id}`,
      () => expect(page.getByRole('heading', { name: 'Step comparison' })).toBeVisible(),
    ],
    [
      `/engine/runs?project_id=${PRIMARY_PROJECT_ID}`,
      () => expect(page.getByRole('row').filter({ hasText: 'release-agent' })).toBeVisible(),
    ],
    [
      `/settings?project_id=${PRIMARY_PROJECT_ID}`,
      () => expect(page.getByRole('button', { name: 'Forget token' })).toBeVisible(),
    ],
  ];
  // A full page load keeps the token: the tab's sessionStorage holds it.
  for (const [path, pageIsReady] of pages) {
    await page.goto(path);
    await pageIsReady();
    await expect(page.getByRole('heading', { name: 'Enter access token' })).toHaveCount(0);
  }
  expect(deniedRequests).toBe(deniedBeforePages);
  expect([...credentials]).toEqual([`Bearer ${ACCESS_TOKEN}`]);

  await page.getByRole('button', { name: 'Forget token' }).click();
  await expect(page.getByRole('heading', { name: 'Enter access token' })).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  if (!isMobile) {
    await testInfo.attach('desktop-forget-token', {
      body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
      contentType: 'image/png',
    });
  }
});

test('captures overview, traces, sessions, and settings shells', async ({ page }, testInfo) => {
  const prefix = testInfo.project.name;
  await bootstrapConsole(page);
  await mockApiRoutes(page);

  await gotoAndCapture(
    page,
    testInfo,
    `/dashboard?project_id=${PRIMARY_PROJECT_ID}`,
    () => expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible(),
    `${prefix}-overview`
  );

  await gotoAndCapture(
    page,
    testInfo,
    `/traces?project_id=${PRIMARY_PROJECT_ID}`,
    () => expect(page.getByRole('heading', { name: 'Traces' })).toBeVisible(),
    `${prefix}-traces`
  );

  await gotoAndCapture(
    page,
    testInfo,
    `/sessions?project_id=${PRIMARY_PROJECT_ID}`,
    () => expect(page.getByRole('heading', { name: 'Sessions' })).toBeVisible(),
    `${prefix}-sessions`
  );

  await gotoAndCapture(
    page,
    testInfo,
    `/settings?project_id=${PRIMARY_PROJECT_ID}`,
    () => expect(page.getByRole('heading', { name: 'Settings' })).toBeVisible(),
    `${prefix}-settings`
  );
});

test('captures trace, session, and compare workspaces', async ({ page }, testInfo) => {
  const prefix = testInfo.project.name;
  const isMobile = testInfo.project.name === 'mobile-chromium';
  await bootstrapConsole(page);
  await mockApiRoutes(page);

  await gotoAndCapture(
    page,
    testInfo,
    `/traces/${TRACE_ONE.id}?project_id=${PRIMARY_PROJECT_ID}`,
    () => expectTraceDetail(page, isMobile),
    `${prefix}-trace-detail`
  );

  await gotoAndCapture(
    page,
    testInfo,
    `/sessions/${SESSION_ID}?project_id=${PRIMARY_PROJECT_ID}`,
    async () => {
      await expect(page.getByRole('heading', { level: 1, name: SESSION_ONE.name })).toBeVisible();
      await expect(page.getByRole('region', { name: 'Conversation thread' })).toBeVisible();
    },
    `${prefix}-session-detail`
  );

  await gotoAndCapture(
    page,
    testInfo,
    `/sessions/${SESSION_ID}/compare?project_id=${PRIMARY_PROJECT_ID}&baseline_trace_id=${SESSION_COMPARE.baseline.id}&candidate_trace_id=${SESSION_COMPARE.candidate.id}`,
    () => expect(page.getByRole('heading', { name: 'Step comparison' })).toBeVisible(),
    `${prefix}-session-compare`
  );
});

test('covers the engine runs console smoke flows', async ({ page }, testInfo) => {
  const isMobile = testInfo.project.name === 'mobile-chromium';
  await bootstrapConsole(page);
  await mockApiRoutes(page);
  await mockRunRoutes(page);
  await page.goto(`/traces?project_id=${PRIMARY_PROJECT_ID}`);

  if (isMobile) {
    await page.getByRole('button', { name: 'Open navigation', exact: true }).click();
  }
  const navigation = page.getByRole('navigation', {
    name: isMobile ? 'Mobile primary' : 'Primary',
    exact: true,
  });
  await expect(navigation.getByRole('link')).toHaveText([
    'Overview',
    'Traces',
    'Sessions',
    'Runs',
    'Approvals',
    'Policy',
    'Settings',
  ]);

  await navigation.getByRole('link', { name: 'Runs', exact: true }).click();
  await expect(page).toHaveURL(`/engine/runs?project_id=${PRIMARY_PROJECT_ID}`);
  const runRow = page.getByRole('row').filter({ hasText: 'release-agent' });
  await expect(runRow).toBeVisible();

  const statusTabs = page.getByRole('tablist', { name: 'Run status' });
  await statusTabs.getByRole('tab', { name: /^Failed/ }).click();
  await expect(page).toHaveURL(/status=failed/);
  await expect(runRow).toHaveCount(0);
  await statusTabs.getByRole('tab', { name: /^All/ }).click();

  await runRow.getByRole('link', { name: /release-agent/ }).click();
  await expect(page).toHaveURL(new RegExp(`run=${RUN_ID}`));
  const runPanel = page.getByRole('complementary', { name: 'Selected run' });
  const steps = runPanel.getByRole('list', { name: 'Run steps' });
  await expect(steps.getByRole('link')).toHaveCount(2);
  await expect(steps.getByText('In doubt', { exact: true })).toBeVisible();
  await testInfo.attach(`${testInfo.project.name}-engine-run`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});

test('keeps the focus in a dialog, also while its buttons are disabled', async ({ page }) => {
  const providers = [{ name: 'mistral', base_url: 'https://api.mistral.ai/v1', needs_key: true }];
  await bootstrapConsole(page);
  await mockApiRoutes(page);
  await page.route(/\/api\/health(\?|$)/, (route) =>
    fulfillJson(route, { status: 'ok', version: 'test', ai: true })
  );
  await page.route(/\/api\/ai\/providers(\?|$)/, (route) =>
    fulfillJson(route, {
      providers,
      keys: [
        {
          provider: 'mistral',
          server: '',
          api_key: { set: true, source: 'keychain', last4: 'a1b2' },
          chat: false,
          semantic: false,
        },
      ],
      env_chat_key: false,
      sign_ins: [],
      sign_in_here: false,
    })
  );
  // The page asks for the providers after both forms have their settings.
  await page.route(/\/api\/ai\/settings(\?|$)/, (route) =>
    fulfillJson(route, {
      provider: '',
      base_url: '',
      model: '',
      fast_model: '',
      from_env: [],
      api_key: { set: false },
      redact: true,
      remote_host: '',
      consent_required: false,
      daily_token_cap: 2000000,
      trace_runs: false,
      providers,
    })
  );
  await page.route(/\/api\/ai\/semantic(\?|$)/, (route) =>
    fulfillJson(route, {
      supported: true,
      enabled: false,
      provider: '',
      base_url: '',
      model: '',
      key_set: false,
      remote_host: '',
      consent_required: false,
      daily_token_cap: 2000000,
      tokens_today: 0,
      providers: [],
      index: {
        stored: false,
        documents: 0,
        skipped_documents: 0,
        coverage: 0,
        remaining_documents: 0,
        remaining_tokens: 0,
      },
    })
  );
  let answerRemove = () => {};
  await page.route(/\/api\/ai\/providers\/mistral\/key/, async (route) => {
    await new Promise<void>((resolve) => (answerRemove = resolve));
    await fulfillJson(route, { code: 'conflict', message: 'The keychain is locked.' }, 409);
  });
  await page.goto(`/settings?project_id=${PRIMARY_PROJECT_ID}`);
  const opener = page.getByRole('button', { name: 'Remove Mistral key' });
  await opener.click();
  const dialog = page.getByRole('dialog', { name: 'Remove the Mistral key?' });
  const cancel = dialog.getByRole('button', { name: 'Cancel', exact: true });
  const remove = dialog.getByRole('button', { name: /^Remov/ });
  await expect(cancel).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await expect(remove).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(cancel).toBeFocused();

  await remove.click();
  await expect(cancel).toBeDisabled();
  await page.keyboard.press('Tab');
  await expect(remove).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await expect(remove).toBeFocused();

  answerRemove();
  await expect(cancel).toBeEnabled();
  await page.keyboard.press('Tab');
  await expect(cancel).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
});

test('closes the trace context on a click beside it and gives the focus back', async ({
  page,
}, testInfo) => {
  test.skip(testInfo.project.name === 'mobile-chromium', 'The sheet leaves no room beside it.');
  await bootstrapConsole(page);
  await mockApiRoutes(page);
  await page.goto(`/traces/${TRACE_ONE.id}?project_id=${PRIMARY_PROJECT_ID}`);
  const opener = page.getByRole('button', {
    name: 'Trace Context',
    exact: true,
  });
  await opener.click();
  const dialog = page.getByRole('dialog', { name: 'Trace context' });
  await expect(dialog).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
});

test('keeps the chosen theme across console reloads', async ({ page }, testInfo) => {
  await page.emulateMedia({ colorScheme: 'light' });
  await mockApiRoutes(page);
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Traces', exact: true })).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await page.evaluate(() => document.fonts.ready);
  expect(
    await page.evaluate(
      () =>
        document.fonts.check('16px "IBM Plex Sans"') &&
        document.fonts.check('600 16px "IBM Plex Sans Condensed"')
    )
  ).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(
    true
  );
  await testInfo.attach('paper-traces', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });

  await page.getByRole('button', { name: 'Theme: System', exact: true }).click();
  await page.getByRole('menuitemradio', { name: 'Dark' }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Traces', exact: true })).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await expect(page.getByRole('button', { name: 'Theme: Dark', exact: true })).toBeVisible();
  await testInfo.attach('graphite-traces', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});
