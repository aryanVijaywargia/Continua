const API_KEY_PREFIX = 'pk_';

// The server makes every project key in GenerateAPIKey
// (internal/api/middleware/auth.go): "pk_" and then 32 random bytes as
// unpadded, lowercase base32, which is 52 characters from a-z and 2-7.
const API_KEY_PATTERN = /^pk_[a-z2-7]{52}$/;

/**
 * Why `key` (already trimmed) is not a project API key, or null when it has
 * the server's format.
 */
export function apiKeyFormatError(key: string): string | null {
  if (API_KEY_PATTERN.test(key)) {
    return null;
  }
  if (/\s/.test(key)) {
    return 'A project API key has no spaces or line breaks. Paste the key again.';
  }
  if (!key.startsWith(API_KEY_PREFIX)) {
    return 'A project API key starts with pk_. Use the key that Continua showed when it created the project or rotated its key.';
  }
  return 'This is not a full project API key. A key is pk_ and then 52 characters from a–z and 2–7. Copy the full key again.';
}

/** "pk_…4f2a": enough to tell keys apart without showing the secret. */
export function maskApiKey(key: string): string {
  const prefix = key.startsWith(API_KEY_PREFIX) ? API_KEY_PREFIX : '';
  return `${prefix}…${key.slice(-4)}`;
}
