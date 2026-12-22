import { expect, test, type Page } from '@playwright/test';
import { MODEL, projectIdOf, saveSettings } from './demo';

// The sign-in page is the one of the fake server of the aifake build
// (internal/ai/signin/signintest). Its links are the answers of the user.
async function openSignIn(page: Page, button: string): Promise<Page> {
  const opened = page.waitForEvent('popup');
  await page.getByRole('button', { name: button }).click();
  const popup = await opened;
  await popup.waitForURL(/state=/);
  return popup;
}

test('signs in with a ChatGPT plan, uses it up, and signs out', async ({ page, request }) => {
  const projectId = await projectIdOf(request, 'demo');
  await page.goto(`/settings?project_id=${projectId}`);
  const plan = page.getByRole('region', { name: 'ChatGPT plan' });

  const denied = await openSignIn(page, 'Continue with ChatGPT');
  await denied.getByRole('link', { name: 'deny', exact: true }).click();
  await expect(plan.getByRole('alert')).toContainText('The sign-in failed');
  await expect(plan.getByRole('button', { name: 'Continue with ChatGPT' })).toBeFocused();

  const allowed = await openSignIn(page, 'Continue with ChatGPT');
  await allowed.getByRole('link', { name: 'allow', exact: true }).click();
  await expect(plan).toContainText('Signed in');
  // The page that the user comes back to has nothing of the sign-in in its address.
  await allowed.waitForURL(/\/done$/);
  await allowed.close();

  const ai = page.getByRole('region', { name: 'AI', exact: true });
  await ai.getByLabel('Provider').selectOption('ChatGPT plan');
  await ai.getByLabel('Model', { exact: true }).fill('scripted');
  await ai.getByRole('button', { name: 'Save' }).click();
  await page
    .getByRole('dialog', { name: "You're using your ChatGPT plan" })
    .getByRole('button', { name: 'Got it' })
    .click();
  await ai.getByRole('button', { name: 'Test connection' }).click();
  await expect(ai.getByRole('status')).toHaveText('The connection works.');

  await page.goto(`/investigate?project_id=${projectId}`);
  await expect(page.getByText('Using ChatGPT plan')).toBeVisible();
  await page.getByRole('textbox', { name: 'Question' }).fill('Is my plan used up?');
  await page.keyboard.press('Enter');
  const conversation = page.getByRole('region', { name: 'Conversation' });
  await expect(conversation).toContainText('Usage limit reached');
  await expect(conversation.getByRole('link', { name: 'Manage usage' })).toBeVisible();

  await page.goto(`/settings?project_id=${projectId}`);
  await plan.getByRole('button', { name: 'Sign out' }).click();
  await expect(plan.getByRole('button', { name: 'Continue with ChatGPT' })).toBeVisible();
  await expect(plan.getByRole('button', { name: 'Use another account' })).toBeVisible();
  await saveSettings(request, projectId, MODEL);
});

test('gets a key from OpenRouter', async ({ page }) => {
  await page.goto('/settings');
  await page.getByRole('button', { name: 'Add a provider' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add a provider' });
  await dialog.getByLabel('Provider').selectOption('OpenRouter');
  const popup = await openSignIn(page, 'Sign in with OpenRouter');
  await popup.getByRole('link', { name: 'allow', exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(
    page.getByRole('list', { name: 'Provider keys' }).getByRole('listitem').filter({ hasText: 'OpenRouter' })
  ).toContainText('Saved in the OS keychain');
});
