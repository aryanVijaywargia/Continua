import {
  expect,
  test,
  type Page,
  type Request,
  type Route,
  type TestInfo,
} from '@playwright/test';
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

const E2E_OPERATOR_TOKEN = 'e2e-operator-token';
const PRIMARY_PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const SECONDARY_PROJECT_ID = '22222222-2222-2222-2222-222222222222';
const PRIMARY_PROJECT_API_KEY = 'pk_primary';
const SECONDARY_PROJECT_API_KEY = 'pk_secondary';
const RUN_LOCALLY_DOCS_URL = 'https://www.continua.in/docs/guides/installation';
const ENGINE_RUN_ID = '123e4567-e89b-12d3-a456-426614174100';
const ENGINE_TRACE_ID = 'engine-trace-1';
const QUARANTINED_ENGINE_RUN_ID = '123e4567-e89b-12d3-a456-426614174101';
const QUARANTINED_ENGINE_TRACE_ID = 'engine-trace-quarantined';
const STARTED_ENGINE_TRACE_ID = 'engine-trace-new';
const QUARANTINE_ERROR_MESSAGE =
  'expected activity_scheduled charge-card but history has timer_started timeout';

const ENGINE_HEALTH = {
  generated_at: '2026-03-14T10:00:05.000Z',
  projector: { lag_rows: 7, runs_catching_up: 2 },
  queues: {
    runs_ready: 3,
    activity_tasks_pending: 4,
    inbox_pending: 5,
  },
  workers: [
    {
      id: 'engine-worker-1',
      last_claim_at: '2026-03-14T10:00:04.000Z',
      active_leases: 2,
      expired_leases: 0,
      status: 'active',
    },
  ],
  retention: { summary_only_runs: 1, journal_expired_runs: 0 },
};

const ENGINE_TRACE = {
  ...TRACE_ONE,
  id: ENGINE_TRACE_ID,
  name: 'Checkout workflow',
  status: 'COMPLETED',
  error_count: 0,
  engine: {
    run_id: ENGINE_RUN_ID,
    definition_name: 'checkout',
    definition_version: 'v1',
    projection_state: 'up_to_date',
    instance_key: 'checkout-42',
    status: 'COMPLETED',
    pending_work: {
      pending_activity_tasks: 0,
      pending_inbox_items: 0,
    },
    created_at: '2026-03-14T10:00:00.000Z',
    updated_at: '2026-03-14T10:00:03.000Z',
    completed_at: '2026-03-14T10:00:03.000Z',
  },
};

const PUBLIC_DEMO_ENGINE_TRACES = [
  {
    ...ENGINE_TRACE,
    id: '7b1e7c28-8f55-4f8f-a9b1-d37d0e3aa202',
    name: 'darklaunch.sleep-demo',
    status: 'RUNNING',
    ended_at: undefined,
    engine: {
      ...ENGINE_TRACE.engine,
      run_id: '6c4e79af-4bc4-47b1-a6cf-2d3c44b2a202',
      definition_name: 'darklaunch.sleep-demo',
      instance_key: 'demo-approval-gate',
      status: 'WAITING',
      completed_at: undefined,
      wait_state: {
        kind: 'signal',
        signal_name: 'approval',
      },
    },
  },
  {
    ...ENGINE_TRACE,
    id: '7b1e7c28-8f55-4f8f-a9b1-d37d0e3aa201',
    name: 'darklaunch.demo',
    engine: {
      ...ENGINE_TRACE.engine,
      run_id: '6c4e79af-4bc4-47b1-a6cf-2d3c44b2a201',
      definition_name: 'darklaunch.demo',
      instance_key: 'demo-greeting-completed',
    },
  },
];

const ENGINE_TRACE_DETAIL = {
  ...TRACE_DETAIL,
  ...ENGINE_TRACE,
  trace_id: 'engine-checkout-42',
  output: { approved: true },
};

const QUARANTINED_ENGINE_TRACE = {
  ...ENGINE_TRACE,
  id: QUARANTINED_ENGINE_TRACE_ID,
  name: 'Quarantined checkout workflow',
  engine: {
    ...ENGINE_TRACE.engine,
    run_id: QUARANTINED_ENGINE_RUN_ID,
    instance_key: 'checkout-quarantined',
    status: 'QUARANTINED',
    completed_at: undefined,
    failure: {
      error_code: 'replay_mismatch',
      error_message: QUARANTINE_ERROR_MESSAGE,
      status: 'QUARANTINED',
    },
    wait_state: {
      kind: 'replay_mismatch',
      expected_type: 'activity_scheduled',
      expected_key: 'charge-card',
      actual_type: 'timer_started',
      actual_key: 'timeout',
      detail: 'replay produced a different next event',
    },
  },
};

const QUARANTINED_ENGINE_TRACE_DETAIL = {
  ...ENGINE_TRACE_DETAIL,
  ...QUARANTINED_ENGINE_TRACE,
  trace_id: 'engine-checkout-quarantined',
};

const TRACE_DETAILS = new Map([
  [TRACE_ONE.id, TRACE_DETAIL],
  [ENGINE_TRACE_ID, ENGINE_TRACE_DETAIL],
  [QUARANTINED_ENGINE_TRACE_ID, QUARANTINED_ENGINE_TRACE_DETAIL],
  [STARTED_ENGINE_TRACE_ID, { ...ENGINE_TRACE_DETAIL, id: STARTED_ENGINE_TRACE_ID }],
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

async function bootstrapOperatorSession(page: Page) {
  await page.addInitScript((operatorToken) => {
    window.localStorage.setItem('continua_api_key', operatorToken);
    window.localStorage.setItem('continua_theme_mode', 'light');
  }, E2E_OPERATOR_TOKEN);
}

async function bootstrapLocalApiKeySession(page: Page) {
  await page.addInitScript(
    ({ primaryProjectId, primaryKey, secondaryProjectId, secondaryKey }) => {
      window.localStorage.setItem('continua_api_key', primaryKey);
      window.localStorage.setItem(
        'continua_project_api_keys',
        JSON.stringify({
          [primaryProjectId]: primaryKey,
          [secondaryProjectId]: secondaryKey,
        })
      );
      window.localStorage.setItem('continua_theme_mode', 'light');
    },
    {
      primaryProjectId: PRIMARY_PROJECT_ID,
      primaryKey: PRIMARY_PROJECT_API_KEY,
      secondaryProjectId: SECONDARY_PROJECT_ID,
      secondaryKey: SECONDARY_PROJECT_API_KEY,
    }
  );
}

// Local single-user mode owns no credential at all: nothing is written to
// localStorage, so a second browser profile sees exactly the same console.
async function bootstrapLocalSingleUserSession(page: Page) {
  await page.addInitScript(() => {
    window.localStorage.setItem('continua_theme_mode', 'light');
  });
}

async function mockLocalSingleUserRoutes(page: Page) {
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());

    if (url.pathname === '/api/auth/config') {
      return fulfillJson(route, { local_mode_enabled: true });
    }

    // The whole point of the mode: no credential ever leaves the browser.
    expect(route.request().headers().authorization).toBeUndefined();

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

function expectOperatorAuthHeader(route: Route) {
  expect(route.request().headers().authorization).toBe(
    `Bearer ${E2E_OPERATOR_TOKEN}`
  );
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
        new Date(trace.ended_at).getTime() - new Date(trace.started_at).getTime() >=
        minDurationMs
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

async function mockApiRoutes(page: Page, mode: 'operator' | 'public-demo' = 'operator') {
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());

    if (url.pathname === '/api/auth/config') {
      if (mode === 'public-demo') {
        return fulfillJson(route, {
          public_demo_enabled: true,
          public_demo_label: 'Sample data',
        });
      }

      return fulfillJson(route, {});
    }

    if (mode === 'operator') {
      expectOperatorAuthHeader(route);
    }

    if (url.pathname === '/api/projects') {
      if (mode === 'public-demo') {
        return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
      }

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
      if (url.searchParams.get('engine_only') === 'true') {
        if (url.searchParams.get('engine_run_id') === ENGINE_RUN_ID) {
          return fulfillJson(route, {
            traces: [{ ...ENGINE_TRACE, id: STARTED_ENGINE_TRACE_ID }],
            total: 1,
          });
        }
        const status = url.searchParams.get('engine_run_status');
        const engineTraces =
          mode === 'public-demo'
            ? PUBLIC_DEMO_ENGINE_TRACES
            : [ENGINE_TRACE, QUARANTINED_ENGINE_TRACE];
        const traces = engineTraces.filter(
          (trace) => !status || trace.engine.status.toLowerCase() === status
        );
        return fulfillJson(route, { traces, total: traces.length });
      }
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
      return fulfillJson(
        route,
        TRACE_DETAILS.get(traceId) ?? { ...TRACE_DETAIL, id: traceId }
      );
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

async function mockLocalProjectRoutes(page: Page) {
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());

    if (url.pathname === '/api/auth/config') {
      return fulfillJson(route, {});
    }

    if (url.pathname === '/api/projects') {
      expect(route.request().headers().authorization).toBe(
        `Bearer ${PRIMARY_PROJECT_API_KEY}`
      );
      return fulfillJson(route, {
        authenticated_project_id: PRIMARY_PROJECT_ID,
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
      const isSecondary = projectId === SECONDARY_PROJECT_ID;
      expect(route.request().headers().authorization).toBe(
        `Bearer ${isSecondary ? SECONDARY_PROJECT_API_KEY : PRIMARY_PROJECT_API_KEY}`
      );
      const trace = isSecondary
        ? { ...TRACE_TWO, name: 'Secondary project trace' }
        : { ...TRACE_ONE, name: 'Primary project trace' };
      return fulfillJson(route, { traces: [trace], total: 1 });
    }

    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
}

async function mockEngineRoutes(page: Page) {
  await page.route('**/v1/engine/**', async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    expectOperatorAuthHeader(route);

    if (url.pathname === '/v1/engine/definitions' && request.method() === 'GET') {
      return fulfillJson(route, {
        definitions: [
          {
            definition_name: 'checkout',
            definition_version: 'v1',
            enabled: true,
            live: true,
            runtime_published_at: '2026-03-14T09:00:00.000Z',
            published_at: '2026-03-14T08:00:00.000Z',
          },
          {
            definition_name: 'legacy-checkout',
            definition_version: 'v0',
            enabled: true,
            live: false,
            runtime_published_at: '2026-03-01T09:00:00.000Z',
            published_at: '2026-03-01T08:00:00.000Z',
          },
        ],
      });
    }

    if (url.pathname === '/v1/engine/health' && request.method() === 'GET') {
      return fulfillJson(route, ENGINE_HEALTH);
    }

    if (/^\/v1\/engine\/instances\/[^/]+$/.test(url.pathname)) {
      return fulfillJson(route, { code: 'not_found', message: 'Instance not found' }, 404);
    }

    if (url.pathname === '/v1/engine/runs' && request.method() === 'POST') {
      expect(request.headers()['x-continua-engine-preview']).toBe('1');
      expect(request.postDataJSON()).toMatchObject({
        instance_key: 'checkout-42',
        definition_name: 'checkout',
        definition_version: 'v1',
      });
      return fulfillJson(route, {
        run_id: ENGINE_RUN_ID,
        instance_key: 'checkout-42',
        trace_id: STARTED_ENGINE_TRACE_ID,
      });
    }

    if (url.pathname === `/v1/engine/runs/${ENGINE_RUN_ID}/pending-work`) {
      return fulfillJson(route, {
        run_id: ENGINE_RUN_ID,
        current_wait: null,
        activities: [
          {
            task_id: 'activity-task-1',
            activity_key: 'charge-card',
            activity_type: 'payments.charge',
            status: 'claimed',
            available_at: '2026-03-14T10:00:01.000Z',
            attempt_count: 1,
            execution_target: 'remote',
            claimed_by: 'worker-py-1',
          },
        ],
        timers: [],
        signals: [],
        pending_activity_tasks: 1,
        pending_inbox_items: 0,
      });
    }

    if (url.pathname === `/v1/engine/runs/${QUARANTINED_ENGINE_RUN_ID}/pending-work`) {
      return fulfillJson(route, {
        run_id: QUARANTINED_ENGINE_RUN_ID,
        current_wait: QUARANTINED_ENGINE_TRACE.engine.wait_state,
        activities: [],
        timers: [],
        signals: [],
        pending_activity_tasks: 0,
        pending_inbox_items: 0,
      });
    }

    if (url.pathname === `/v1/engine/runs/${ENGINE_RUN_ID}/history`) {
      return fulfillJson(route, {
        events: [
          {
            id: 1,
            sequence_no: 1,
            event_type: 'workflow.version_marker',
            payload: { change_id: 'new-pricing', version: 2 },
            created_at: '2026-03-14T10:00:01.000Z',
          },
        ],
        has_more: false,
        expired: false,
      });
    }

    if (url.pathname === `/v1/engine/runs/${ENGINE_RUN_ID}/result`) {
      return fulfillJson(route, {
        run_id: ENGINE_RUN_ID,
        status: 'COMPLETED',
        result: { approved: true },
      });
    }

    if (
      url.pathname === '/v1/engine/projections/backfill' &&
      request.method() === 'POST'
    ) {
      expect(request.headers()['x-continua-engine-preview']).toBe('1');
      expect(request.postDataJSON()).toEqual({
        dry_run: true,
        limit: 50,
        engine_projection_state: 'summary_only',
      });
      return fulfillJson(route, {
        dry_run: true,
        limit: 50,
        eligible_count: 1,
        repair_requested_count: 0,
        skipped_count: 0,
        results: [
          {
            run_id: ENGINE_RUN_ID,
            trace_id: ENGINE_TRACE_ID,
            projection_state: 'summary_only',
            action: 'would_repair',
            reason: 'repair_requested',
          },
        ],
      });
    }

    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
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
  const screenshot = await page.screenshot({ fullPage: true, animations: 'disabled' });
  await testInfo.attach(screenshotName, {
    body: screenshot,
    contentType: 'image/png',
  });
}

async function switchProject(page: Page, testInfo: TestInfo, projectName: string) {
  if (testInfo.project.name === 'mobile-chromium') {
    await page.getByRole('button', { name: 'Open navigation' }).click();
  }
  await page.getByRole('button', { name: /^Active project:/ }).click();
  await page.getByRole('menuitemradio', { name: projectName }).click();
}

test('opens a protected route and switches the selected project', async ({ page }, testInfo) => {
  const isMobile = testInfo.project.name === 'mobile-chromium';
  if (!isMobile) {
    await page.setViewportSize({ width: 1024, height: 900 });
  }
  await bootstrapOperatorSession(page);
  await mockApiRoutes(page, 'operator');
  await page.goto('/traces');

  await expect(page.getByRole('heading', { name: 'Traces' })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`project_id=${PRIMARY_PROJECT_ID}`));

  if (isMobile) {
    await page.getByRole('button', { name: 'Open navigation' }).click();
  }
  const projectChip = page.getByRole('button', { name: /^Active project:/ });
  await expect(projectChip).toHaveAccessibleName('Active project: Primary Project');
  await projectChip.click();
  await expect(page.getByRole('menuitemradio', { name: 'Primary Project' })).toBeFocused();
  await expect(page.getByRole('menuitemradio', { name: 'Primary Project' })).toHaveAttribute(
    'aria-checked',
    'true'
  );
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('menuitemradio', { name: 'Secondary Project' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(new RegExp(`project_id=${SECONDARY_PROJECT_ID}`));

  if (isMobile) {
    await page.getByRole('button', { name: 'Open navigation' }).click();
  } else {
    await expect(projectChip).toBeFocused();
  }
  await expect(projectChip).toHaveAccessibleName('Active project: Secondary Project');
});

test('switches displayed traces with the selected project API key in local mode', async ({
  page,
}, testInfo) => {
  await bootstrapLocalApiKeySession(page);
  await mockLocalProjectRoutes(page);
  await page.goto('/traces');

  await expect(
    page.getByRole('row').filter({ hasText: 'Primary project trace' })
  ).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`project_id=${PRIMARY_PROJECT_ID}`));

  await switchProject(page, testInfo, 'Secondary Project');

  await expect(page).toHaveURL(new RegExp(`project_id=${SECONDARY_PROJECT_ID}`));
  await expect(
    page.getByRole('row').filter({ hasText: 'Secondary project trace' })
  ).toBeVisible();
  await expect(
    page.getByRole('row').filter({ hasText: 'Primary project trace' })
  ).toHaveCount(0);
  await testInfo.attach(`${testInfo.project.name}-local-project-switch`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});

test('opens the console with no API key and switches projects in local single-user mode', async ({
  page,
}, testInfo) => {
  await bootstrapLocalSingleUserSession(page);
  await mockLocalSingleUserRoutes(page);
  await page.goto('/traces');

  // No API key prompt: the server already trusts this loopback console.
  await expect(page.getByText('Enter a local project API key.')).toHaveCount(0);
  await expect(
    page.getByRole('row').filter({ hasText: 'Primary project trace' })
  ).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`project_id=${PRIMARY_PROJECT_ID}`));
  expect(
    await page.evaluate(() => window.localStorage.getItem('continua_api_key'))
  ).toBeNull();

  await switchProject(page, testInfo, 'Secondary Project');

  await expect(page).toHaveURL(new RegExp(`project_id=${SECONDARY_PROJECT_ID}`));
  await expect(
    page.getByRole('row').filter({ hasText: 'Secondary project trace' })
  ).toBeVisible();
  await expect(
    page.getByRole('row').filter({ hasText: 'Primary project trace' })
  ).toHaveCount(0);
  await testInfo.attach(`${testInfo.project.name}-local-single-user-switch`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});

// No project API key in the browser: the rotate failure has to name the missing
// project API key instead of pointing at a sign-in flow the console does not have.
test('explains a failed rotate as a missing project API key in local mode', async ({
  page,
}, testInfo) => {
  const mutationRequests: string[] = [];
  await bootstrapLocalSingleUserSession(page);
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());
    const method = route.request().method();
    if (method !== 'GET') {
      mutationRequests.push(`${method} ${url.pathname}`);
    }

    if (url.pathname === '/api/auth/config') {
      return fulfillJson(route, {});
    }

    if (method === 'GET' && url.pathname === '/api/projects') {
      return fulfillJson(route, {
        projects: [
          {
            id: PRIMARY_PROJECT_ID,
            name: 'Primary Project',
            created_at: '2026-03-14T10:00:00.000Z',
            updated_at: '2026-03-14T10:00:00.000Z',
          },
        ],
      });
    }

    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });

  await page.goto('/projects');

  await page
    .getByTestId(`project-row-${PRIMARY_PROJECT_ID}`)
    .getByRole('button', { name: 'Rotate key' })
    .click();
  const rotateDialog = page.getByRole('dialog', { name: /Rotate key for/ });
  await rotateDialog.getByRole('button', { name: 'Rotate key', exact: true }).click();

  await expect(rotateDialog.getByRole('alert')).toContainText(
    /project api key required/i
  );
  await expect(page.getByText(/sign in required/i)).toHaveCount(0);
  // The wording change must not loosen the guard: no rotate ever left the browser.
  expect(mutationRequests).toEqual([]);

  await testInfo.attach(`${testInfo.project.name}-local-rotate-missing-key`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});

// Regression guard for the wording change: with a project API key present the
// rotate still reaches the server and reveals the new key.
test('rotates a project key in local mode when an API key is present', async ({
  page,
}) => {
  await bootstrapLocalApiKeySession(page);
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());

    if (url.pathname === '/api/auth/config') {
      return fulfillJson(route, {});
    }

    const project = {
      id: PRIMARY_PROJECT_ID,
      name: 'Primary Project',
      created_at: '2026-03-14T10:00:00.000Z',
      updated_at: '2026-03-14T10:00:00.000Z',
    };

    if (url.pathname === `/api/projects/${PRIMARY_PROJECT_ID}/rotate`) {
      expect(route.request().headers().authorization).toBe(
        `Bearer ${PRIMARY_PROJECT_API_KEY}`
      );
      return fulfillJson(route, { ...project, api_key: 'pk_rotated' });
    }

    if (url.pathname === '/api/projects') {
      return fulfillJson(route, {
        authenticated_project_id: PRIMARY_PROJECT_ID,
        projects: [project],
      });
    }

    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });

  await page.goto('/projects');
  // The old Projects route now opens the Projects section of Settings.
  await expect(page).toHaveURL(
    new RegExp(`/settings\\?project_id=${PRIMARY_PROJECT_ID}#projects$`)
  );

  await page
    .getByTestId(`project-row-${PRIMARY_PROJECT_ID}`)
    .getByRole('button', { name: 'Rotate key' })
    .click();
  const rotateDialog = page.getByRole('dialog', { name: /Rotate key for/ });
  await rotateDialog.getByRole('button', { name: 'Rotate key', exact: true }).click();

  await expect(page.getByTestId('revealed-api-key')).toHaveText('pk_rotated');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('captures overview, traces, sessions, and settings shells', async ({ page }, testInfo) => {
  const prefix = testInfo.project.name;
  await bootstrapOperatorSession(page);
  await mockApiRoutes(page, 'operator');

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
  await bootstrapOperatorSession(page);
  await mockApiRoutes(page, 'operator');

  await gotoAndCapture(
    page,
    testInfo,
    `/traces/${TRACE_ONE.id}?project_id=${PRIMARY_PROJECT_ID}`,
    () =>
      isMobile
        ? expect(
            page
              .getByRole('tablist', { name: 'Trace detail sections' })
              .getByRole('tab', { name: 'Steps', exact: true })
          ).toHaveAttribute('aria-selected', 'true')
        : expect(page.getByRole('region', { name: 'Execution steps' })).toBeVisible(),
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
  await bootstrapOperatorSession(page);
  await mockApiRoutes(page, 'operator');
  await mockEngineRoutes(page);
  await page.goto(`/traces?project_id=${PRIMARY_PROJECT_ID}`);

  if (isMobile) {
    await page.getByRole('button', { name: 'Open navigation', exact: true }).click();
  }
  const navigation = page.getByRole('navigation', {
    name: isMobile ? 'Mobile primary' : 'Primary',
    exact: true,
  });
  // The engine link shows the shell's engine status once the health read lands.
  await expect(navigation.getByRole('link')).toHaveText([
    'Overview',
    'Traces',
    'Sessions',
    'Runs',
    /^Engine lagging\s*lag 7$/,
    'Settings',
  ]);

  const isEngineRunsListRequest = (request: Request, status?: string) => {
    const url = new URL(request.url());
    return (
      url.pathname === '/api/traces' &&
      url.searchParams.get('engine_only') === 'true' &&
      // Each status tab count is a limit=1 read; the list asks for a full page.
      url.searchParams.get('limit') !== '1' &&
      (status === undefined || url.searchParams.get('engine_run_status') === status)
    );
  };
  const engineRunsRequest = page.waitForRequest((request) => isEngineRunsListRequest(request));
  await navigation.getByRole('link', { name: 'Runs', exact: true }).click();
  expect(new URL((await engineRunsRequest).url()).searchParams.get('engine_only')).toBe('true');
  await expect(page).toHaveURL(
    `/engine/runs?project_id=${PRIMARY_PROJECT_ID}`
  );
  const engineRunRow = page.getByRole('row').filter({ hasText: 'checkout-42' });
  await expect(engineRunRow.getByRole('rowheader')).toContainText('checkout v1');
  await expect(engineRunRow.getByText('Completed', { exact: true })).toBeVisible();
  const quarantinedRow = page
    .getByRole('row')
    .filter({ hasText: 'checkout-quarantined' });
  await expect(quarantinedRow.getByText('Quarantined', { exact: true })).toBeVisible();
  await expect(quarantinedRow.getByText(/Replay mismatch/)).toBeVisible();

  const statusTabs = page.getByRole('tablist', { name: 'Run status' });
  const quarantinedTab = statusTabs.getByRole('tab', { name: /^Quarantined/ });
  const quarantinedRequest = page.waitForRequest((request) =>
    isEngineRunsListRequest(request, 'quarantined')
  );
  await quarantinedTab.click();
  expect(
    new URL((await quarantinedRequest).url()).searchParams.get('engine_run_status')
  ).toBe('quarantined');
  await expect(page).toHaveURL(/engine_run_status=quarantined/);
  await expect(quarantinedTab).toHaveAttribute('aria-selected', 'true');
  await expect(engineRunRow).toHaveCount(0);

  await quarantinedRow.getByRole('link', { name: /checkout-quarantined/ }).click();
  await expect(page).toHaveURL(new RegExp(`trace=${QUARANTINED_ENGINE_TRACE_ID}`));
  const runPanel = page.getByRole('complementary', { name: 'Selected run' });
  await expect(runPanel.getByText('Quarantined', { exact: true })).toBeVisible();
  await runPanel.getByRole('link', { name: 'Open trace', exact: true }).click();
  await expect(page).toHaveURL(
    new RegExp(String.raw`/traces/${QUARANTINED_ENGINE_TRACE_ID}\?project_id=${PRIMARY_PROJECT_ID}`)
  );
  await page.getByRole('tab', { name: 'Engine', exact: true }).click();
  const quarantineBanner = page
    .getByRole('heading', { name: 'Run quarantined' })
    .locator('xpath=ancestor::section[1]');
  await expect(quarantineBanner.getByText('replay_mismatch', { exact: true })).toBeVisible();
  await expect(quarantineBanner.getByText(QUARANTINE_ERROR_MESSAGE)).toBeVisible();
  await expect(
    quarantineBanner.getByText(
      'expected activity_scheduled · charge-card, got timer_started · timeout',
      { exact: true }
    )
  ).toBeVisible();
  await expect(page.getByRole('button', { name: 'Resume', exact: true })).toBeEnabled();

  const quarantineScreenshot = await page.screenshot({
    fullPage: true,
    animations: 'disabled',
  });
  await testInfo.attach(`${testInfo.project.name}-engine-quarantine`, {
    body: quarantineScreenshot,
    contentType: 'image/png',
  });

  await page.goto(`/engine/runs?project_id=${PRIMARY_PROJECT_ID}`);
  await expect(page.getByRole('heading', { name: 'Engine runs' })).toBeVisible();

  await page.getByRole('button', { name: 'Start run', exact: true }).click();
  const startForm = page
    .getByRole('heading', { name: 'Start run', exact: true })
    .locator('xpath=ancestor::form');
  await startForm.getByRole('button', { name: 'Enter manually', exact: true }).click();
  await startForm.getByLabel(/^Instance key/).fill('checkout-42');
  await startForm.getByLabel(/^Definition name/).fill('checkout');
  await startForm.getByLabel(/^Definition version/).fill('v1');
  const startRequest = page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/v1/engine/runs' &&
      request.method() === 'POST'
  );
  await startForm.getByRole('button', { name: 'Start run', exact: true }).click();
  await startRequest;
  await expect(page).toHaveURL(
    new RegExp(String.raw`/traces/${STARTED_ENGINE_TRACE_ID}\?project_id=${PRIMARY_PROJECT_ID}`)
  );

  await page.getByRole('tab', { name: 'Engine', exact: true }).click();
  await expect(page.getByRole('tab', { name: /^Overview \d+$/ })).toBeVisible();
  await expect(page.getByRole('tab', { name: /^Pending \d+$/ })).toBeVisible();
  await expect(page.getByRole('tab', { name: /^Engine history \d+$/ })).toBeVisible();
  await expect(page.getByRole('tab', { name: /^Result \d+$/ })).toBeVisible();

  await page.getByRole('tab', { name: /^Pending \d+$/ }).click();
  const pendingActivity = page
    .getByText('payments.charge · charge-card')
    .locator('xpath=ancestor::article[1]');
  await expect(pendingActivity.getByText('remote', { exact: true })).toBeVisible();
  await expect(pendingActivity.getByText('worker-py-1', { exact: true })).toBeVisible();
  await testInfo.attach(`${testInfo.project.name}-engine-pending-target`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });

  await page.getByRole('tab', { name: /^Engine history \d+$/ }).click();
  const versionMarkerRow = page
    .getByText('Version marker: new-pricing → v2')
    .locator('xpath=ancestor::div[contains(@class, "grid")][1]');
  await expect(versionMarkerRow).toBeVisible();
  await expect(versionMarkerRow.getByRole('button', { name: 'Collapse payload' })).toBeVisible();
  await testInfo.attach(`${testInfo.project.name}-engine-version-marker`, {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });

  await page.goto(`/settings?project_id=${PRIMARY_PROJECT_ID}`);
  const operationsSection = page
    .getByRole('heading', { name: 'Operations', exact: true })
    .locator('xpath=ancestor::section[1]');
  await expect(operationsSection).toBeVisible();
  await operationsSection
    .getByRole('link', { name: /^Engine projection repair/ })
    .click();
  await expect(page).toHaveURL(
    `/tools/engine-health?project_id=${PRIMARY_PROJECT_ID}#projection-repair`
  );
  const repairSection = page.getByRole('region', { name: 'Projection repair' });
  await expect(repairSection).toBeVisible();
  await expect(repairSection.getByRole('button', { name: /^Repair/ })).toHaveCount(0);
  await repairSection.getByRole('button', { name: 'Run dry run', exact: true }).click();
  await expect(repairSection.getByText(ENGINE_RUN_ID, { exact: true })).toBeVisible();
  await expect(
    repairSection.getByText('The dry run completed successfully. It found 1 repair target.')
  ).toBeVisible();

  const screenshot = await page.screenshot({ fullPage: true, animations: 'disabled' });
  await testInfo.attach(`${testInfo.project.name}-engine-projection-dry-run`, {
    body: screenshot,
    contentType: 'image/png',
  });

  await gotoAndCapture(
    page,
    testInfo,
    `/tools/engine-health?project_id=${PRIMARY_PROJECT_ID}`,
    async () => {
      await expect(
        page.getByRole('heading', { name: 'Engine health', exact: true })
      ).toBeVisible();
      await expect(page.getByText('Projector lag', { exact: true })).toBeVisible();
      await expect(page.getByText('Runs ready', { exact: true })).toBeVisible();
      await expect(page.getByText('Activity tasks pending', { exact: true })).toBeVisible();
      await expect(page.getByText('Inbox pending', { exact: true })).toBeVisible();
    },
    `${testInfo.project.name}-engine-health`
  );
});

test('starts an engine run from the live definition picker', async ({ page }, testInfo) => {
  await bootstrapOperatorSession(page);
  await mockApiRoutes(page, 'operator');
  await mockEngineRoutes(page);
  await page.goto(`/engine/runs?project_id=${PRIMARY_PROJECT_ID}`);

  await page.getByRole('button', { name: 'Start run', exact: true }).click();
  const startForm = page
    .getByRole('heading', { name: 'Start run', exact: true })
    .locator('xpath=ancestor::form');
  await startForm.getByLabel(/^Instance key/).fill('checkout-42');
  await startForm.getByRole('button', { name: 'Check', exact: true }).click();
  await expect(startForm.getByText('Instance key is available.')).toBeVisible();
  await startForm.getByLabel(/^Definition name/).selectOption('checkout');
  await startForm.getByLabel(/^Definition version/).selectOption('v1');
  await expect(
    startForm.getByRole('option', { name: /legacy-checkout.*not live/i })
  ).toHaveJSProperty('disabled', true);

  const screenshot = await page.screenshot({ fullPage: true, animations: 'disabled' });
  await testInfo.attach(`${testInfo.project.name}-engine-definition-picker`, {
    body: screenshot,
    contentType: 'image/png',
  });

  const startRequest = page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/v1/engine/runs' &&
      request.method() === 'POST'
  );
  await startForm.getByRole('button', { name: 'Start run', exact: true }).click();
  expect((await startRequest).postDataJSON()).toMatchObject({
    instance_key: 'checkout-42',
    definition_name: 'checkout',
    definition_version: 'v1',
  });
  await expect(page).toHaveURL(
    new RegExp(String.raw`/traces/${STARTED_ENGINE_TRACE_ID}\?project_id=${PRIMARY_PROJECT_ID}`)
  );
});

test('walks the public demo flow from landing through debugger reads', async ({ page }, testInfo) => {
  const isMobile = testInfo.project.name === 'mobile-chromium';
  if (!isMobile) {
    await page.setViewportSize({ width: 1024, height: 900 });
  }
  await page.addInitScript(() => {
    window.localStorage.setItem('continua_theme_mode', 'dark');
  });

  await mockApiRoutes(page, 'public-demo');

  await page.goto('/');
  await expect(page.getByRole('link', { name: 'Open Demo' }).first()).toBeVisible();
  await expect(page.getByRole('link', { name: 'Run Locally' }).first()).toHaveAttribute(
    'href',
    RUN_LOCALLY_DOCS_URL
  );

  await page.getByRole('link', { name: 'Open Demo' }).first().click();
  await expect(page).toHaveURL(/\/dashboard$/);
  await expect(page.getByText(/read-only demo/i)).toBeVisible();
  await expect(page.getByText(/sample traces/i)).toBeVisible();
  await expect(page.getByRole('link', { name: 'Run locally' })).toBeVisible();

  await page.goto('/traces');
  await expect(page.getByRole('heading', { name: 'Traces' })).toBeVisible();
  await expect(page.getByText(/Active project/)).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Settings' })).toHaveCount(0);
  await page.goto('/engine/runs');
  await expect(page.getByRole('heading', { name: 'Engine runs' })).toBeVisible();
  await expect(
    page.getByRole('row').filter({ hasText: 'demo-greeting-completed' }).getByRole('rowheader')
  ).toContainText('darklaunch.demo v1');
  await expect(
    page.getByRole('row').filter({ hasText: 'demo-approval-gate' }).getByRole('rowheader')
  ).toContainText('darklaunch.sleep-demo v1');
  await expect(page.getByText(/read-only captured runs/i)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start run' })).toHaveCount(0);

  await page.goto(`/traces/${TRACE_ONE.id}`);
  await expect(
    isMobile
      ? page
          .getByRole('tablist', { name: 'Trace detail sections' })
          .getByRole('tab', { name: 'Steps', exact: true })
      : page.getByRole('region', { name: 'Execution steps' })
  ).toBeVisible();
  if (!isMobile) {
    const executionSteps = page.getByRole('region', { name: 'Execution steps' });
    await expect(executionSteps).toBeVisible();
    await expect(executionSteps).not.toHaveCSS(
      'background-color',
      'rgb(255, 255, 255)'
    );
  }

  await page.goto(`/sessions/${SESSION_ID}`);
  await expect(page.getByRole('heading', { level: 1, name: SESSION_ONE.name })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Conversation thread' })).toBeVisible();

  await page.goto(
    `/sessions/${SESSION_ID}/compare?baseline_trace_id=${SESSION_COMPARE.baseline.id}&candidate_trace_id=${SESSION_COMPARE.candidate.id}`
  );
  await expect(page.getByRole('heading', { name: 'Step comparison' })).toBeVisible();
});


test('preserves the chosen theme from landing into the console', async ({
  page,
}, testInfo) => {
  await page.emulateMedia({ colorScheme: 'light' });
  await mockApiRoutes(page, 'public-demo');
  await page.goto('/');
  await expect(
    page.getByRole('link', { name: 'Open Demo' }).first(),
  ).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await page.evaluate(() => document.fonts.ready);
  expect(
    await page.evaluate(
      () =>
        document.fonts.check('16px "IBM Plex Sans"') &&
        document.fonts.check('600 16px "IBM Plex Sans Condensed"'),
    ),
  ).toBe(true);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
  ).toBe(true);
  await testInfo.attach('paper-landing', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });

  await page.getByRole('button', { name: 'Toggle theme', exact: true }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await testInfo.attach('graphite-landing', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
  await page.getByRole('link', { name: 'Open Demo' }).first().click();
  await expect(
    page.getByRole('heading', { name: 'Overview' }),
  ).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.reload();
  await expect(
    page.getByRole('heading', { name: 'Overview' }),
  ).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await testInfo.attach('graphite-console', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });

  await page.getByRole('button', { name: 'Toggle theme', exact: true }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await page.goto('/traces');
  await expect(
    page.getByRole('heading', { name: 'Traces', exact: true }),
  ).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
  ).toBe(true);
  await testInfo.attach('paper-traces', {
    body: await page.screenshot({ fullPage: true, animations: 'disabled' }),
    contentType: 'image/png',
  });
});
