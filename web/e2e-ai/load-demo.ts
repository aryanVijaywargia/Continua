import { execFileSync } from 'node:child_process';
import type { FullConfig } from '@playwright/test';

/** Loads the demo traces. Playwright runs it once, when the server of server.mjs answers. */
export default function loadDemo(config: FullConfig) {
  const { CONTINUA_BIN: bin, HOME, PATH } = process.env;
  const env = { HOME, PATH, CONTINUA_ENDPOINT: config.projects[0].use.baseURL };
  execFileSync(bin!, ['demo'], { env, stdio: 'inherit' });
}
