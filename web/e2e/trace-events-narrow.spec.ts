import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// The Events tab shows the message of each log line and timeline event on a phone (#672).
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_ID = 'trace-narrow-events';
const TRACE_NAME = 'Refund trace';
const STARTED_AT = '2026-03-14T10:00:00.000Z';
const ENDED_AT = '2026-03-14T10:00:05.000Z';
const STEP_NAME = 'payments.gateway.confirm_charge_with_retry_and_backoff';
const MESSAGE = 'Charge confirmed by the payment gateway after one retry';
// One word that is wider than a phone screen.
const LONG_MESSAGE =
  'Callback https://payments.example.com/v1/charges/ch_3Nf8x2LkdjfQ9a8s7d6f5g4h3j2k1l0/confirm';

const SPANS: Span[] = [
  {
    id: 'uuid-root',
    trace_id: TRACE_ID,
    span_id: 'root',
    name: 'agent.run',
    kind: 'AGENT',
    status: 'COMPLETED',
    started_at: STARTED_AT,
    ended_at: ENDED_AT,
    latency_ms: 5000,
    has_input: false,
    has_output: false,
  },
  {
    id: 'uuid-step',
    trace_id: TRACE_ID,
    span_id: 'step',
    parent_span_id: 'root',
    name: STEP_NAME,
    kind: 'TOOL',
    status: 'COMPLETED',
    started_at: '2026-03-14T10:00:01.000Z',
    ended_at: '2026-03-14T10:00:04.000Z',
    latency_ms: 3000,
    has_input: false,
    has_output: false,
  },
];

const event = (
  id: string,
  timestamp: string,
  fields: Pick<TimelineEvent, 'event_type' | 'source'> & Partial<TimelineEvent>
): TimelineEvent => ({
  id,
  trace_id: TRACE_ID,
  span_id: 'step',
  span_name: STEP_NAME,
  timestamp,
  ...fields,
});

const EVENTS: TimelineEvent[] = [
  event('started', '2026-03-14T10:00:01.000Z', { event_type: 'span_started', source: 'synthetic' }),
  event('message', '2026-03-14T10:00:02.000Z', {
    event_type: 'message',
    source: 'explicit',
    level: 'info',
    message: MESSAGE,
  }),
  event('long', '2026-03-14T10:00:03.000Z', {
    event_type: 'log',
    source: 'explicit',
    level: 'warning',
    message: LONG_MESSAGE,
  }),
  event('completed', '2026-03-14T10:00:04.000Z', {
    event_type: 'span_completed',
    source: 'synthetic',
  }),
];

const TRACE = {
  ...TRACE_DETAIL,
  id: TRACE_ID,
  name: TRACE_NAME,
  status: 'COMPLETED',
  started_at: STARTED_AT,
  ended_at: ENDED_AT,
  error_count: 0,
};

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

async function mockTrace(page: Page) {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.route('**/api/**', async (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname === '/api/projects') {
      return fulfillJson(route, {
        projects: [
          { id: PROJECT_ID, name: 'Primary Project', created_at: STARTED_AT, updated_at: STARTED_AT },
        ],
      });
    }
    if (pathname === `/api/traces/${TRACE_ID}`) {
      return fulfillJson(route, TRACE);
    }
    if (pathname === `/api/traces/${TRACE_ID}/spans`) {
      return fulfillJson(route, { spans: SPANS });
    }
    if (pathname === `/api/traces/${TRACE_ID}/events`) {
      return fulfillJson(route, { events: EVENTS, trace_status: 'COMPLETED', has_more: false });
    }
    if (pathname.endsWith('/payload')) {
      return fulfillJson(route, {});
    }
    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
  // The shell polls engine health; keep it off the preview server.
  await page.route('**/v1/**', (route) =>
    fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404)
  );
}

async function openEvents(page: Page, view: 'logs' | 'timeline') {
  const eventsView = view === 'logs' ? '&events_view=logs' : '';
  await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}&tab=events${eventsView}`);
  return page.getByRole('tabpanel', { name: /^Events/ });
}

/** The text is on screen, at least half the screen wide, and ends inside it. */
async function expectReadable(page: Page, text: Locator) {
  await expect(text).toBeInViewport();
  const box = await text.boundingBox();
  const { width } = page.viewportSize()!;
  expect(box!.x).toBeGreaterThanOrEqual(0);
  expect(box!.width).toBeGreaterThan(width / 2);
  expect(box!.x + box!.width).toBeLessThanOrEqual(width);
}

/** Neither the page nor the list that holds the text scrolls sideways. */
async function expectNoSidewaysScroll(text: Locator) {
  const overflow = await text.evaluate((element) => {
    let pane = element.parentElement;
    while (pane && getComputedStyle(pane).overflowY !== 'auto') {
      pane = pane.parentElement;
    }
    return {
      pane: pane ? pane.scrollWidth - pane.clientWidth : 'no scrolling list',
      page: document.documentElement.scrollWidth - window.innerWidth,
    };
  });
  expect(overflow).toEqual({ pane: 0, page: 0 });
}

/** Two elements start on the same line of a row. */
async function expectSameLine(first: Locator, second: Locator) {
  const [a, b] = await Promise.all([first.boundingBox(), second.boundingBox()]);
  expect(Math.abs(a!.y - b!.y)).toBeLessThan(4);
}

test.describe('trace events on a phone', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'mobile-chromium', 'Checks the narrow layout.');
    await mockTrace(page);
  });

  test('shows the message of each log line without a sideways scroll', async ({ page }) => {
    const panel = await openEvents(page, 'logs');
    const message = panel.getByText(MESSAGE, { exact: true });
    await expectReadable(page, message);
    await expectReadable(page, panel.getByText(LONG_MESSAGE, { exact: true }));
    await expect(panel.getByRole('button', { name: STEP_NAME }).first()).toBeInViewport();
    await expectNoSidewaysScroll(message);
  });

  test('shows the message of each timeline event without a sideways scroll', async ({ page }) => {
    const panel = await openEvents(page, 'timeline');
    const message = panel.getByText(MESSAGE, { exact: true });
    await expectReadable(page, message);
    await expectReadable(page, panel.getByText(LONG_MESSAGE, { exact: true }));
    await expect(panel.getByRole('slider', { name: 'Zoom' })).toBeInViewport({ ratio: 1 });
    await expectNoSidewaysScroll(message);
    // A row is still a button that its text names.
    await expect(
      panel.getByRole('button', { name: `+2.00s log info ${STEP_NAME} ${MESSAGE}` })
    ).toBeEnabled();
  });
});

test.describe('trace events on a wide screen', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Checks the wide layouts.');
    await mockTrace(page);
  });

  for (const width of [768, 1024, 1440]) {
    test(`keeps each event on one line at ${width} px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      const pageOverflow = () =>
        page.evaluate(() => ({
          x: document.documentElement.scrollWidth - window.innerWidth,
          y: document.documentElement.scrollHeight - window.innerHeight,
        }));

      let panel = await openEvents(page, 'logs');
      let message = panel.getByText(MESSAGE, { exact: true });
      await expect(message).toBeInViewport();
      await expectSameLine(panel.getByRole('button', { name: STEP_NAME }).first(), message);
      expect(await pageOverflow()).toEqual({ x: 0, y: 0 });

      panel = await openEvents(page, 'timeline');
      message = panel.getByText(MESSAGE, { exact: true });
      await expect(panel.getByText('Message', { exact: true })).toBeVisible();
      await expect(message).toBeInViewport();
      await expectSameLine(panel.getByText('+2.00s', { exact: true }), message);
      expect(await pageOverflow()).toEqual({ x: 0, y: 0 });
    });
  }
});
