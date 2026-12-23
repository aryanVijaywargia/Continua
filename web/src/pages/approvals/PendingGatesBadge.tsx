import { useQuery } from '@tanstack/react-query';
import { useLocation } from 'react-router-dom';
import { getProjectIdFromSearchParams } from '../../utils/projectSearchParams';
import { pendingGateCountOptions } from './approvalsView';

/** How many calls of the project wait for a decision. Shows nothing for none. */
export function PendingGatesBadge({ projectId }: { projectId?: string }) {
  const urlProjectId = getProjectIdFromSearchParams(new URLSearchParams(useLocation().search));
  const { data: count } = useQuery({
    ...pendingGateCountOptions(projectId),
    // A request takes its project from the URL of the page (#414).
    enabled: projectId !== undefined && projectId === urlProjectId,
  });
  if (!count) {
    return null;
  }
  return (
    <span className="ml-auto rounded-full border border-warn-line bg-warn-bg px-1.5 font-mono text-[11px] font-medium leading-4 text-warn">
      {count > 99 ? '99+' : count}
      <span className="sr-only"> pending</span>
    </span>
  );
}
