import { Chip } from '../kit';
import type { Suggestion } from './useSuggestions';

/** Whether a suggestion is about one project or about everything that the agents share. */
export function ScopeChip({ suggestion }: { suggestion: Suggestion }) {
  const { repository, scope } = suggestion.claim;
  if (scope === 'setup' || !repository) return <Chip tone="accent">Your whole setup</Chip>;
  return <Chip>Only {repository.name}</Chip>;
}
