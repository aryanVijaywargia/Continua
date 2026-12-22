import { Link } from 'react-router-dom';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { useProjectLook, type Project } from '../projectLook';
import { useSomeCodingSessions } from '../queries';
import { useCodingView } from '../view';
import { PATHS } from '../words';
import { NotLoaded } from './NotLoaded';
import { SessionLink } from './SessionLink';

const SHOWN = 12;

/** The last sessions of the chosen projects, in one list. */
export function LatestSessions({ projects }: { projects: readonly Project[] }) {
  const { query } = useCodingView();
  const lookOf = useProjectLook();
  const latest = useSomeCodingSessions({ ...query, limit: SHOWN });
  const now = new Date(latest.dataUpdatedAt);

  if (!latest.data) {
    if (!latest.isError) return <div aria-hidden="true" className="h-[200px]" />;
    return (
      <NotLoaded
        what="sessions"
        onRetry={() => void latest.refetch()}
        retrying={latest.isFetching}
      />
    );
  }
  const { sessions, total } = latest.data;
  if (total === 0) {
    return <p className="m-0 px-2 py-1.5 text-xs text-fg-3">No sessions in this time</p>;
  }
  return (
    <>
      <ul aria-label="Latest sessions" className="m-0 flex list-none flex-col gap-px p-0">
        {sessions.map((session) => {
          const { id, name } = session.repository;
          return (
            <li key={session.id}>
              <SessionLink
                session={session}
                now={now}
                className="flex flex-col pb-2 pt-[7px] font-medium text-fg"
                project={
                  <>
                    <ProjectIcon name={name} size={14} tint={lookOf(id).tint} />
                    <ProjectName
                      name={name}
                      hint={projects.find((project) => project.id === id)?.hint}
                    />
                  </>
                }
              />
            </li>
          );
        })}
      </ul>
      {total > SHOWN ? (
        <Link
          to={PATHS.sessions}
          className="flex min-h-[30px] items-center rounded-[6px] px-2 text-xs text-fg-3 hover:bg-hover hover:text-fg max-[919px]:min-h-[40px]"
        >
          All {total.toLocaleString('en-US')} sessions
        </Link>
      ) : null}
    </>
  );
}
