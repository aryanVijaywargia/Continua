import { describe, expect, it } from 'vitest';
import { apiKeyFormatError, maskApiKey } from './apiKey';

// The shape GenerateAPIKey returns: pk_ + 52 lowercase base32 characters.
const GENERATED_KEY = `pk_${'abcdefghijklmnopqrstuvwxyz234567'.repeat(2).slice(0, 52)}`;

describe('apiKeyFormatError', () => {
  it('accepts a key in the server format', () => {
    expect(GENERATED_KEY).toHaveLength(55);
    expect(apiKeyFormatError(GENERATED_KEY)).toBeNull();
  });

  it('rejects a key that is cut short or too long', () => {
    expect(apiKeyFormatError(GENERATED_KEY.slice(0, -1))).toMatch(/not a full project API key/);
    expect(apiKeyFormatError(`${GENERATED_KEY}a`)).toMatch(/not a full project API key/);
    expect(apiKeyFormatError('pk_')).toMatch(/not a full project API key/);
  });

  it('rejects characters outside lowercase base32', () => {
    expect(apiKeyFormatError(GENERATED_KEY.toUpperCase().replace('PK_', 'pk_'))).toMatch(
      /a–z and 2–7/
    );
    expect(apiKeyFormatError(`${GENERATED_KEY.slice(0, -1)}1`)).toMatch(/a–z and 2–7/);
  });

  it('rejects a key without the pk_ prefix', () => {
    expect(apiKeyFormatError('hello')).toMatch(/starts with pk_/);
    expect(apiKeyFormatError(GENERATED_KEY.slice(3))).toMatch(/starts with pk_/);
  });

  it('rejects a key with spaces or line breaks inside', () => {
    expect(apiKeyFormatError(`${GENERATED_KEY.slice(0, 20)} ${GENERATED_KEY.slice(20)}`)).toMatch(
      /no spaces/
    );
    expect(apiKeyFormatError(`${GENERATED_KEY.slice(0, 20)}\n${GENERATED_KEY.slice(20)}`)).toMatch(
      /no spaces/
    );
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
