import { expect, test, type Locator, type Page, type Route } from '@playwright/test';
import type { Span } from '../src/api/client';
import { TRACE_DETAIL, TRACE_ONE, createSpan } from '../src/test/traceFixtures';

const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_PATH = `/traces/${TRACE_ONE.id}?project_id=${PROJECT_ID}`;

// The server stores at most 64 KB of a payload, so this is the longest value
// the inspector can get. It is prose: Chromium takes seconds to lay out one
// 64 KB run of a single character, which is a different case.
const LONG_TEXT = 'The customer asked for a refund on order 1042 after the second charge.\n'
  .repeat(1_000)
  .slice(0, 65_536);
const LONG_TRACE_DETAIL = {
  ...TRACE_DETAIL,
  status: 'COMPLETED',
  input: { blob: LONG_TEXT },
  output: {
    rows: Array.from({ length: 2_000 }, (_, index) => ({ id: index, name: `row ${index}` })),
  },
};

async function fulfillJson(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

async function mockTraceDetail(page: Page, detail: unknown, spans: Span[] = []) {
  await page.addInitScript(() => {
    window.localStorage.setItem('continua_theme_mode', 'light');
  });
  await page.route('**/v1/**', (route) =>
    fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404)
  );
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
    if (/^\/api\/traces\/[^/]+\/spans$/.test(pathname)) {
      return fulfillJson(route, { spans });
    }
    if (pathname.endsWith('/payload')) {
      return fulfillJson(route, {});
    }
    if (/^\/api\/traces\/[^/]+\/events$/.test(pathname)) {
      return fulfillJson(route, { events: [], trace_status: 'COMPLETED', has_more: false });
    }
    if (/^\/api\/traces\/[^/]+$/.test(pathname)) {
      return fulfillJson(route, detail);
    }
    return fulfillJson(route, { code: 'not_found', message: 'Resource not found' }, 404);
  });
}

// The page is only as tall as the window, so a wheel scrolls a pane, never the window.
async function expectPageToStayInWindow(page: Page, inspector: Locator) {
  expect(
    await page.evaluate(() => document.documentElement.scrollHeight <= window.innerHeight)
  ).toBe(true);
  for (const target of [inspector, page.getByRole('navigation', { name: 'Primary' })]) {
    await target.hover();
    await page.mouse.wheel(0, 5_000);
    // Let the wheel take effect before the window position is read.
    await page.evaluate(
      () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    );
  }
  expect(await page.evaluate(() => window.scrollY)).toBe(0);
  await expect(page.getByRole('heading', { level: 1, name: TRACE_DETAIL.name })).toBeInViewport();
}

test.describe('trace inspector with no step selected', () => {
  test.skip(({ isMobile }) => isMobile, 'Narrow layouts show the inspector only for a selected step.');

  test('clamps a long trace request and result', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    // The shell's enter animation slides the page down a few pixels for 240 ms.
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await mockTraceDetail(page, LONG_TRACE_DETAIL);
    await page.goto(TRACE_PATH);

    const inspector = page.getByRole('complementary', { name: 'Inspector' });
    const showRequest = inspector.getByRole('button', { name: 'Show all of the trace request' });
    const showResult = inspector.getByRole('button', { name: 'Show all of the result' });
    const resultHeading = inspector.getByRole('heading', { name: 'Result', exact: true });
    const details = inspector.getByRole('button', { name: 'Details' });

    await expect(showRequest).toHaveAttribute('aria-expanded', 'false');
    await expect(showResult).toHaveAttribute('aria-expanded', 'false');
    // Each cut value ends in a fade and a closing line.
    const edges = inspector.getByTestId('clamp-edge');
    await expect(edges).toHaveCount(2);
    await expect(edges.first()).toHaveCSS('pointer-events', 'none');
    // Result and Details stay on screen under the clamped values.
    await expect(resultHeading).toBeInViewport();
    await expect(details).toBeInViewport();

    await showRequest.focus();
    await page.keyboard.press('Enter');
    const showLess = inspector.getByRole('button', { name: 'Show less of the trace request' });
    await expect(showLess).toHaveAttribute('aria-expanded', 'true');
    // The whole value pushes Result far down.
    await expect(resultHeading).not.toBeInViewport();
    await expect(edges).toHaveCount(1);
    await expectPageToStayInWindow(page, inspector);

    await showLess.click();
    await expect(showRequest).toHaveAttribute('aria-expanded', 'false');
    await expect(resultHeading).toBeInViewport();
    await expect(details).toBeInViewport();
    await expectPageToStayInWindow(page, inspector);
  });

  test('shows a short trace request and result with no clamp control', async ({ page }) => {
    await mockTraceDetail(page, { ...TRACE_DETAIL, status: 'COMPLETED' });
    await page.goto(TRACE_PATH);

    const inspector = page.getByRole('complementary', { name: 'Inspector' });
    await expect(inspector.getByText('hello', { exact: true })).toBeVisible();
    await expect(inspector.getByText('world', { exact: true })).toBeVisible();
    await expect(inspector.getByRole('button', { name: /^Show (all|less)/ })).toHaveCount(0);
  });
});

test.describe('a step with a white-space-only name (#674)', () => {
  test.skip(({ isMobile }) => isMobile, 'Checks the wide layout.');

  test('is labeled "Unnamed step" in its row and the inspector', async ({ page }) => {
    const step = createSpan({ span_id: 'blank', name: '   ', kind: 'TOOL' });
    await mockTraceDetail(page, { ...TRACE_DETAIL, status: 'COMPLETED' }, [step]);
    await page.goto(`${TRACE_PATH}&span=${step.span_id}`);

    const row = page
      .getByRole('region', { name: 'Execution steps' })
      .getByRole('button', { name: 'Select step Unnamed step', exact: true });
    await expect(row).toHaveAttribute('aria-current', 'true');
    const heading = page
      .getByRole('complementary', { name: 'Inspector' })
      .getByRole('heading', { level: 2, name: 'Unnamed step', exact: true });
    await expect(heading).toBeVisible();
  });
});
