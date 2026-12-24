import { useEffect, useRef } from 'react';
import { Navigate, useSearchParams } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { focusPage } from '../focusPage';
import { BackLink, InBar, LoadError, PAGE, PageTitle, PICKED_CARD, STACK, Waiting } from '../kit';
import { PageTabs } from '../overview';
import { useCodingClaims, useCodingCleanUp, useCodingExtensions } from '../queries';
import { Purpose } from '../simple';
import { isFirstTry, SERVERS_OFF, useToDo } from '../suggestions/toDo';
import { useKeepList } from '../useKeepList';
import { useShow, useWasToDo } from '../useShow';
import { useAllTime, useCodingView } from '../view';
import { serverName, serverPath, toDoPath, toolsPath } from '../words';
import { ServerCharts } from './ServerCharts';
import { ServerPeek } from './ServerPeek';
import { idOf, serversOf } from './serverWords';
import { ToolsOverview } from './ToolsOverview';
import { ToolTables } from './ToolTables';

const TWO_COLUMNS = '(min-width: 1417px)';
const TABLE_AND_ONE = '(min-width: 1800px)';
/** Which MCP servers fail or are never used, and who added each one. All else is a click deeper. */
export function ToolsPage() {
  const wasToDo = useWasToDo();
  return wasToDo ? <Navigate replace to={toDoPath('tools')} /> : <Tools />;
}

function Tools() {
  useDocumentTitle('Tools and MCP');
  const hasRoom = useMediaQuery(TWO_COLUMNS);
  const isLarge = useMediaQuery(TABLE_AND_ONE);
  const { advanced } = useCodingView();
  const [search] = useSearchParams();
  const wanted = search.get('server');
  const show = useShow();
  // A table needs more room than the panels of the overview.
  const isWide = show ? isLarge : hasRoom;
  const keep = useKeepList();
  const { entries, isPending } = useToDo();
  const scope = useAllTime();
  const serversQuery = useCodingExtensions(scope);
  const claimsQuery = useCodingClaims(scope);
  const cleanUp = useCodingCleanUp(scope);
  const leftFor = useRef<string>();
  // Back on the list without room for both, the Tab key goes on from the server that was open.
  useEffect(() => {
    if (wanted) {
      leftFor.current = isWide ? undefined : wanted;
    } else if (leftFor.current) {
      const link = document.getElementById(idOf(leftFor.current));
      if (link) link.focus();
      else focusPage();
      leftFor.current = undefined;
    }
  }, [isWide, wanted]);
  // All at once: what comes later would push the list down under the pointer.
  if (!serversQuery.data || isFirstTry(claimsQuery) || isFirstTry(cleanUp)) {
    return (
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle>Tools and MCP</PageTitle>
        <ForWhat />
        {serversQuery.isError ? (
          <LoadError
            title="Could not load the servers."
            error={serversQuery.error}
            onRetry={() => void serversQuery.refetch()}
          />
        ) : (
          <Waiting className="h-[420px]" />
        )}
      </div>
    );
  }
  const reading = cleanUp.data?.reading ?? false;
  const servers = serversOf(
    serversQuery.data.extensions,
    claimsQuery.data?.claims ?? [],
    cleanUp.data?.items ?? [],
    scope.project
  );
  const isKnown = claimsQuery.data && cleanUp.data && !reading && !isPending;
  const failing = servers.filter(({ claims }) => claims.length > 0);
  const picked = servers.find(({ row }) => row.name === wanted);
  // Without a server there is nothing to draw.
  const shown = show === 'time' && !advanced ? undefined : show;
  const peek = picked ? (
    <ServerPeek key={picked.row.name} isBeside={isWide} server={picked} />
  ) : null;
  if (peek && !isWide) {
    return (
      <div className={`${PAGE} ${STACK}`}>
        <InBar>
          <BackLink to={keep(toolsPath(shown))}>All servers</BackLink>
        </InBar>
        {peek}
      </div>
    );
  }
  const notes = (
    <>
      {reading ? (
        <p role="status" className="m-0 px-1 text-fg-2">
          Continua is still reading your sessions, so it can’t say yet which ones are never used.
        </p>
      ) : null}
      {claimsQuery.isError && !claimsQuery.data ? (
        <LoadError
          title="Could not look for servers that fail."
          error={claimsQuery.error}
          onRetry={() => void claimsQuery.refetch()}
        />
      ) : null}
      {cleanUp.isError && !cleanUp.data ? (
        <LoadError
          title="Could not look for servers that are never used."
          error={cleanUp.error}
          onRetry={() => void cleanUp.refetch()}
        />
      ) : null}
      {wanted && !picked ? (
        <p role="status" className="m-0 px-1 text-fg-2">
          {`${serverName(wanted)} is in no session that you are looking at.`}
        </p>
      ) : null}
    </>
  );
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Tools and MCP</PageTitle>
      <div className="-mb-2 flex flex-wrap items-center justify-between gap-x-6">
        <ForWhat />
        <PageTabs
          label="Tools and MCP"
          show={shown}
          tabs={[
            { name: 'Overview', to: toolsPath() },
            { name: 'All tools', of: 'all', to: toolsPath('all') },
            ...(advanced
              ? [{ name: 'Over time', of: 'time' as const, to: toolsPath('time') }]
              : []),
          ]}
          toDo={{
            count: entries.filter(({ area }) => area === 'tools').length,
            to: toDoPath('tools'),
          }}
        />
      </div>
      {shown ? (
        // The same box with and without a picked server, so that what is open stays open.
        <div
          className={
            picked ? 'grid items-start gap-5 grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]' : undefined
          }
        >
          <div className={STACK}>
            {shown === 'time' ? (
              <ServerCharts failing={failing.length} toOf={(name) => serverPath(name, 'time')} />
            ) : (
              <>
                {notes}
                <ToolTables picked={picked?.row.name} servers={servers} />
              </>
            )}
          </div>
          {peek ? <div className={PICKED_CARD}>{peek}</div> : null}
        </div>
      ) : (
        // With the room below a page, the panels would not fit into the window.
        <div className="-mb-7 flex flex-col gap-2.5">
          {notes}
          <ToolsOverview
            isKnown={Boolean(isKnown)}
            picked={picked?.row.name}
            servers={servers}
            off={entries.find(({ id }) => id === SERVERS_OFF)}
          >
            {peek ? <div className={PICKED_CARD}>{peek}</div> : null}
          </ToolsOverview>
        </div>
      )}
    </div>
  );
}

const ForWhat = () => (
  <Purpose
    of="tools"
    more="An MCP server gives your agent more tools. See which ones fail, and which ones nobody uses."
  >
    Do your agent’s tools work, and does it need them all?
  </Purpose>
);
