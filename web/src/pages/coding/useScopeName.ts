import { useCodingFacets } from './queries';
import { useCodingView } from './view';
import { plural } from './words';

/** The chosen projects in words: all, the name of one, or how many. */
export function useScopeName(): string {
  const { projects } = useCodingView();
  const known = useCodingFacets().data?.repositories ?? [];
  if (projects.length === 0) return 'All projects';
  if (projects.length > 1) return plural(projects.length, 'project');
  return known.find(({ value }) => value === projects[0])?.label ?? '1 project';
}
