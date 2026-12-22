/** What the pages say and do about two folders that are one project. */

import type { CodingProjectList } from '../../api/coding';
import { fullName } from './projectLook';
import { useAnswerProject } from './queries';
import { useCodingView } from './view';

export interface AlikePair {
  /** Joins `other` when they are one. */
  project: string;
  other: string;
  /** The names, for sentences. */
  name: string;
  otherName: string;
  question: string;
}

/** The questions of the server in words. */
export function alikePairs({ alike, projects }: CodingProjectList): AlikePair[] {
  return alike.flatMap(({ because, other, project }) => {
    const [one, two] = [project, other].map((id) =>
      projects.find(({ repository }) => repository.id === id)
    );
    if (!one || !two) return [];
    const name = fullName(one.repository);
    const otherName = fullName(two.repository);
    const question =
      because === 'moved'
        ? `The folder ${name} is gone. Is it ${otherName} now?`
        : `${name} and ${otherName} are copies of the same repository. Join them?`;
    return [{ project, other, name, otherName, question }];
  });
}

/** Joins one project into another. The filter goes along, so the page stays about its sessions. */
export function useJoinProjects() {
  const { projects, setProjects } = useCodingView();
  const answer = useAnswerProject();
  const join = (project: string, other: string, onJoined?: () => void) =>
    answer.mutate(
      { project, other, same: true },
      {
        onSuccess: () => {
          if (projects.includes(project)) {
            setProjects([...new Set(projects.map((id) => (id === project ? other : id)))]);
          }
          onJoined?.();
        },
      }
    );
  const keepApart = (project: string, other: string, onKept?: () => void) =>
    answer.mutate({ project, other, same: false }, { onSuccess: onKept });
  return { join, keepApart, isPending: answer.isPending, error: answer.error };
}
