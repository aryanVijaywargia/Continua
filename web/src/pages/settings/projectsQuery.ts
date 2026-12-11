import { queryOptions } from '@tanstack/react-query';
import { fetchProjects } from '../../api/client';

// AppShell invalidates every ['projects', ...] query when the local API key
// changes, so this list refetches under the new key.
export const projectsQuery = queryOptions({
  queryKey: ['projects'],
  queryFn: fetchProjects,
});
