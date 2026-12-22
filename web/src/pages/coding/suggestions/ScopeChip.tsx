import { Chip } from '../kit';
import { projectOf, WHOLE_SETUP, type Suggestion } from './useSuggestions';

/** Whether a suggestion is about one project or about everything that the agents share. */
export function ScopeChip({ suggestion }: { suggestion: Suggestion }) {
  const project = projectOf(suggestion.claim);
  return project ? <Chip>Only {project.name}</Chip> : <Chip tone="accent">{WHOLE_SETUP}</Chip>;
}
