import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// A running trace with no recorded step durations (#633): a root step and a
// child that starts 1 s later. Neither step has ended. The page clock is fixed
// 1m 45s after the start.
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_ID = 'trace-running';
const TRACE_NAME = 'Running agent trace';
const START_MS = Date.parse('2026-03-14T10:00:00.000Z');
const NOW_MS = START_MS + 105_000;

const at = (ms: number) => new Date(START_MS + ms).toISOString();

const SPANS: Span[] = [
  {
    id: 'uuid-root',
    trace_id: TRACE_ID,
    span_id: 'root',
    name: 'agent.run',
    kind: 'AGENT',
    status: 'STARTED',
    started_at: at(0),
    has_input: false,
    has_output: false,
  },
  {
    id: 'uuid-child',
    trace_id: TRACE_ID,
    span_id: 'child',
    parent_span_id: 'root',
    name: 'tool_in_flight',
    kind: 'TOOL',
    status: 'STARTED',
    started_at: at(1000),
    has_input: false,
    has_output: false,
  },
];

const EVENTS: TimelineEvent[] = SPANS.map((span, index) => ({
  id: `event-${index}`,
  trace_id: TRACE_ID,
  span_id: span.span_id,
  span_name: span.name,
  event_type: 'span_started',
  timestamp: span.started_at,
  source: 'synthetic',
  level: 'info',
}));

const TRACE = {
  ...TRACE_DETAIL,
  id: TRACE_ID,
  name: TRACE_NAME,
  status: 'RUNNING',
  started_at: at(0),
  ended_at: undefined,
  error_count: 0,
};

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

async function mockRunningTrace(page: Page) {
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
    if (url.pathname === `/api/traces/${TRACE_ID}`) {
      return fulfillJson(route, TRACE);
    }
    if (url.pathname === `/api/traces/${TRACE_ID}/spans`) {
      return fulfillJson(route, { spans: SPANS });
    }
    if (url.pathname === `/api/traces/${TRACE_ID}/events`) {
      // The live poll asks for events after the cursor; nothing new arrives.
      const events = url.searchParams.has('after') ? [] : EVENTS;
      return fulfillJson(route, {
        events,
        trace_status: 'RUNNING',
        has_more: false,
        poll_cursor: 'cursor-1',
      });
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
    await mockRunningTrace(page);
  });

  for (const viewport of VIEWPORTS) {
    test(`keeps the derived badge off the time labels at ${viewport.width}x${viewport.height}`, async ({
      page,
    }) => {
      await page.setViewportSize(viewport);
      await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}`);
      await expect(page.getByRole('heading', { level: 1, name: TRACE_NAME })).toBeVisible();

      const steps = page.getByRole('region', { name: 'Execution steps' });
      const badge = steps.getByText('derived', { exact: true });
      const ticks = steps.getByTestId('time-axis').locator(':scope > span');
      await expect(badge).toBeVisible();
      await expect(ticks).toHaveCount(5);

      const badgeBox = await box(badge);
      for (const tick of await ticks.all()) {
        const label = await tick.textContent();
        expect(overlaps(badgeBox, await box(tick)), `the badge covers ${label}`).toBe(false);
      }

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
});
