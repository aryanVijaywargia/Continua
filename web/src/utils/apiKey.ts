const API_KEY_PREFIX = 'pk_';

// GenerateAPIKey (internal/api/middleware/auth.go) makes "pk_" and then 32
// random bytes as unpadded, lowercase base32: 52 characters from a-z and 2-7.
const GENERATED_KEY_PATTERN = /^pk_[a-z2-7]{52}$/;

/**
 * A note for a key (already trimmed) that Continua did not generate, or null.
 * It must never block a save: the server accepts any key whose hash a project
 * stores, and seeded keys (scripts/seed-demo.sh, CI) have other formats.
 */
export function apiKeyFormatWarning(key: string): string | null {
  if (GENERATED_KEY_PATTERN.test(key)) {
    return null;
  }
  return 'This key is not in the format that Continua generates (pk_ and 52 characters). A seeded key can have another format. Otherwise, check that you copied the full key.';
}

/** "pk_…4f2a": enough to tell keys apart without showing the secret. */
export function maskApiKey(key: string): string {
  const prefix = key.startsWith(API_KEY_PREFIX) ? API_KEY_PREFIX : '';
  return `${prefix}…${key.slice(-4)}`;
}
