import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// The waterfall header of a running trace with no recorded step durations
// (#633): a root step and a child that starts 1 s later. Neither step has
// ended. The page clock is fixed 1m 45s after the start.
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const START_MS = Date.parse('2026-03-14T10:00:00.000Z');
const NOW_MS = START_MS + 105_000;

const at = (ms: number) => new Date(START_MS + ms).toISOString();

interface MockTrace {
  id: string;
  name: string;
  status: 'RUNNING' | 'COMPLETED';
  endedAt?: string;
  spans: Span[];
}

function step(traceId: string, overrides: Partial<Span> & Pick<Span, 'span_id' | 'name'>): Span {
  return {
    id: `uuid-${traceId}-${overrides.span_id}`,
    trace_id: traceId,
    kind: 'CHAIN',
    status: 'STARTED',
    started_at: at(0),
    has_input: false,
    has_output: false,
    ...overrides,
  };
}

const RUNNING: MockTrace = {
  id: 'trace-running',
  name: 'Running agent trace',
  status: 'RUNNING',
  spans: [
    step('trace-running', { span_id: 'root', name: 'agent.run', kind: 'AGENT' }),
    step('trace-running', {
      span_id: 'child',
      parent_span_id: 'root',
      name: 'tool_in_flight',
      kind: 'TOOL',
      started_at: at(1000),
    }),
  ],
};

// The same steps, finished, with recorded durations: the header has no badge.
const RECORDED: MockTrace = {
  id: 'trace-recorded',
  name: 'Finished agent trace',
  status: 'COMPLETED',
  endedAt: at(2000),
  spans: [
    step('trace-recorded', {
      span_id: 'root',
      name: 'agent.run',
      kind: 'AGENT',
      status: 'COMPLETED',
      ended_at: at(2000),
      latency_ms: 2000,
    }),
    step('trace-recorded', {
      span_id: 'child',
      parent_span_id: 'root',
      name: 'tool_done',
      kind: 'TOOL',
      status: 'COMPLETED',
      started_at: at(1000),
      ended_at: at(1500),
      latency_ms: 500,
    }),
  ],
};

function eventsOf(trace: MockTrace): TimelineEvent[] {
  return trace.spans.map((span, index) => ({
    id: `${trace.id}-event-${index}`,
    trace_id: trace.id,
    span_id: span.span_id,
    span_name: span.name,
    event_type: 'span_started',
    timestamp: span.started_at,
    source: 'synthetic',
    level: 'info',
  }));
}

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

async function mockTraces(page: Page, traces: MockTrace[]) {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.addInitScript(() => {
    window.localStorage.setItem('continua_theme_mode', 'light');
  });
  await page.route('**/api/**', async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname === '/api/projects') {
      return fulfillJson(route, {
        projects: [
          {
            id: PROJECT_ID,
            name: 'Primary Project',
            created_at: '2026-03-14T10:00:00.000Z',
            updated_at: '2026-03-14T10:00:00.000Z',
          },
        ],
      });
    }
    for (const trace of traces) {
      const base = `/api/traces/${trace.id}`;
      if (url.pathname === base) {
        return fulfillJson(route, {
          ...TRACE_DETAIL,
          id: trace.id,
          name: trace.name,
          status: trace.status,
          started_at: at(0),
          ended_at: trace.endedAt,
          error_count: 0,
        });
      }
      if (url.pathname === `${base}/spans`) {
        return fulfillJson(route, { spans: trace.spans });
      }
      if (url.pathname === `${base}/events`) {
        // The live poll asks for events after the cursor; nothing new arrives.
        return fulfillJson(route, {
          events: url.searchParams.has('after') ? [] : eventsOf(trace),
          trace_status: trace.status,
          has_more: false,
          poll_cursor: 'cursor-1',
        });
      }
    }
    if (url.pathname.endsWith('/payload')) {
      return fulfillJson(route, {});
    }
    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
  // The shell polls engine health; keep it off the preview server.
  await page.route('**/v1/**', (route) =>
    fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404)
  );
}

async function openTrace(page: Page, trace: MockTrace) {
  await page.goto(`/traces/${trace.id}?project_id=${PROJECT_ID}`);
  await expect(page.getByRole('heading', { level: 1, name: trace.name })).toBeVisible();
  const steps = page.getByRole('region', { name: 'Execution steps' });
  const axis = steps.getByTestId('time-axis');
  await expect(axis).toBeVisible();
  return { steps, axis, header: axis.locator('..') };
}

async function box(locator: Locator) {
  const result = await locator.boundingBox();
  if (!result) {
    throw new Error('The element has no layout box.');
  }
  return result;
}

type Box = Awaited<ReturnType<typeof box>>;

function overlaps(a: Box, b: Box) {
  return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

const VIEWPORTS = [
  { width: 1440, height: 900 },
  // The narrowest desktop layout: the inspector sits beside the steps.
  { width: 1024, height: 768 },
  // The narrowest width that shows the waterfall and its time axis.
  { width: 768, height: 1000 },
];

test.describe('waterfall time axis of a running trace', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Phones show a step list without a time axis.');
    await page.clock.setFixedTime(NOW_MS);
    await mockTraces(page, [RUNNING, RECORDED]);
  });

  for (const viewport of VIEWPORTS) {
    test(`keeps the derived badge off the time labels at ${viewport.width}x${viewport.height}`, async ({
      page,
    }) => {
      await page.setViewportSize(viewport);
      const { steps, axis, header } = await openTrace(page, RUNNING);
      const badge = steps.getByText('derived', { exact: true });
      const ticks = axis.locator(':scope > span');
      await expect(badge).toBeVisible();
      await expect(ticks).toHaveCount(5);

      const badgeBox = await box(badge);
      for (const tick of await ticks.all()) {
        const label = await tick.textContent();
        expect(overlaps(badgeBox, await box(tick)), `the badge covers ${label}`).toBe(false);
      }

      // The badge fits inside the header, and every label sits on one bottom line.
      const headerBox = await box(header);
      expect(badgeBox.y).toBeGreaterThanOrEqual(headerBox.y);
      const labels = [
        header.getByText('Step', { exact: true }),
        ticks.last(),
        header.getByText('Duration', { exact: true }),
        header.getByText('Tokens', { exact: true }),
        header.getByText('Cost', { exact: true }),
      ];
      const bottoms = await Promise.all(labels.map(async (label) => {
        const labelBox = await box(label);
        return labelBox.y + labelBox.height;
      }));
      expect(Math.max(...bottoms) - Math.min(...bottoms)).toBeLessThan(1);
      expect(Math.max(...bottoms)).toBeLessThanOrEqual(headerBox.y + headerBox.height);

      // The axis runs to the time the Duration column measures to: the root
      // step has run for 1m 45s (1.75 min), and both running bars reach the end.
      await expect(ticks).toHaveText(['0ms', '26.3s', '52.5s', '1.3m', '1.8m']);
      await expect(steps.getByText('1m 45s', { exact: true })).toBeVisible();
      const [rootBar, childBar] = await Promise.all(
        [0, 1].map((index) => box(steps.getByTestId('step-bar').nth(index)))
      );
      expect(Math.abs(childBar.x + childBar.width - (rootBar.x + rootBar.width))).toBeLessThan(1);
    });
  }

  test('keeps the header height with and without the badge', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    const running = await openTrace(page, RUNNING);
    await expect(running.steps.getByText('derived', { exact: true })).toBeVisible();
    const withBadge = await box(running.header);

    const recorded = await openTrace(page, RECORDED);
    await expect(recorded.steps.getByText('derived', { exact: true })).toHaveCount(0);
    const withoutBadge = await box(recorded.header);

    expect(withoutBadge.height).toBe(withBadge.height);
  });
});

test.describe('a quiet running trace (#668)', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Phones show a step list without a time axis.');
    // Fake timers reach the next span poll at once; the page time stays fixed between steps.
    await page.clock.install({ time: NOW_MS });
    await page.clock.setFixedTime(NOW_MS);
    await mockTraces(page, [RUNNING]);
  });

  test('moves the running steps and the axis end at the next span poll', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    const { steps, axis } = await openTrace(page, RUNNING);
    const ticks = axis.locator(':scope > span');
    const traceDuration = page.locator('dt', { hasText: /^Duration$/ }).locator('+ dd');
    await expect(steps.getByText('1m 45s', { exact: true })).toBeVisible();
    await expect(ticks.last()).toHaveText('1.8m');
    await expect(traceDuration).toHaveText('1m 45s');

    // The span poll 15 s later returns the same spans.
    await page.clock.setFixedTime(NOW_MS + 15_000);
    await page.clock.fastForward(15_000);

    await expect(steps.getByText('2m 00s', { exact: true })).toBeVisible();
    await expect(steps.getByText('1m 59s', { exact: true })).toBeVisible();
    await expect(ticks.last()).toHaveText('2.0m');
    await expect(traceDuration).toHaveText('2m 00s');
  });
});
