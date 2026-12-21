// Renders a direction: node render.mjs <name> still <t> <t> ... | node render.mjs <name> clip [fps]
import { createRequire } from 'node:module';
import { createServer } from 'node:http';
import { readFile, mkdir, writeFile } from 'node:fs/promises';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import path from 'node:path';

const here = import.meta.dirname;
const root = path.join(here, '..');
const require = createRequire(path.join(root, '../../../../../web/package.json'));
let chromium;
try { ({ chromium } = require('playwright')); } catch { ({ chromium } = require('@playwright/test')); }

const [name, mode, ...rest] = process.argv.slice(2);
const outDir = path.join(root, 'renders/directions');
await mkdir(outDir, { recursive: true });

const types = { '.html': 'text/html', '.js': 'text/javascript', '.woff2': 'font/woff2' };
const server = createServer(async (req, res) => {
  try {
    const file = path.join(root, path.normalize(new URL(req.url, 'http://x').pathname));
    if (!file.startsWith(root)) throw new Error('outside');
    const body = await readFile(file);
    res.writeHead(200, { 'content-type': types[path.extname(file)] ?? 'application/octet-stream' }).end(body);
  } catch { res.writeHead(404).end(); }
}).listen(0, '127.0.0.1');
await once(server, 'listening');

const browser = await chromium.launch({ args: ['--use-angle=metal', '--enable-gpu', '--ignore-gpu-blocklist'] });
const page = await browser.newPage({ viewport: { width: 1920, height: 1080 } });
page.on('console', (m) => m.type() === 'error' && console.log('console:', m.text()));
page.on('pageerror', (e) => console.log('pageerror:', e.message));
await page.goto(`http://127.0.0.1:${server.address().port}/directions/${name}.html`);
await page.waitForFunction('window.ready === true', null, { timeout: 60000 });

const shot = async (t, type, quality) => {
  const url = await page.evaluate(([t, type, quality]) => { window.frame(t); return document.querySelector('canvas').toDataURL(type, quality); }, [t, type, quality]);
  return Buffer.from(url.slice(url.indexOf(',') + 1), 'base64');
};

if (mode === 'still') {
  for (const t of rest) await writeFile(path.join(outDir, `${name}-${String(t).padStart(5, '0')}.png`), await shot(Number(t), 'image/png'));
} else {
  const fps = Number(rest[0] ?? 60);
  const total = Math.round((await page.evaluate('window.DURATION')) * fps);
  const ff = spawn('ffmpeg', ['-y', '-loglevel', 'error', '-f', 'image2pipe', '-c:v', 'mjpeg', '-framerate', String(fps), '-i', '-',
    '-vf', 'scale=in_range=pc:out_range=tv:in_color_matrix=bt601:out_color_matrix=bt709,format=yuv420p', '-c:v', 'libx264', '-preset', 'slow', '-crf', '17',
    '-color_range', 'tv', '-colorspace', 'bt709', '-color_primaries', 'bt709', '-color_trc', 'bt709', '-movflags', '+faststart',
    path.join(outDir, `${name}.mp4`)], { stdio: ['pipe', 'inherit', 'inherit'] });
  for (let i = 0; i < total; i++) if (!ff.stdin.write(await shot(i / fps, 'image/jpeg', 0.97))) await once(ff.stdin, 'drain');
  ff.stdin.end();
  await once(ff, 'close');
  console.log(`${name}: ${total} frames`);
}
await browser.close();
server.close();
