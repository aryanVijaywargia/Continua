import { fullName, useProjects } from './projectLook';
import { useCodingView } from './view';
import { plural } from './words';

/** The chosen projects in words: all, the name of one, or how many. */
export function useScopeName(): string {
  const { projects } = useCodingView();
  const known = useProjects().projects ?? [];
  if (projects.length === 0) return 'All projects';
  if (projects.length > 1) return plural(projects.length, 'project');
  const only = known.find(({ id }) => id === projects[0]);
  return only ? fullName(only) : '1 project';
}
