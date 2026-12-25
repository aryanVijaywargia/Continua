import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import { MODEL, projectIdOf, saveSettings } from './demo';

const FAILED_TRACE = 'incident_triage_agent';

let projectId: string;

test.beforeEach(async ({ request }) => {
  projectId = await projectIdOf(request, 'demo');
  await saveSettings(request, projectId, MODEL);
});

async function openInvestigate(page: Page, search = '') {
  await page.goto(`/investigate?project_id=${projectId}${search}`);
  await expect(page.getByRole('heading', { level: 1, name: 'Investigate' })).toBeVisible();
  return {
    chat: page.getByRole('region', { name: 'Chat', exact: true }),
    chats: page.getByRole('navigation', { name: 'Chats' }),
    work: page.getByRole('region', { name: 'Steps and evidence' }),
  };
}

async function ask(page: Page, question: string) {
  await page.getByRole('textbox', { name: 'Question' }).fill(question);
  await page.keyboard.press('Enter');
}

test('answers about the project in the scope of the chips, and keeps the chat in the URL', async ({
  page,
}) => {
  const { chat, chats, work } = await openInvestigate(page);
  await chat.getByRole('combobox', { name: 'Time range' }).selectOption('30d');
  await chat.getByRole('combobox', { name: 'Trace status' }).selectOption('failed');
  await chat.getByRole('button', { name: 'Which traces failed, and why?' }).click();

  const chip = chat.getByRole('link', { name: new RegExp(FAILED_TRACE) });
  await expect(chip).toBeVisible();
  await expect(chat.getByText(/^Scope: only traces that started at or after/)).toBeVisible();
  await expect(page).toHaveURL(/\/investigate\/[0-9a-f-]{36}\?/);
  await expect(chats.getByRole('link', { name: /Which traces failed/ }).first()).toHaveAttribute(
    'aria-current',
    'page'
  );

  // The scripted model asked for all traces, and the server kept to the scope.
  await expect(work.getByText('Searches and counts were limited')).toBeVisible();
  await work.getByRole('button', { name: /search_traces/ }).click();
  // Only the arguments: the stored result, which loads later, can have empty objects too.
  await expect(work.locator('pre').filter({ hasText: /^\{\}$/ })).toBeVisible();
  await work.getByRole('button', { name: /search_traces/ }).click();
  // An aggregate names no record, so only its stored result shows what the model read.
  await work.getByRole('button', { name: /aggregate\s*1 group/ }).click();
  await expect(work.getByText('groups', { exact: false }).first()).toBeVisible();
  await work.getByRole('tab', { name: /Evidence/ }).click();
  const statuses = work.getByRole('cell', { name: /^(FAILED|COMPLETED|RUNNING)$/ });
  await expect(statuses.first()).toBeVisible();
  expect(new Set(await statuses.allTextContents())).toEqual(new Set(['FAILED']));

  await page.reload();
  await expect(chip).toBeVisible();
  await chip.click();
  await expect(page.getByRole('heading', { level: 1, name: FAILED_TRACE })).toBeVisible();
  await page.goBack();
  await expect(chip).toBeVisible();

  // The next question of the chat has its own scope.
  await chat.getByRole('combobox', { name: 'Trace status' }).selectOption('completed');
  await ask(page, 'And the others?');
  await work.getByRole('tab', { name: /Evidence/ }).click();
  await expect(statuses.first()).toHaveText('COMPLETED');
  expect(new Set(await statuses.allTextContents())).toEqual(new Set(['COMPLETED']));
});

test('exports the evidence without a formula that a recorded name holds', async ({
  page,
  request,
}) => {
  const name = '=HYPERLINK("https://evil.example","click, me")';
  const now = new Date().toISOString();
  const response = await request.post('/v1/ingest', {
    headers: { 'X-Continua-Project': 'hostile' },
    data: {
      batch_key: `hostile-${now}`,
      traces: [{ trace_id: 'formula', name, start_time: now, end_time: now, status: 'failed' }],
    },
  });
  expect(response.ok(), await response.text()).toBe(true);
  projectId = await projectIdOf(request, 'hostile');

  const { work } = await openInvestigate(page);
  await ask(page, 'What failed?');
  await work.getByRole('tab', { name: 'Evidence 1' }).click();
  await expect(work.getByRole('link', { name })).toBeVisible();
  const download = page.waitForEvent('download');
  await work.getByRole('button', { name: 'Export CSV' }).click();
  const rows = (await readFile(await (await download).path(), 'utf8')).split('\r\n');
  expect(rows).toHaveLength(3);
  expect(rows[0]).toMatch(/^\uFEFF"Kind"/);
  expect(rows[1]).toMatch(
    /^"Trace","'=HYPERLINK\(""https:\/\/evil\.example"",""click, me""\)","[0-9a-f-]{36}","","FAILED","Yes","1"$/
  );
});

test('goes on with a running answer after a reload, and stops one', async ({ page }) => {
  const { chat } = await openInvestigate(page);
  await ask(page, 'Read it slowly');
  await expect(chat.getByText('search_traces')).toBeVisible();
  await page.reload();
  await expect(chat.getByRole('button', { name: 'Stop' })).toBeVisible();
  await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
  await expect(chat.getByText('I will search the traces.')).toHaveCount(1);
  // The text of an answer comes before its end, and until then the page sends no question.
  await expect(chat.getByRole('button', { name: 'Stop' })).toBeHidden();

  await ask(page, 'Think forever');
  await chat.getByRole('button', { name: 'Stop' }).click();
  await expect(chat.getByRole('article').getByText('You stopped this answer.')).toBeVisible();
});

test('changes the chat with the URL, and leaves a running one at work', async ({ page }) => {
  const { chat, chats } = await openInvestigate(page);
  await ask(page, 'Chat one, slowly');
  await expect(chat.getByText('search_traces')).toBeVisible();
  await page.getByRole('button', { name: 'New chat' }).first().click();
  await expect(page.getByRole('textbox', { name: 'Question' })).toBeFocused();
  await expect(chat.getByRole('article')).toHaveCount(0);

  await ask(page, 'Chat two');
  await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
  await chats.getByRole('link', { name: /Chat one/ }).click();
  await expect(chat.getByRole('article', { name: /Chat one/ })).toBeVisible();
  await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
  await page.goBack();
  await expect(chat.getByRole('article', { name: /Chat two/ })).toBeVisible();
});

test('says that a deleted chat is gone', async ({ page, request }) => {
  const { chat } = await openInvestigate(page);
  await ask(page, 'What failed?');
  await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
  const threadId = new URL(page.url()).pathname.split('/')[2];
  await request.delete(`/api/ai/threads/${threadId}?project_id=${projectId}`);

  await page.reload();
  await expect(chat.getByRole('alert')).toContainText('This chat was deleted.');
  await chat.getByRole('button', { name: 'Start a new chat' }).click();
  await expect(page).toHaveURL(/\/investigate\?/);
  await expect(page.getByRole('textbox', { name: 'Question' })).toBeFocused();
});

test('deletes a chat after a confirmation, also on a narrow page', async ({ page }) => {
  const { chat, chats } = await openInvestigate(page);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 800 });
    await ask(page, `Delete me at ${width}`);
    await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
    await page.getByRole('button', { name: 'Delete chat' }).click();
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page).toHaveURL(/\/investigate\?/);
    await expect(chat.getByRole('article')).toHaveCount(0);
    await expect(page.getByRole('textbox', { name: 'Question' })).toBeFocused();
    await expect(chats.getByText(`Delete me at ${width}`)).toHaveCount(0);
  }
});

test('keeps no empty chat when the daily cap is used up', async ({ page, request }) => {
  await saveSettings(request, projectId, { daily_token_cap: 1 });
  const { chat, chats } = await openInvestigate(page);
  await ask(page, 'Over the cap');
  await expect(chat.getByRole('alert')).toContainText('The daily token cap is used up.');
  await expect(chat.getByText('Over the cap')).toBeVisible();
  await expect(page).toHaveURL(/\/investigate\?/);
  await saveSettings(request, projectId, { daily_token_cap: 2_000_000 });

  await chat.getByRole('button', { name: 'Try again' }).click();
  await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
  await expect(chats.getByRole('link', { name: /Over the cap/ })).toBeVisible();
  await expect(chats.getByRole('link', { name: /Untitled chat/ })).toHaveCount(0);
});

/** The questions that the page sends. */
function recordRuns(page: Page): string[] {
  const runs: string[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST' && request.url().includes('/api/ai/')) {
      runs.push(request.url());
    }
  });
  return runs;
}

test('does not send the question of the palette while Enter is held down', async ({ page }) => {
  const runs = recordRuns(page);
  await openInvestigate(page);
  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.type('Why did it fail?');
  const field = page.getByRole('textbox', { name: 'Question' });
  await page.keyboard.down('Enter');
  await expect(field).toHaveValue('Why did it fail?');
  await expect(field).toBeFocused();
  // Each next down without an up is a repeat.
  await page.keyboard.down('Enter');
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  await expect(field).toHaveValue('Why did it fail?');
  await expect(page.getByRole('article')).toHaveCount(0);
  expect(runs).toEqual([]);
});

test('sends no start question on a double click in the palette', async ({ page }) => {
  const runs = recordRuns(page);
  await page.setViewportSize({ width: 1440, height: 900 });
  await openInvestigate(page);
  const starters = page.getByRole('button', { name: /^Which / });
  await expect(starters).toHaveCount(3);
  const boxes = await starters.evaluateAll((buttons) =>
    buttons.map((button) => button.getBoundingClientRect().toJSON() as DOMRect)
  );
  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.type('Why?');
  const option = (await page.getByRole('option', { name: 'Ask Continua: Why?' }).boundingBox())!;
  // A place where the command is over a start question, for both clicks.
  const under = boxes.find(({ top, bottom }) => bottom > option.y + 2 && top < option.y + option.height - 2)!;
  const x = Math.max(under.x, option.x) + 10;
  const y =
    (Math.max(under.y, option.y) +
      Math.min(under.y + under.height, option.y + option.height)) /
    2;
  await page.mouse.move(x, y);
  await page.mouse.down({ clickCount: 1 });
  await page.mouse.up({ clickCount: 1 });
  await expect(page.getByRole('textbox', { name: 'Question' })).toHaveValue('Why?');
  await page.mouse.down({ clickCount: 2 });
  await page.mouse.up({ clickCount: 2 });
  await expect(page.getByRole('article')).toHaveCount(0);
  expect(runs).toEqual([]);
});

test('takes a question of the palette into the field, and sends it on Enter', async ({ page }) => {
  const runs = recordRuns(page);
  await page.goto(`/traces?project_id=${projectId}`);
  await expect(page.getByRole('link', { name: 'Investigate' })).toBeVisible();
  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.type('Why did it fail?');
  await page.keyboard.press('Enter');
  const field = page.getByRole('textbox', { name: 'Question' });
  await expect(field).toHaveValue('Why did it fail?');
  await expect(field).toBeFocused();
  expect(runs).toEqual([]);

  await page.keyboard.press('Enter');
  await expect(page.getByText(/The last trace that matches is/)).toBeVisible();
  await expect(field).toHaveValue('');
});

test('opens the palette from the question field, so that its text is not sent', async ({ page }) => {
  const { chat } = await openInvestigate(page);
  await expect(page.getByRole('textbox', { name: 'Question' })).toBeFocused();
  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('textbox', { name: 'Question' })).toBeFocused();
  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.type('go to sessions');
  await expect(chat.getByRole('textbox', { name: 'Question' })).toHaveValue('');
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/\/sessions\?/);
});

test('searches the traces for a question of the palette without a model', async ({
  page,
  request,
}) => {
  await saveSettings(request, projectId, { provider: '' });
  await page.goto(`/sessions?project_id=${projectId}`);
  await expect(page.getByRole('link', { name: 'Investigate' })).toBeVisible();
  await page.keyboard.press('ControlOrMeta+k');
  await page.keyboard.type('incident triage');
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/\/traces\?.*q=incident\+triage/);
  await expect(page.getByRole('link', { name: FAILED_TRACE })).toBeVisible();

  await page.getByRole('link', { name: 'Investigate' }).click();
  await expect(page.getByRole('link', { name: 'Connect a model in Settings' })).toBeVisible();
});

test('shows one part at a time on a narrow page', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  const { chat, work } = await openInvestigate(page);
  await ask(page, 'What failed?');
  await expect(chat.getByText(/The last trace that matches is/)).toBeVisible();
  await expect(work).toBeHidden();
  await page.getByRole('button', { name: 'Steps and evidence' }).click();
  await expect(chat).toBeHidden();
  await expect(work.getByRole('tab', { name: 'Steps 2' })).toBeVisible();
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth
  );
  expect(overflow).toBe(0);
  await page.getByRole('button', { name: 'New chat' }).click();
  await expect(page.getByRole('textbox', { name: 'Question' })).toBeFocused();
});
