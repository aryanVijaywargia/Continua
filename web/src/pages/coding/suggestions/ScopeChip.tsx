import { Chip } from '../kit';
import type { Suggestion } from './useSuggestions';

/** Whether a suggestion is about one project or about everything that the agents share. */
export function ScopeChip({ suggestion: { claim, finding } }: { suggestion: Suggestion }) {
  const repository = finding?.repository ?? claim?.repository;
  if (claim?.scope === 'setup' || !repository) return <Chip tone="accent">Your whole setup</Chip>;
  return <Chip>Only {repository.name}</Chip>;
}
