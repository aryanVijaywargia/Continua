import { expect, type APIRequestContext } from '@playwright/test';

/** The settings of the scripted model (internal/ai/fake_model.go). */
export const MODEL = {
  provider: 'openai',
  base_url: 'http://127.0.0.1:9/v1',
  model: 'scripted',
  api_key: 'not-a-real-key',
};

export async function projectIdOf(request: APIRequestContext, name: string): Promise<string> {
  const { projects } = await (await request.get('/api/projects')).json();
  return projects.find((project: { name: string }) => project.name === name).id;
}

export async function saveSettings(request: APIRequestContext, projectId: string, data: object) {
  const response = await request.put(`/api/ai/settings?project_id=${projectId}`, { data });
  expect(response.status(), await response.text()).toBe(200);
}
