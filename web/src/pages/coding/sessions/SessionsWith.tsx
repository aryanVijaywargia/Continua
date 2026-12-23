import { ArrowRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { Label, LoadError, QUIET_ACTION, Waiting } from '../kit';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useSomeCodingSessions, useTitleOf } from '../queries';
import { sessionsPath } from '../sessionsSearch';
import { useAllTime, useCodingView } from '../view';
import { sessionPath, shortAge } from '../words';

const SHOWN = 5;

/** The last sessions that used a skill or a server, also those from before the chosen period. */
export function SessionsWith({
  extension: { kind, name, used_sessions },
}: {
  extension: CodingExtension;
}) {
  const { period } = useCodingView();
  const allTime = useAllTime();
  const lookOf = useProjectLook();
  const titleOf = useTitleOf();
  const used = { extension: name, extension_kind: kind };
  const { data, error, isFetching, refetch } = useSomeCodingSessions({
    ...allTime,
    ...used,
    limit: SHOWN,
  });
  const now = new Date();
  return (
    <section aria-label="Last sessions with it" className="mt-4">
      <div className="flex min-h-[28px] items-center justify-between">
        <Label as="h3">Last sessions with it</Label>
        {/* That list has the chosen period, so it would not show those from before. */}
        {period !== 'all' ? null : (
          <Link to={sessionsPath(used)} className={`-mr-2 ${QUIET_ACTION}`}>
            All {data?.total ?? used_sessions}
            <ArrowRight aria-hidden="true" className="h-3 w-3" />
          </Link>
        )}
      </div>
      {data ? (
        <ul className="-mx-2 my-0 list-none p-0">
          {data.sessions.map(({ id, last_activity_at, repository, title }) => (
            <li key={id}>
              <Link
                to={sessionPath(id)}
                className="flex min-h-[32px] items-center gap-2.5 rounded-[6px] px-2 hover:bg-hover max-md:min-h-[40px]"
              >
                <ProjectIcon name={repository.name} tint={lookOf(repository.id).tint} />
                <span className="min-w-0 flex-1 truncate">
                  {titleOf({ last_activity_at, title })}
                </span>
                <span className="max-w-[35%] shrink-0 truncate text-xs text-fg-3">
                  {fullName(repository)}
                </span>
                <span className="w-8 shrink-0 text-right text-xs text-fg-3">
                  {shortAge(last_activity_at, now)}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      ) : error ? (
        <LoadError
          title="Could not load its sessions."
          error={error}
          onRetry={() => void refetch()}
          retrying={isFetching}
        />
      ) : (
        <Waiting className="h-[160px]" />
      )}
    </section>
  );
}
