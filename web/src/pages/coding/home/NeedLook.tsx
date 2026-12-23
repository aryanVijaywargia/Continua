import { Link } from 'react-router-dom';
import { Card, CardHead, LoadError, QUIET_ACTION, Waiting } from '../kit';
import { useSomeCodingSessions } from '../queries';
import { SessionsTable } from '../SessionsTable';
import { sessionsPath } from '../sessionsSearch';
import { useCodingView } from '../view';

const SHOWN = 7;

/** The last sessions with a problem. */
export function NeedLook() {
  const { query } = useCodingView();
  const sessions = useSomeCodingSessions({ ...query, problem: true, limit: SHOWN });
  if (!sessions.data) {
    return sessions.isError ? (
      <LoadError
        title="Could not load the sessions."
        error={sessions.error}
        onRetry={() => void sessions.refetch()}
        retrying={sessions.isFetching}
      />
    ) : (
      <Waiting className="h-[346px]" />
    );
  }
  const { sessions: shown, total } = sessions.data;
  return (
    <Card labelledBy="need-look" className="!pb-1.5">
      <CardHead id="need-look" title="Sessions that need a look">
        {total > 0 ? (
          <Link to={sessionsPath({ problem: true })} className={`-mr-2 ${QUIET_ACTION}`}>
            {total > SHOWN ? `All ${total.toLocaleString('en-US')}` : 'Open the list'}
            <span className="sr-only"> of the sessions with a problem</span>
          </Link>
        ) : null}
      </CardHead>
      {total > 0 ? (
        <SessionsTable label="Sessions that need a look" sessions={shown} />
      ) : (
        <p className="m-0 mb-2 text-fg-3">Continua saw no session with a problem in this time.</p>
      )}
    </Card>
  );
}
