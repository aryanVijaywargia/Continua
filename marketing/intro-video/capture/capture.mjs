// Runs the sample agent against a local Continua and captures the real console.
// It writes assets/app/*.png (3x) and assets/app/rects.js (where each control is).
//
//   CONTINUA_ENDPOINT=<server url> node capture/capture.mjs <continua checkout> <server url>
//
// The checkout needs web/node_modules (for Playwright) and uv (for the Python SDK).
import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const [checkout, base] = process.argv.slice(2);
const here = path.dirname(new URL(import.meta.url).pathname);
const out = path.join(here, '../assets/app');
mkdirSync(out, { recursive: true });
const { chromium } = createRequire(path.join(checkout, 'web/package.json'))('@playwright/test');

// The child process inherits CONTINUA_ENDPOINT.
const agent = (file, ...args) =>
  execFileSync('uv', ['run', '--no-dev', 'python', path.join(here, 'demo', file), ...args], {
    cwd: path.join(checkout, 'sdks/python'),
    encoding: 'utf8',
  }).trim();

const browser = await chromium.launch();
const context = await browser.newContext({
  viewport: { width: 1440, height: 720 },
  deviceScaleFactor: 3,
  colorScheme: 'light',
});
const page = await context.newPage();
const rects = {};

async function settle() {
  await page.waitForLoadState('networkidle');
  await page.waitForTimeout(500);
}
async function open(url) {
  await page.goto(base + url);
  await settle();
}
async function shot(name, targets = {}) {
  await page.mouse.move(1439, 719);
  await page.waitForTimeout(250);
  rects[name] = {};
  for (const [key, locator] of Object.entries(targets)) {
    const b = await locator.boundingBox();
    rects[name][key] = [b.x, b.y, b.width, b.height].map((n) => Math.round(n * 10) / 10);
  }
  await page.screenshot({ path: path.join(out, `${name}.png`) });
}
const json = async (url) => (await fetch(base + url)).json();

agent('background_runs.py');
console.log(agent('support_agent.py'));
const project = (await json('/api/projects')).projects.find((p) => p.name === 'support-bot').id;
const q = `project_id=${project}`;
const [bug] = (await json(`/api/traces?${q}`)).traces;

// 1. The list, then the click on the run.
await open(`/traces?${q}`);
await shot('list', {
  failed: page.getByText('1 failed').first(),
  ok: page.getByText('OK', { exact: true }).first(),
});
await page.getByText('support_agent', { exact: true }).first().click();
await page.waitForURL(/traces\/.+/);
await settle();

// 2. The run, the failed step, and the second call.
const steps = page.getByRole('button', { name: 'Select step issue_refund' });
await shot('trace', { first: steps.nth(0), second: steps.nth(1), result: page.getByText('Done! I refunded') });
await steps.nth(0).click();
await page.waitForTimeout(500);
await shot('effect', {
  tab: page.getByRole('tab', { name: 'Error' }),
  idempotent: page.getByText('"idempotent"').first(),
});
await page.getByRole('tab', { name: 'Error' }).click();
await page.waitForTimeout(300);
await shot('error', {
  message: page.getByText('did not answer').last(),
  attempts: page.getByText('This step ran 2 times'),
});
await steps.nth(1).click();
await page.waitForTimeout(500);
const payload = page.getByRole('tab', { name: 'Payload' });
await payload.click();
await page.waitForTimeout(400);
await shot('second', {
  count: page.getByText('refunds_on_order').first(),
  total: page.getByText('total_refunded').first(),
});

// 3. The fix, and the comparison of the two runs.
console.log(agent('support_agent.py', '--fixed'));
const [fix] = (await json(`/api/traces?${q}`)).traces;
await page.setViewportSize({ width: 1440, height: 1320 });
await open(
  `/sessions/${bug.session_id}/compare?baseline_trace_id=${bug.id}&candidate_trace_id=${fix.id}&${q}`
);
const details = page.getByRole('button', { name: /details for issue_refund/ });
await shot('compare', { first: details.nth(0), second: details.nth(1) });
await details.nth(1).click();
await page.waitForTimeout(800);
const candidate = page.getByText('Open candidate span');
await shot('diff', { key: page.getByText('idempotency_key').first(), open: candidate });
await page.setViewportSize({ width: 1440, height: 720 });
await candidate.click();
await page.waitForURL(/traces\/.+/);
await settle();
await payload.click();
await page.waitForTimeout(400);
await shot('fixed', {
  count: page.getByText('refunds_on_order').first(),
  total: page.getByText('total_refunded').first(),
});

writeFileSync(path.join(out, 'rects.js'), `window.RECTS = ${JSON.stringify(rects, null, 2)};\n`);
await browser.close();
