import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// A failed trace with 400 steps whose failed step is far down the list (#629).
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_ID = 'trace-long';
const TRACE_NAME = 'Long refund trace';
const STEP_COUNT = 400;
const FAILED_STEP = 360;
const FAILED_NAME = 'refund.create';
const STEP_MS = 100;
const START_MS = Date.parse('2026-03-14T10:00:00.000Z');

const at = (ms: number) => new Date(START_MS + ms).toISOString();
const stepName = (n: number) => (n === FAILED_STEP ? FAILED_NAME : `step ${n}`);

function buildSpans(): Span[] {
  const root: Span = {
    id: 'uuid-root',
    trace_id: TRACE_ID,
    span_id: 'root',
    name: 'agent.run',
    kind: 'AGENT',
    status: 'FAILED',
    started_at: at(0),
    ended_at: at(STEP_COUNT * STEP_MS),
    latency_ms: STEP_COUNT * STEP_MS,
    has_input: false,
    has_output: false,
  };
  const steps = Array.from({ length: STEP_COUNT - 1 }, (_, index): Span => {
    const n = index + 1;
    const failed = n === FAILED_STEP;
    return {
      id: `uuid-step-${n}`,
      trace_id: TRACE_ID,
      span_id: `step-${n}`,
      parent_span_id: 'root',
      name: stepName(n),
      kind: failed ? 'TOOL' : 'CHAIN',
      status: failed ? 'FAILED' : 'COMPLETED',
      started_at: at(n * STEP_MS),
      ended_at: at(n * STEP_MS + 80),
      latency_ms: 80,
      error_message: failed ? 'Gateway timeout' : undefined,
      has_input: false,
      has_output: false,
    };
  });
  return [root, ...steps];
}

function buildEvents(spans: Span[]): TimelineEvent[] {
  return spans.map((span, index): TimelineEvent => ({
    id: `event-${index}`,
    trace_id: TRACE_ID,
    span_id: span.span_id,
    span_name: span.name,
    event_type: span.status === 'FAILED' ? 'error' : 'message',
    timestamp: span.started_at,
    source: 'explicit',
    level: span.status === 'FAILED' ? 'error' : 'info',
    message: `Event ${index} for ${span.name}`,
  }));
}

const SPANS = buildSpans();
const EVENTS = buildEvents(SPANS);
const TRACE = {
  ...TRACE_DETAIL,
  id: TRACE_ID,
  name: TRACE_NAME,
  status: 'FAILED',
  started_at: at(0),
  ended_at: at(STEP_COUNT * STEP_MS),
  error_count: 1,
};

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

async function mockLongTrace(page: Page) {
  // The shell's enter animation slides the page down a few pixels for 240 ms.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.addInitScript(() => {
    window.localStorage.setItem('continua_theme_mode', 'light');
  });
  await page.route('**/api/**', async (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname === '/api/projects') {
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
    if (pathname === `/api/traces/${TRACE_ID}`) {
      return fulfillJson(route, TRACE);
    }
    if (pathname === `/api/traces/${TRACE_ID}/spans`) {
      return fulfillJson(route, { spans: SPANS });
    }
    if (pathname === `/api/traces/${TRACE_ID}/events`) {
      return fulfillJson(route, { events: EVENTS, trace_status: 'FAILED', has_more: false });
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

async function openLongTrace(page: Page, search = '') {
  await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}${search}`);
  await expect(page.getByRole('heading', { level: 1, name: TRACE_NAME })).toBeVisible();
}

function pageScroll(page: Page) {
  return page.evaluate(() => ({
    scrollY: window.scrollY,
    overflowX: document.documentElement.scrollWidth - window.innerWidth,
    overflowY: document.documentElement.scrollHeight - window.innerHeight,
  }));
}

/** The page itself does not scroll: the header and the tabs stay on screen. */
async function expectFixedChrome(page: Page) {
  expect(await pageScroll(page)).toEqual({ scrollY: 0, overflowX: 0, overflowY: 0 });
  await expect(page.getByRole('heading', { level: 1, name: TRACE_NAME })).toBeInViewport();
  await expect(page.getByRole('tablist', { name: 'Trace detail sections' })).toBeInViewport();
}

/** The row is fully inside the scrolling list that holds it. */
async function expectInsideStepList(row: Locator) {
  await expect
    .poll(() =>
      row.evaluate((element) => {
        let pane = element.parentElement;
        while (pane && getComputedStyle(pane).overflowY !== 'auto') {
          pane = pane.parentElement;
        }
        if (!pane) {
          return false;
        }
        const rowBox = element.getBoundingClientRect();
        const paneBox = pane.getBoundingClientRect();
        return rowBox.top >= paneBox.top - 1 && rowBox.bottom <= paneBox.bottom + 1;
      })
    )
    .toBe(true);
}

const waterfallRow = (page: Page, name: string) =>
  page.getByRole('button', { name: `Select step ${name}`, exact: true });
const treeRow = (page: Page, name: string) =>
  page.getByRole('button', { name: `Select span ${name}`, exact: true });
const jumpToFailure = (page: Page) =>
  page.getByRole('region', { name: 'Failure' }).getByRole('button', { name: 'Jump to failure' });

test.describe('trace detail with a long step list', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Checks the wide layout.');
    await page.setViewportSize({ width: 1440, height: 900 });
    await mockLongTrace(page);
  });

  test('scrolls the step list in its pane and jumps to the failure', async ({ page }) => {
    await openLongTrace(page, '&span=step-1');
    const inspector = page.getByRole('complementary', { name: 'Inspector' });
    await expectFixedChrome(page);
    await expect(inspector).toBeInViewport();

    await page.getByRole('region', { name: 'Execution steps' }).hover();
    await page.mouse.wheel(0, 3000);
    await expect(waterfallRow(page, 'step 100')).toBeInViewport();
    await expectFixedChrome(page);
    await expect(inspector).toBeInViewport();

    await page.mouse.wheel(0, -6000);
    await expect(waterfallRow(page, 'step 1')).toBeInViewport();
    await jumpToFailure(page).click();
    await expect(waterfallRow(page, FAILED_NAME)).toHaveAttribute('aria-current', 'true');
    await expect(waterfallRow(page, FAILED_NAME)).toBeInViewport();
    await expect(inspector.getByText('Gateway timeout').first()).toBeInViewport();
    await expectFixedChrome(page);

    await page
      .getByRole('group', { name: 'Execution view' })
      .getByRole('button', { name: 'Tree' })
      .click();
    await expect(treeRow(page, FAILED_NAME)).toBeInViewport();
    await expectFixedChrome(page);

    await page.getByRole('list', { name: 'Span tree' }).hover();
    await page.mouse.wheel(0, -20000);
    await treeRow(page, 'step 1').click();
    await expect(treeRow(page, 'step 1')).toHaveAttribute('aria-pressed', 'true');
    await jumpToFailure(page).click();
    await expect(treeRow(page, FAILED_NAME)).toHaveAttribute('aria-pressed', 'true');
    await expect(treeRow(page, FAILED_NAME)).toBeInViewport();
    await expectFixedChrome(page);
    await expect(inspector).toBeInViewport();
  });

  test('shows a step selected from the URL in the waterfall and in the tree', async ({ page }) => {
    // A failed trace opens on its failed step.
    await openLongTrace(page);
    await expect(waterfallRow(page, FAILED_NAME)).toHaveAttribute('aria-current', 'true');
    await expect(waterfallRow(page, FAILED_NAME)).toBeInViewport();
    await expectFixedChrome(page);

    await openLongTrace(page, '&span=step-300');
    await expect(waterfallRow(page, 'step 300')).toBeInViewport();
    await expectFixedChrome(page);

    await openLongTrace(page, '&span=step-300&view=tree');
    await expect(treeRow(page, 'step 300')).toBeInViewport();
    await expectFixedChrome(page);
  });

  test('scrolls the Events and Metrics sections inside the page', async ({ page }) => {
    await openLongTrace(page, '&span=step-1');

    const sections = page.getByRole('tablist', { name: 'Trace detail sections' });
    await sections.getByRole('tab', { name: /^Events/ }).click();
    const firstEvent = page.getByText('Event 0 for agent.run', { exact: true });
    await expect(firstEvent).toBeInViewport();
    await firstEvent.hover();
    await page.mouse.wheel(0, 40000);
    await expect(
      page.getByText(`Event ${STEP_COUNT - 1} for step ${STEP_COUNT - 1}`, { exact: true })
    ).toBeInViewport();
    await expectFixedChrome(page);

    await sections.getByRole('tab', { name: 'Metrics', exact: true }).click();
    await page.getByRole('tabpanel', { name: 'Metrics' }).hover();
    await page.mouse.wheel(0, 10000);
    await expect(
      page.getByText('No reasoning decisions recorded for this trace.')
    ).toBeInViewport();
    await expectFixedChrome(page);
  });

  test('shows the failed step on Execution after Jump to failed span on Metrics', async ({ page }) => {
    await openLongTrace(page, '&tab=metrics&span=step-1');
    await page
      .getByRole('tabpanel', { name: 'Metrics' })
      .getByRole('button', { name: `Jump to failed span ${FAILED_NAME}` })
      .click();

    const search = () => new URL(page.url()).searchParams;
    await expect.poll(() => search().get('span')).toBe(`step-${FAILED_STEP}`);
    expect(search().has('tab')).toBe(false);
    await expect(
      page.getByRole('tablist', { name: 'Trace detail sections' }).getByRole('tab', { name: 'Execution' })
    ).toHaveAttribute('aria-selected', 'true');
    await expect(waterfallRow(page, FAILED_NAME)).toHaveAttribute('aria-current', 'true');
    await expectInsideStepList(waterfallRow(page, FAILED_NAME));
    await expect(
      page.getByRole('complementary', { name: 'Inspector' }).getByText('Gateway timeout').first()
    ).toBeInViewport();
    await expectFixedChrome(page);
  });

  test('keeps the revealed step inside the list in a short window', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 560 });
    await openFailedTraceAndExpectReveal(page);
    // Below the 40rem (640 px) floor the page scrolls by the difference.
    expect(await pageScroll(page)).toEqual({ scrollY: 0, overflowX: 0, overflowY: 640 - 560 });
    await expect(page.getByRole('heading', { level: 1, name: TRACE_NAME })).toBeInViewport();
    await jumpBackAndExpectReveal(page);
  });

  test('keeps the step list and the inspector on screen at medium width', async ({ page }) => {
    // The list and the inspector share the height, so the list pane is short.
    await page.setViewportSize({ width: 800, height: 1000 });
    await openFailedTraceAndExpectReveal(page);
    await jumpBackAndExpectReveal(page);
    await expect(page.getByRole('complementary', { name: 'Inspector' })).toBeInViewport();
    await expectFixedChrome(page);
  });
});

/** A failed trace opens on its failed step, inside the step list. */
async function openFailedTraceAndExpectReveal(page: Page) {
  await openLongTrace(page);
  await expect(waterfallRow(page, FAILED_NAME)).toHaveAttribute('aria-current', 'true');
  await expectInsideStepList(waterfallRow(page, FAILED_NAME));
}

/** From the last step, "Jump to failure" brings the failed step inside the step list. */
async function jumpBackAndExpectReveal(page: Page) {
  await page.getByRole('region', { name: 'Execution steps' }).hover();
  await page.mouse.wheel(0, 5000);
  const lastRow = waterfallRow(page, `step ${STEP_COUNT - 1}`);
  await expectInsideStepList(lastRow);
  await lastRow.click();
  await expect(lastRow).toHaveAttribute('aria-current', 'true');
  await jumpToFailure(page).click();
  await expect(waterfallRow(page, FAILED_NAME)).toHaveAttribute('aria-current', 'true');
  await expectInsideStepList(waterfallRow(page, FAILED_NAME));
}
