import { expect, test } from '@playwright/test';
import { MODEL, projectIdOf, saveSettings } from './demo';

test('adds a key for a provider that is not selected, then selects it', async ({ page, request }) => {
  const projectId = await projectIdOf(request, 'demo');
  await saveSettings(request, projectId, MODEL);
  await page.goto(`/settings?project_id=${projectId}`);
  const keys = page.getByRole('list', { name: 'Provider keys' });
  await expect(keys.getByRole('listitem')).toHaveCount(1);

  await page.getByRole('button', { name: 'Add a provider' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add a provider' });
  await dialog.getByLabel('Provider').selectOption('Mistral');
  await dialog.getByLabel('API key').fill('not-a-real-key-5678');
  await dialog.getByRole('button', { name: 'Save key' }).click();
  await expect(dialog).toHaveCount(0);
  const mistral = keys.getByRole('listitem').filter({ hasText: 'Mistral' });
  await expect(mistral).toContainText('Saved in the OS keychain, ends in ••••5678');

  const ai = page.getByRole('region', { name: 'AI', exact: true });
  await expect(ai.locator('optgroup[label="Ready, with a key"] option')).toHaveText([
    'OpenAI',
    'Mistral',
  ]);
  await ai.getByLabel('Provider').selectOption('Mistral');
  await expect(ai.getByRole('group', { name: 'API key' })).toContainText('ends in ••••5678');
  await ai.getByLabel('Model', { exact: true }).fill('scripted');
  await ai.getByRole('button', { name: 'Test connection' }).click();
  // The key is there, and the consent for the host is still a question of its own.
  await page
    .getByRole('dialog', { name: 'Send data to api.mistral.ai?' })
    .getByRole('button', { name: 'Agree and test' })
    .click();
  await expect(ai.getByRole('status')).toHaveText('The connection works.');
  await expect(mistral).toContainText('Used by AI model');

  await mistral.getByRole('button', { name: 'Remove Mistral key' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove key' }).click();
  await expect(mistral).toContainText('No key');
  await expect(ai.getByRole('group', { name: 'API key' })).toContainText('No key yet.');
});
