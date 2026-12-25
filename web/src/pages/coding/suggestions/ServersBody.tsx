import type { CodingClaim } from '../../../api/coding';
import { LoadError, Waiting } from '../kit';
import { useCodingExtensions } from '../queries';
import { CopyForAgent } from '../simple';
import { Failures } from '../tools/Failures';
import { OffSays, ServerOff } from '../tools/ServerOff';
import { isOwn, repairPrompt, serversOf } from '../tools/serverWords';
import { useAllTime } from '../view';
import { serverName } from '../words';
import { ServerLink } from '../tools/ServerLink';

/** The servers that fail: what the sessions show, a prompt for the agent, and the way to switch each off. */
export function ServersBody({ claims }: { claims: readonly CodingClaim[] }) {
  const scope = useAllTime();
  const { data, error, isError, refetch } = useCodingExtensions(scope);
  if (!data) {
    return isError ? (
      <LoadError title="Could not load the servers." error={error} onRetry={() => void refetch()} />
    ) : (
      <Waiting className="mt-4 h-[120px]" />
    );
  }
  const servers = serversOf(data.extensions, claims, [], scope.project).filter(
    (server) => server.claims.length > 0
  );
  return (
    <ul className="m-0 mt-2 list-none divide-y divide-line p-0">
      {servers.map((server) => (
        <li key={server.row.name} className="py-3 leading-[1.5]">
          <ServerLink name={server.row.name} />
          <div className="mt-1 max-w-[76ch] text-fg-2 [overflow-wrap:anywhere]">
            <Failures server={server} />
            <OffSays off={server.off} />
          </div>
          <p className="m-0 mt-2 max-w-[76ch] text-fg-2">
            Copy the prompt and paste it to your agent, which then looks for the reason.
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            <CopyForAgent
              main={servers.length === 1}
              label={isOwn(server) ? 'Copy repair prompt' : 'Copy prompt'}
              text={repairPrompt(server)}
              what={serverName(server.row.name)}
            />
            <ServerOff isNamed server={server} />
          </div>
        </li>
      ))}
    </ul>
  );
}
