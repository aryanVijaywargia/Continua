import { describe, expect, it } from 'vitest';
import { apiKeyFormatWarning, maskApiKey } from './apiKey';

// The shape GenerateAPIKey returns: pk_ + 52 lowercase base32 characters.
const GENERATED_KEY = `pk_${'abcdefghijklmnopqrstuvwxyz234567'.repeat(2).slice(0, 52)}`;

describe('apiKeyFormatWarning', () => {
  it('has no note for a generated key', () => {
    expect(GENERATED_KEY).toHaveLength(55);
    expect(apiKeyFormatWarning(GENERATED_KEY)).toBeNull();
  });

  it('notes a key that is cut short, too long, or outside lowercase base32', () => {
    for (const key of [
      GENERATED_KEY.slice(0, -1),
      `${GENERATED_KEY}a`,
      `${GENERATED_KEY.slice(0, -1)}1`,
      `${GENERATED_KEY.slice(0, 20)} ${GENERATED_KEY.slice(21)}`,
    ]) {
      expect(apiKeyFormatWarning(key)).toMatch(/not in the format that Continua generates/);
    }
  });

  it('notes seeded keys that the server also accepts', () => {
    for (const key of ['continua-demo-local', 'continua-worker-e2e-ci', 'pk_measure']) {
      expect(apiKeyFormatWarning(key)).toMatch(/A seeded key can have another format/);
    }
  });
});

describe('maskApiKey', () => {
  it('keeps the prefix and the last four characters', () => {
    expect(maskApiKey(GENERATED_KEY)).toBe(`pk_…${GENERATED_KEY.slice(-4)}`);
  });

  it('shows only the last four characters of a key without the prefix', () => {
    expect(maskApiKey('continua-demo-local')).toBe('…ocal');
  });
});
