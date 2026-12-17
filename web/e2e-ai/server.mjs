// Runs the continua binary at CONTINUA_BIN with the demo traces, in a new CONTINUA_HOME.
// The binary needs the aifake build tag, so that a scripted model answers: make test-web-ai.
import { execFileSync, spawn } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const { CONTINUA_BIN: bin, CONTINUA_HOME, HOME, PATH, PORT } = process.env;
if (!bin) {
  throw new Error('CONTINUA_BIN is not set: run make test-web-ai');
}

// Only what the server needs: no database, token or model of the developer's shell. The
// key keeps the server away from the keychain, which it reads when no variable has a key.
const env = {
  PATH,
  HOME,
  PORT,
  CONTINUA_HOME: CONTINUA_HOME ?? mkdtempSync(join(tmpdir(), 'continua-e2e-')),
  CONTINUA_AI_PREVIEW: '1',
  CONTINUA_AI_API_KEY: 'not-a-real-key',
};
execFileSync(bin, ['demo'], { env, stdio: 'inherit' });

const server = spawn(bin, ['serve'], { env, stdio: 'inherit' });
server.on('exit', (code) => process.exit(code ?? 1));
for (const signal of ['SIGINT', 'SIGTERM']) {
  process.on(signal, () => server.kill(signal));
}
