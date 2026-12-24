// Runs the continua binary at CONTINUA_BIN in a new CONTINUA_HOME. load-demo.ts adds the demo traces.
// The binary needs the aifake build tag, so that a scripted model answers and the keys that the
// specs save stay out of the real keychain: make test-web-ai.
import { spawn } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';

const { CONTINUA_BIN: bin, CONTINUA_HOME, HOME, PATH, PORT } = process.env;
if (!bin || !basename(bin).includes('aifake')) {
  throw new Error('CONTINUA_BIN is not an aifake build: run make test-web-ai');
}

// Only what the server needs: no database, token or model of the developer's shell.
const env = {
  PATH,
  HOME,
  PORT,
  CONTINUA_HOME: CONTINUA_HOME ?? mkdtempSync(join(tmpdir(), 'continua-e2e-')),
};

const server = spawn(bin, ['serve'], { env, stdio: 'inherit' });
server.on('exit', (code) => process.exit(code ?? 1));
for (const signal of ['SIGINT', 'SIGTERM']) {
  process.on(signal, () => server.kill(signal));
}
