import { readFile } from 'node:fs/promises';
import { expect, test, type Download, type Page, type Route } from '@playwright/test';
import type { Span, TimelineEvent } from '../src/api/client';
import { TRACE_DETAIL } from '../src/test/traceFixtures';

// A trace whose timeline request answers 500 until the test lets it load (#656).
const PROJECT_ID = '11111111-1111-1111-1111-111111111111';
const TRACE_ID = 'trace-events';
const TRACE_NAME = 'Refund trace';
const EVENT_COUNT = 40;
const STARTED_AT = '2026-03-14T10:00:00.000Z';
const ENDED_AT = '2026-03-14T10:00:05.000Z';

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
];
const EVENTS = Array.from(
  { length: EVENT_COUNT },
  (_, index): TimelineEvent => ({
    id: `event-${index}`,
    trace_id: TRACE_ID,
    span_id: 'root',
    span_name: 'agent.run',
    event_type: 'message',
    timestamp: STARTED_AT,
    source: 'explicit',
    level: 'info',
    message: `Event ${index}`,
  })
);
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

async function mockTrace(page: Page, timeline: { failing: boolean }) {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.route('**/api/**', async (route) => {
    const { pathname } = new URL(route.request().url());
    if (pathname === '/api/projects') {
      return fulfillJson(route, {
        projects: [
          {
            id: PROJECT_ID,
            name: 'Primary Project',
            created_at: STARTED_AT,
            updated_at: STARTED_AT,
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
      return timeline.failing
        ? fulfillJson(route, { code: 'internal', message: 'boom' }, 500)
        : fulfillJson(route, { events: EVENTS, trace_status: 'COMPLETED', has_more: false });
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

test('shows the events load error with Retry, and Retry loads the events', async ({ page }) => {
  const timeline = { failing: true };
  await mockTrace(page, timeline);
  // A fake clock that still runs in real time, so the test can skip the retry backoff.
  await page.clock.install();
  await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}&tab=events`);

  const eventsTab = page
    .getByRole('tablist', { name: 'Trace detail sections' })
    .getByRole('tab', { name: /^Events/ });
  const panel = page.getByRole('tabpanel', { name: /^Events/ });
  const alert = panel.getByRole('alert');

  // The console tries a failed request three more times. Until then the events are loading.
  await expect(panel.getByText('Loading events...')).toBeVisible();
  await expect(eventsTab).toHaveAccessibleName('Events');

  // Each retry sets its timer only after the previous request failed, so one
  // run of the clock fires one retry. Run it until all retries have failed.
  await expect(async () => {
    await page.clock.runFor(4_000);
    await expect(alert).toContainText('Error loading events: boom', { timeout: 200 });
  }).toPass({ timeout: 10_000 });
  await expect(alert).toBeInViewport();
  await expect(eventsTab).toHaveAccessibleName('Events');
  await expect(panel.getByText(/No events recorded/)).toHaveCount(0);

  await page.getByRole('button', { name: 'Logs and errors' }).click();
  await expect(alert).toContainText('Error loading events: boom');
  await expect(panel.getByText(/No explicit log events/)).toHaveCount(0);

  timeline.failing = false;
  await alert.getByRole('button', { name: 'Retry' }).click();

  // The log filter shows only when log lines loaded. (At phone width the Logs
  // grid leaves no room for the message column, so the line itself is not checked as visible.)
  await expect(panel.getByRole('searchbox', { name: 'Filter logs' })).toBeVisible();
  await expect(panel.getByText('Event 0', { exact: true })).toBeAttached();
  await expect(eventsTab).toHaveAccessibleName(`Events ${EVENT_COUNT}`);
  await expect(alert).toHaveCount(0);
});

test('Export JSON writes no empty timeline when the events do not load (#673)', async ({ page }) => {
  const timeline = { failing: true };
  await mockTrace(page, timeline);
  await page.clock.install();
  await page.goto(`/traces/${TRACE_ID}?project_id=${PROJECT_ID}`);
  const downloads: Download[] = [];
  page.on('download', (download) => downloads.push(download));

  // The first load is still retrying: the export waits for it.
  const exportButton = page.getByRole('button', { name: 'Export JSON' });
  await exportButton.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Exporting…' })).toHaveAttribute(
    'aria-disabled',
    'true'
  );

  const exportAlert = page.getByRole('alert').filter({ hasText: 'Not exported' });
  await expect(async () => {
    await page.clock.runFor(4_000);
    await expect(exportAlert).toContainText('Not exported. Error loading events: boom', {
      timeout: 200,
    });
  }).toPass({ timeout: 10_000 });
  expect(downloads).toHaveLength(0);
  // The button stayed enabled while it waited, so keyboard focus stayed on it.
  await expect(exportButton).toBeFocused();

  timeline.failing = false;
  const download = page.waitForEvent('download');
  await page.keyboard.press('Enter');
  const file = JSON.parse(await readFile(await (await download).path(), 'utf8'));

  expect(file.timeline).toHaveLength(EVENT_COUNT);
  expect(downloads).toHaveLength(1);
  await expect(exportAlert).toHaveCount(0);
});
