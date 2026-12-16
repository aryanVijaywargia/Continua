import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// The Events tab shows the message of each log line and timeline event on a phone
// and a tablet, and a long word in a message never makes the list scroll sideways (#672).
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_ID = 'trace-narrow-events';
const TRACE_NAME = 'Refund trace';
const STARTED_AT = '2026-03-14T10:00:00.000Z';
const ENDED_AT = '2026-03-14T10:00:05.000Z';
const STEP_NAME = 'payments.gateway.confirm_charge_with_retry_and_backoff';
const OPEN_STEP = `Open step ${STEP_NAME}`;
const MESSAGE = 'Charge confirmed by the payment gateway after one retry';
// One word of 172 characters: wider than the message column at 1440 px.
const LONG_MESSAGE = `Callback https://payments.example.com/v1/charges/confirm?token=${'a1b2c3d4e5'.repeat(12)}`;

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

/** Measures the text against the scrolling list that holds it, and the list and the page. */
function measure(text: Locator) {
  return text.evaluate((element) => {
    let list = element.parentElement;
    while (list && getComputedStyle(list).overflowY !== 'auto') {
      list = list.parentElement;
    }
    if (!list) {
      throw new Error('The text is not in a scrolling list.');
    }
    const box = element.getBoundingClientRect();
    const listBox = list.getBoundingClientRect();
    return {
      halfListWide: box.width > listBox.width / 2,
      insideList: box.left >= listBox.left && box.right <= listBox.right,
      listSideways: list.scrollWidth - list.clientWidth,
      pageSideways: document.documentElement.scrollWidth - window.innerWidth,
    };
  });
}

/** The text is on screen, wider than half of its list and inside it, and nothing scrolls sideways. */
async function expectReadable(text: Locator) {
  await expect(text).toBeInViewport();
  expect(await measure(text)).toEqual({
    halfListWide: true,
    insideList: true,
    listSideways: 0,
    pageSideways: 0,
  });
}

/** A text that is too wide for its line wraps: neither its list nor the page scrolls sideways. */
async function expectNoSidewaysScroll(text: Locator) {
  const { listSideways, pageSideways } = await measure(text);
  expect({ listSideways, pageSideways }).toEqual({ listSideways: 0, pageSideways: 0 });
}

/** The second element starts on the same line as the first, or on a line below it. */
async function expectLine(first: Locator, second: Locator, where: 'same' | 'below') {
  const [a, b] = await Promise.all([first.boundingBox(), second.boundingBox()]);
  if (where === 'same') {
    expect(Math.abs(a!.y - b!.y)).toBeLessThan(4);
  } else {
    expect(b!.y).toBeGreaterThanOrEqual(a!.y + a!.height);
  }
}

/** From md up the trace page takes the window height and does not scroll. */
async function expectPageFits(page: Page) {
  expect(
    await page.evaluate(() => ({
      x: document.documentElement.scrollWidth - window.innerWidth,
      y: document.documentElement.scrollHeight - window.innerHeight,
    }))
  ).toEqual({ x: 0, y: 0 });
}

// Below lg (1024 px) a row has two lines: the message is under the step.
const TWO_LINE_LAYOUTS = [
  { title: 'on a phone', project: 'mobile-chromium', viewport: undefined },
  { title: 'at 768 px', project: 'desktop-chromium', viewport: { width: 768, height: 900 } },
];

for (const layout of TWO_LINE_LAYOUTS) {
  test.describe(`trace events ${layout.title}`, () => {
    test.beforeEach(async ({ page }, testInfo) => {
      test.skip(testInfo.project.name !== layout.project, `Runs on ${layout.project}.`);
      if (layout.viewport) {
        await page.setViewportSize(layout.viewport);
      }
      await mockTrace(page);
    });

    test('shows the message of each log line under its step', async ({ page }) => {
      const panel = await openEvents(page, 'logs');
      const message = panel.getByText(MESSAGE, { exact: true });
      const step = panel.getByRole('button', { name: STEP_NAME }).first();
      await expectReadable(message);
      await expectReadable(panel.getByText(LONG_MESSAGE, { exact: true }));
      await expect(step).toBeInViewport();
      await expectLine(step, message, 'below');
      if (layout.viewport) {
        await expectPageFits(page);
      }
    });

    test('shows the message of each timeline event under its span', async ({ page }) => {
      const panel = await openEvents(page, 'timeline');
      const message = panel.getByText(MESSAGE, { exact: true });
      await expectReadable(message);
      await expectReadable(panel.getByText(LONG_MESSAGE, { exact: true }));
      await expectLine(panel.getByText('+2.00s', { exact: true }), message, 'below');
      await expect(panel.getByText('Message', { exact: true })).toBeHidden();
      await expect(panel.getByRole('slider', { name: 'Zoom' })).toBeInViewport({ ratio: 1 });
      // The step of an event is the control that opens it (#667).
      await expect(panel.getByRole('button', { name: OPEN_STEP }).first()).toBeInViewport();
      if (layout.viewport) {
        await expectPageFits(page);
      }
    });

    test('opens the step of a timeline event in the step inspector (#667)', async ({ page }) => {
      const panel = await openEvents(page, 'timeline');
      const control = panel.getByRole('button', { name: OPEN_STEP }).first();
      await control.scrollIntoViewIfNeeded();
      // The control is at least 24 px tall, and a tap at its top or bottom edge reaches it.
      const tap = await control.evaluate((element) => {
        const box = element.getBoundingClientRect();
        const reaches = (y: number) =>
          element.contains(document.elementFromPoint(box.left + box.width / 2, y));
        return { height: box.height, edgesReach: reaches(box.top + 1) && reaches(box.bottom - 1) };
      });
      expect(tap.height).toBeGreaterThanOrEqual(24);
      expect(tap.edgesReach).toBe(true);
      await control.click();

      // Narrow layouts call the Execution tab "Steps".
      const executionTab = layout.viewport ? 'Execution' : 'Steps';
      await expect(
        page
          .getByRole('tablist', { name: 'Trace detail sections' })
          .getByRole('tab', { name: executionTab })
      ).toHaveAttribute('aria-selected', 'true');
      await expect(
        page.getByRole('complementary', { name: 'Inspector' }).getByRole('heading', { name: STEP_NAME })
      ).toBeInViewport();
      const search = new URL(page.url()).searchParams;
      expect(search.get('span')).toBe('step');
      expect(search.has('tab')).toBe(false);
    });
  });
}

test.describe('trace events on a wide screen', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Checks the wide layouts.');
    await mockTrace(page);
  });

  for (const width of [1024, 1440]) {
    test(`keeps each event on one line at ${width} px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });

      let panel = await openEvents(page, 'logs');
      let message = panel.getByText(MESSAGE, { exact: true });
      await expect(message).toBeInViewport();
      await expectLine(panel.getByRole('button', { name: STEP_NAME }).first(), message, 'same');
      await expectNoSidewaysScroll(panel.getByText(LONG_MESSAGE, { exact: true }));
      await expectPageFits(page);

      panel = await openEvents(page, 'timeline');
      message = panel.getByText(MESSAGE, { exact: true });
      await expect(panel.getByText('Message', { exact: true })).toBeVisible();
      await expect(message).toBeInViewport();
      await expectLine(panel.getByText('+2.00s', { exact: true }), message, 'same');
      await expectNoSidewaysScroll(panel.getByText(LONG_MESSAGE, { exact: true }));
      await expectPageFits(page);
    });
  }
});
