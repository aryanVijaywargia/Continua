import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// A trace whose 60 steps form one chain: step N is the child of step N-1 (#631).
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
const DEEPEST_NAME = stepName(DEPTH - 1);

function buildSpans(): Span[] {
  return Array.from({ length: DEPTH }, (_, n): Span => ({
    id: `uuid-d-${n}`,
    trace_id: TRACE_ID,
    span_id: `d-${n}`,
    parent_span_id: n === 0 ? undefined : `d-${n - 1}`,
    name: stepName(n),
    kind: STEP_TEMPLATES[n % STEP_TEMPLATES.length].kind,
    status: 'COMPLETED',
    started_at: at(n * 10),
    ended_at: at(DEPTH * 20 - n * 10),
    latency_ms: DEPTH * 20 - n * 20,
    has_input: false,
    has_output: false,
  }));
}

const SPANS = buildSpans();
const TRACE = {
  ...TRACE_DETAIL,
  id: TRACE_ID,
  name: TRACE_NAME,
  status: 'COMPLETED',
  started_at: at(0),
  ended_at: at(DEPTH * 20),
  error_count: 0,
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
      return fulfillJson(route, { events: [], trace_status: 'COMPLETED', has_more: false });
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

/** The name is on screen and at least `minWidth` px of it is not cut away. */
async function expectReadableName(name: Locator, minWidth: number) {
  await expect(name).toBeInViewport();
  const box = await name.boundingBox();
  expect(box?.width ?? 0).toBeGreaterThanOrEqual(minWidth);
}

test.describe('trace detail with deeply nested steps', () => {
  test.beforeEach(async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'desktop-chromium', 'Checks the wide layout.');
    await page.setViewportSize({ width: 1440, height: 900 });
    await mockDeepTrace(page);
  });

  test('keeps the name of the deepest step readable', async ({ page }) => {
    await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}&span=d-${DEPTH - 1}`);
    await expect(page.getByRole('heading', { level: 1, name: TRACE_NAME })).toBeVisible();

    const waterfall = page.getByRole('region', { name: 'Execution steps' });
    const deepestRow = waterfall.getByRole('button', { name: `Select step ${DEEPEST_NAME}`, exact: true });
    await expect(deepestRow).toHaveAttribute('aria-current', 'true');
    await expectReadableName(waterfall.getByText(DEEPEST_NAME, { exact: true }), 80);
    await expect(waterfall.getByTitle(`Depth ${DEPTH - 1}`, { exact: true })).toBeVisible();

    await page
      .getByRole('group', { name: 'Execution view' })
      .getByRole('button', { name: 'Tree' })
      .click();
    const tree = page.getByRole('list', { name: 'Span tree' });
    await expectReadableName(tree.getByText(DEEPEST_NAME, { exact: true }), 80);

    // The waterfall keeps the name readable in a narrow window as well.
    await page.setViewportSize({ width: 800, height: 1000 });
    await page
      .getByRole('group', { name: 'Execution view' })
      .getByRole('button', { name: 'Waterfall' })
      .click();
    await expectReadableName(waterfall.getByText(DEEPEST_NAME, { exact: true }), 80);
  });
});
