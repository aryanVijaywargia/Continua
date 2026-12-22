import { afterEach, expect, it, vi } from 'vitest';
import { downloadJsonFile } from './downloadJson';
import { parseExactJson } from './exactJson';

afterEach(() => vi.unstubAllGlobals());

it('keeps the digits of a large integer in the file', async () => {
  const createObjectURL = vi.fn<(file: Blob) => string>(() => 'blob:file');
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL, revokeObjectURL: vi.fn() }));

  downloadJsonFile('trace.json', parseExactJson('{"account":9007199254740993}'));

  const reader = new FileReader();
  const read = new Promise((resolve) => reader.addEventListener('load', resolve));
  reader.readAsText(createObjectURL.mock.calls[0][0]);
  await read;
  expect(reader.result).toBe('{\n  "account": 9007199254740993\n}');
});
