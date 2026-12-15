import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// A failed trace whose 60 steps form one chain: step N is the child of step
// N-1, and the deepest step failed after an unsafe effect (#631).
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_ID = 'trace-deep';
const TRACE_NAME = 'Deep research agent';
const DEPTH = 60;
const START_MS = Date.parse('2026-03-14T10:00:00.000Z');
const STEP_TEMPLATES: { name: string; kind: Span['kind'] }[] = [
  { name: 'research_agent.delegate', kind: 'AGENT' },
  { name: 'planner.next_step', kind: 'CHAIN' },
  { name: 'llm.chat_completion', kind: 'LLM' },
  { name: 'tool.search_documents', kind: 'TOOL' },
];

const at = (ms: number) => new Date(START_MS + ms).toISOString();
const stepName = (n: number) => `${STEP_TEMPLATES[n % STEP_TEMPLATES.length].name}.${n}`;
const DEEPEST = DEPTH - 1;
const DEEPEST_NAME = stepName(DEEPEST);

function buildSpans(): Span[] {
  return Array.from({ length: DEPTH }, (_, n): Span => ({
    id: `uuid-d-${n}`,
    trace_id: TRACE_ID,
    span_id: `d-${n}`,
    parent_span_id: n === 0 ? undefined : `d-${n - 1}`,
    name: stepName(n),
    kind: STEP_TEMPLATES[n % STEP_TEMPLATES.length].kind,
    status: n === DEEPEST ? 'FAILED' : 'COMPLETED',
    started_at: at(n * 10),
    ended_at: at(DEPTH * 20 - n * 10),
    latency_ms: DEPTH * 20 - n * 20,
    error_message: n === DEEPEST ? 'Refund API timed out after 30 s' : undefined,
    has_input: false,
    has_output: false,
  }));
}

const SPANS = buildSpans();
// A non-idempotent external call makes the retry "unsafe".
const EVENTS: TimelineEvent[] = [
  {
    id: 'event-refund-effect',
    trace_id: TRACE_ID,
    span_id: `d-${DEEPEST}`,
    span_name: DEEPEST_NAME,
    event_type: 'effect',
    timestamp: at(DEEPEST * 10 + 5),
    source: 'explicit',
    level: 'info',
    message: 'Called the refund API',
    payload: {
      effect_kind: 'api_call',
      has_external_side_effect: true,
      effect_id: 'effect-refund',
      idempotent: false,
    },
  },
];
const TRACE = {
  ...TRACE_DETAIL,
  id: TRACE_ID,
  name: TRACE_NAME,
  status: 'FAILED',
  started_at: at(0),
  ended_at: at(DEPTH * 20),
  error_count: 1,
};

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

async function mockDeepTrace(page: Page) {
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

/** The deepest step's name is on screen with at least 80 px of it shown, beside its depth. */
async function expectDeepestStepReadable(steps: Locator) {
  const name = steps.getByText(DEEPEST_NAME, { exact: true });
  await expect(name).toBeInViewport();
  const box = await name.boundingBox();
  expect(box?.width ?? 0).toBeGreaterThanOrEqual(80);
  await expect(steps.getByTitle(`Depth ${DEEPEST}`, { exact: true })).toBeVisible();
}

/** The pane that scrolls the list does not scroll sideways. */
async function expectNoSidewaysScroll(list: Locator) {
  const overflow = await list.evaluate((element) => {
    const pane = element.parentElement;
    return pane ? pane.scrollWidth - pane.clientWidth : 0;
  });
  expect(overflow).toBeLessThanOrEqual(1);
}

test.describe('trace detail with deeply nested steps', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Checks the wide layout.');
    await page.setViewportSize({ width: 1440, height: 900 });
    await mockDeepTrace(page);
  });

  test('keeps the name of the deepest failed step readable', async ({ page }) => {
    await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}&span=d-${DEEPEST}`);
    await expect(page.getByRole('heading', { level: 1, name: TRACE_NAME })).toBeVisible();
    const viewToggle = page.getByRole('group', { name: 'Execution view' });
    const waterfall = page.getByRole('region', { name: 'Execution steps' });
    const tree = page.getByRole('list', { name: 'Span tree' });

    const waterfallRow = waterfall.getByRole('button', { name: `Select step ${DEEPEST_NAME}`, exact: true });
    await expect(waterfallRow).toHaveAttribute('aria-current', 'true');
    await expect(waterfallRow).toHaveAccessibleDescription(`Depth ${DEEPEST}`);
    await expectDeepestStepReadable(waterfall);

    await viewToggle.getByRole('button', { name: 'Tree' }).click();
    const treeRow = tree.getByRole('button', { name: `Select span ${DEEPEST_NAME}`, exact: true });
    await expect(treeRow).toHaveAccessibleDescription(new RegExp(`^Depth ${DEEPEST}`));
    await expect(treeRow.getByText('Failed', { exact: true })).toBeVisible();
    await expect(treeRow.getByText('Retry unsafe', { exact: true })).toBeVisible();
    await expectDeepestStepReadable(tree);
    await expectNoSidewaysScroll(tree);

    // Both views keep the name readable in a narrow window as well. A view
    // reveals the selected step when it opens, not when the window resizes.
    await page.setViewportSize({ width: 800, height: 1000 });
    await viewToggle.getByRole('button', { name: 'Waterfall' }).click();
    await expectDeepestStepReadable(waterfall);
    await viewToggle.getByRole('button', { name: 'Tree' }).click();
    await expectDeepestStepReadable(tree);
    await expectNoSidewaysScroll(tree);
  });
});
