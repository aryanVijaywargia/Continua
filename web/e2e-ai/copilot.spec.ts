import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

// The scripted model (internal/ai/fake_model.go) picks its answer by a word of the question.
const MODEL = { provider: 'openai', base_url: 'http://127.0.0.1:9/v1', model: 'scripted' };
const FAILED_TRACE = 'incident_triage_agent';
const FAILED_STEP = 'dependency_health_probe';

let projectId: string;
let traceId: string;

async function saveSettings(request: APIRequestContext, data: object) {
  const response = await request.put(`/api/ai/settings?project_id=${projectId}`, { data });
  expect(response.status(), await response.text()).toBe(200);
}

test.beforeEach(async ({ request }) => {
  const { projects } = await (await request.get('/api/projects')).json();
  projectId = projects.find(({ name }: { name: string }) => name === 'demo').id;
  const { traces } = await (await request.get(`/api/traces?project_id=${projectId}`)).json();
  traceId = traces.find(({ name }: { name: string }) => name === FAILED_TRACE).id;
  await saveSettings(request, MODEL);
});

async function openTrace(page: Page) {
  await page.goto(`/traces/${traceId}?project_id=${projectId}`);
  await expect(page.getByRole('heading', { level: 1, name: FAILED_TRACE })).toBeVisible();
}

/** Opens the copilot of the failed trace on a new chat. */
async function openCopilot(page: Page) {
  await openTrace(page);
  await page.getByRole('button', { name: 'Copilot', exact: true }).click();
  const copilot = page.getByRole('complementary', { name: 'Copilot' });
  await copilot.getByRole('button', { name: 'New chat' }).click();
  return copilot;
}

test('answers with steps and evidence, and keeps the chat over a reload', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('button', { name: 'Why did this fail?' }).click();

  await expect(copilot.getByText('list_spans')).toBeVisible();
  const chip = copilot.getByRole('button', { name: FAILED_STEP }).first();
  await expect(chip).toBeVisible();
  await expect(copilot.getByRole('status')).toHaveText('The answer is ready.');
  // The model named a step that it never read.
  await expect(copilot.getByText(/\(not verified\)/)).toBeVisible();
  await expect(copilot.getByRole('button', { name: /not verified/ })).toHaveCount(0);

  await chip.click();
  await expect(page).toHaveURL(/span=demo-incident-probe/);
  await expect(copilot).toBeVisible();

  await page.reload();
  await expect(chip).toBeVisible();
  await expect(copilot.getByRole('combobox', { name: 'Chat' })).toContainText('Why did this fail?');
});

test('goes on with a running answer after a reload', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('textbox', { name: 'Question' }).fill('Read it slowly');
  await page.keyboard.press('Enter');
  await expect(copilot.getByText('list_spans')).toBeVisible();

  await page.reload();
  await expect(copilot.getByRole('button', { name: 'Stop' })).toBeVisible();
  await expect(copilot.getByRole('button', { name: FAILED_STEP }).first()).toBeVisible();
  await expect(copilot.getByText('I will read the steps of the trace.')).toHaveCount(1);
  await expect(copilot.getByRole('button', { name: 'Send' })).toBeVisible();
});

test('stops an answer', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('textbox', { name: 'Question' }).fill('Think forever');
  await page.keyboard.press('Enter');
  await copilot.getByRole('button', { name: 'Stop' }).click();
  await expect(copilot.getByRole('article').getByText('You stopped this answer.')).toBeVisible();
});

test('shows why an answer failed and asks again', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('textbox', { name: 'Question' }).fill('Please break');
  await page.keyboard.press('Enter');
  const failure = copilot.getByRole('article').getByText(/The answer failed:/);
  await expect(failure).toHaveCount(1);
  await copilot.getByRole('button', { name: 'Ask again' }).click();
  await expect(failure).toHaveCount(2);
});

test('plans first in Pro mode', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('button', { name: 'Pro' }).click();
  await copilot.getByRole('button', { name: 'Why did this fail?' }).click();
  await expect(copilot.getByRole('heading', { name: 'Plan' })).toBeVisible();
  await expect(copilot.getByRole('button', { name: FAILED_STEP }).first()).toBeVisible();
});

test('loads and runs nothing that an answer names', async ({ page }) => {
  const foreign: string[] = [];
  page.on('request', (request) => {
    if (!/^(http:\/\/127\.0\.0\.1:|https:\/\/fonts\.|data:)/.test(request.url())) {
      foreign.push(request.url());
    }
  });
  const copilot = await openCopilot(page);
  await copilot.getByRole('textbox', { name: 'Question' }).fill('Write unsafe Markdown');
  await page.keyboard.press('Enter');
  await expect(copilot.getByRole('article').getByText(/<script>/)).toBeVisible();
  await expect(copilot.getByRole('article').locator('img, a, script')).toHaveCount(0);
  expect(foreign).toEqual([]);

  // The page itself cannot load an image from another host either.
  const blocked = await page.evaluate(
    () =>
      new Promise<string>((resolve) => {
        document.addEventListener('securitypolicyviolation', (event) =>
          resolve(event.effectiveDirective)
        );
        new Image().src = 'https://evil.example/direct.png';
      })
  );
  expect(blocked).toBe('img-src');
});

test('shows the setup without a model, and asks for consent before a remote one', async ({
  page,
  request,
}) => {
  await saveSettings(request, { provider: '' });
  const copilot = await openCopilot(page);
  await expect(copilot.getByRole('link', { name: 'Connect a model in Settings' })).toBeVisible();
  await expect(copilot.getByText('continua mcp serve --project demo')).toBeVisible();
  await expect(copilot.getByRole('textbox', { name: 'Question' })).toHaveCount(0);

  await saveSettings(request, { ...MODEL, base_url: 'https://models.example/v1' });
  await page.reload();
  await expect(
    copilot.getByRole('heading', { name: 'Send data to models.example?' })
  ).toBeVisible();
  await copilot.getByRole('button', { name: 'Agree and continue' }).click();
  await expect(copilot.getByRole('textbox', { name: 'Question' })).toBeFocused();
});

test('opens from the keyboard and the palette, and gives the focus back', async ({ page }) => {
  await openTrace(page);
  const copilot = page.getByRole('complementary', { name: 'Copilot' });
  const button = page.getByRole('button', { name: 'Copilot', exact: true });
  await expect(button).toBeVisible();

  await page.keyboard.press('ControlOrMeta+i');
  await expect(copilot.getByRole('textbox', { name: 'Question' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(copilot).toHaveCount(0);
  await expect(button).toBeFocused();

  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.press('ControlOrMeta+i');
  await expect(copilot).toHaveCount(0);
  await page.keyboard.type('copilot');
  await page.keyboard.press('Enter');
  await expect(copilot.getByRole('textbox', { name: 'Question' })).toBeFocused();
});

test('fills a narrow page and gives way to the step of a chip', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  const copilot = await openCopilot(page);
  await expect(page.getByRole('heading', { level: 1 })).toHaveCount(0);
  await copilot.getByRole('button', { name: 'Why did this fail?' }).click();
  await copilot.getByRole('button', { name: FAILED_STEP }).first().click();
  await expect(copilot).toHaveCount(0);
  await expect(page.getByRole('heading', { name: FAILED_STEP })).toBeFocused();
});

test('keeps the page when an answer nests without end', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('textbox', { name: 'Question' }).fill('Write deeply nested Markdown');
  await page.keyboard.press('Enter');
  await expect(copilot.getByRole('status')).toHaveText('The answer is ready.');
  await page.reload();
  await expect(copilot.getByText('The end of the nested answer.')).toBeVisible();
});

test('the console pages keep to their content security policy', async ({ page }) => {
  const violations: string[] = [];
  page.on('console', (message) => {
    if (message.text().includes('Content Security Policy')) {
      violations.push(message.text());
    }
  });
  for (const path of ['/dashboard', '/traces', `/traces/${traceId}`, '/sessions', '/settings']) {
    await page.goto(`${path}?project_id=${projectId}`);
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
    await page.waitForLoadState('networkidle');
  }
  expect(violations).toEqual([]);
});
