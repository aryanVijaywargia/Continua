import type { Project } from '../api/client';

/**
 * The project the console opens when the URL names none: the project with the
 * newest trace, else `default`, else the newest project (#704). The server
 * creates an empty `default` at start, so the newest project is often not the
 * one that holds the traces.
 */
export function pickStartProject(projects: readonly Project[]): Project | undefined {
  let newest: Project | undefined;
  for (const project of projects) {
    if (
      project.last_trace_at &&
      (!newest?.last_trace_at ||
        Date.parse(project.last_trace_at) > Date.parse(newest.last_trace_at))
    ) {
      newest = project;
    }
  }
  return newest ?? projects.find((project) => project.name === 'default') ?? projects[0];
}
