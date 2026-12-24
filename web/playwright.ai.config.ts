import { defineConfig, devices } from '@playwright/test';

const port = process.env.PLAYWRIGHT_PORT ?? '4174';
const baseURL = `http://127.0.0.1:${port}`;

// The AI features end to end: the console in the real server, with a scripted model. See
// e2e-ai/server.mjs. The specs change the model settings of that one server, so they run
// one at a time.
export default defineConfig({
  testDir: './e2e-ai',
  globalSetup: './e2e-ai/load-demo.ts',
  timeout: 30_000,
  expect: { timeout: 10_000 },
  reporter: 'list',
  workers: 1,
  use: {
    ...devices['Desktop Chrome'],
    baseURL,
    trace: 'retain-on-failure',
    viewport: { width: 1440, height: 900 },
  },
  webServer: {
    command: 'node e2e-ai/server.mjs',
    env: { PORT: port },
    gracefulShutdown: { signal: 'SIGTERM', timeout: 5_000 },
    reuseExistingServer: false,
    url: `${baseURL}/api/health`,
  },
});
