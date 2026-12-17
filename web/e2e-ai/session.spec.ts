import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { MODEL, projectIdOf, saveSettings } from './demo';

let projectId: string;
let sessionId: string;

test.beforeEach(async ({ request }) => {
  projectId = await projectIdOf(request, 'demo');
  const { sessions } = await (await request.get(`/api/sessions?project_id=${projectId}`)).json();
  sessionId = sessions.find(({ external_id }: { external_id: string }) => external_id === 'demo-incident').id;
  await saveSettings(request, projectId, { ...MODEL, trace_runs: false });
});

/** Opens the copilot of the session on a new chat. */
async function openCopilot(page: Page) {
  await page.goto(`/sessions/${sessionId}?project_id=${projectId}`);
  await page.getByRole('button', { name: 'Copilot', exact: true }).click();
  const copilot = page.getByRole('complementary', { name: 'Copilot' });
  await copilot.getByRole('button', { name: 'New chat' }).click();
  return copilot;
}

async function tracesOfTheRuns(request: APIRequestContext): Promise<number> {
  const { projects } = await (await request.get('/api/projects')).json();
  const project = projects.find(({ name }: { name: string }) => name === 'continua-ai');
  if (!project) {
    return 0;
  }
  return (await (await request.get(`/api/traces?project_id=${project.id}`)).json()).total;
}

test('answers about a session, and its chips lead to a turn and back', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('button', { name: 'What happened in this session?' }).click();
  await expect(copilot.getByRole('status')).toHaveText('The answer is ready.');
  await expect(page).toHaveURL(/copilot=1/);

  await copilot.getByRole('link').nth(1).click();
  await expect(page).toHaveURL(/\/traces\/[0-9a-f-]{36}\?.*span=/);
  await page.getByRole('link', { name: '← Session', exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/sessions/${sessionId}\\?.*copilot=1`));
  await expect(page.getByRole('complementary', { name: 'Copilot' })).toBeVisible();
});

test('deletes a chat about the session', async ({ page }) => {
  const copilot = await openCopilot(page);
  await copilot.getByRole('textbox', { name: 'Question' }).fill('Delete this chat');
  await page.keyboard.press('Enter');
  await expect(copilot.getByRole('status')).toHaveText('The answer is ready.');
  await copilot.getByRole('button', { name: 'Delete chat' }).click();
  await copilot.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(copilot.getByRole('article')).toHaveCount(0);
  await expect(copilot.getByRole('textbox', { name: 'Question' })).toBeFocused();
  await page.reload();
  await expect(copilot.getByText('Delete this chat')).toHaveCount(0);
});

test('fills a narrow page', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  const copilot = await openCopilot(page);
  await expect(page.getByRole('heading', { level: 1 })).toHaveCount(0);
  await copilot.getByRole('button', { name: 'Close the copilot' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
});

test('leaves a trace of each run only when the setting is on', async ({ page, request }) => {
  const before = await tracesOfTheRuns(request);
  const copilot = await openCopilot(page);
  await copilot.getByRole('button', { name: 'What happened in this session?' }).click();
  await expect(copilot.getByRole('status')).toHaveText('The answer is ready.');
  expect(await tracesOfTheRuns(request)).toBe(before);

  await saveSettings(request, projectId, { trace_runs: true });
  await copilot.getByRole('textbox', { name: 'Question' }).fill('And then?');
  await page.keyboard.press('Enter');
  await expect(copilot.getByRole('status')).toHaveText('The answer is ready.');
  await expect.poll(() => tracesOfTheRuns(request)).toBe(before + 1);

  // The console still starts on a project of the recorded traces.
  const aiProject = await projectIdOf(request, 'continua-ai');
  await page.goto('/');
  await expect(page).toHaveURL(/project_id=/);
  expect(page.url()).not.toContain(aiProject);
});
