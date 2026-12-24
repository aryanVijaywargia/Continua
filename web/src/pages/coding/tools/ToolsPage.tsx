import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Power, Wrench } from 'lucide-react';
import { Link, useSearchParams } from 'react-router-dom';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import {
  BackLink,
  InBar,
  LoadError,
  PAGE,
  PageTitle,
  PICKED_CARD,
  QUIET_ACTION,
  SECOND_ACTION,
  STACK,
  Waiting,
} from '../kit';
import { focusPage } from '../focusPage';
import { useCodingClaims, useCodingCleanUp, useCodingExtensions, useCodingTools } from '../queries';
import { Answer, Block, CopyForAgent, Fold, Item, LookUp, Purpose } from '../simple';
import { useAllTime, useCodingView } from '../view';
import { hasNoName, PATHS, plural, serverName } from '../words';
import { BuiltInTools } from './BuiltInTools';
import { FailingCommands } from './FailingCommands';
import { Failures } from './Failures';
import { ServerCharts } from './ServerCharts';
import { OffFor, ServerOff } from './ServerOff';
import { ServerPeek } from './ServerPeek';
import {
  faultsIn,
  idleText,
  isOwn,
  markOf,
  namesOf,
  ORIGINS,
  repairPrompt,
  serversOf,
  usedText,
  type Server,
} from './serverWords';

const TWO_COLUMNS = '(min-width: 1417px)';
const NAME =
  'font-mono text-[12.5px] underline decoration-fg-3 underline-offset-[4px] hover:decoration-fg max-md:-my-1 max-md:inline-block max-md:py-1';
/** So many of a group are in view before the person asks for more. */
const FIRST = 5;

const LIST = 'm-0 list-none divide-y divide-line p-0';

const idOf = (name: string) => `server-${name}`;
const toOf = (name: string) => `${PATHS.tools}?server=${encodeURIComponent(name)}`;

/** Which MCP servers fail or are never used, and who added each one. All else is a click deeper. */
export function ToolsPage() {
  useDocumentTitle('Tools and MCP');
  const isWide = useMediaQuery(TWO_COLUMNS);
  const { advanced } = useCodingView();
  const [search] = useSearchParams();
  const wanted = search.get('server');
  const scope = useAllTime();
  const serversQuery = useCodingExtensions(scope);
  const claimsQuery = useCodingClaims(scope);
  const cleanUp = useCodingCleanUp(scope);
  const leftFor = useRef<string>();
  /** The server that was open last. What is folded stays open around it. */
  const [last, setLast] = useState(wanted);
  // Back on the list without room for both, the Tab key goes on from the server that was open.
  useEffect(() => {
    if (wanted) {
      leftFor.current = isWide ? undefined : wanted;
      setLast(wanted);
    }
    if (!wanted && leftFor.current) {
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
  const isKnown = claimsQuery.data && cleanUp.data && !reading;
  const failing = servers.filter(({ claims }) => claims.length > 0);
  const others = servers.filter(({ claims, idleFor }) => claims.length === 0 && idleFor.length > 0);
  /** Those that the same agents never used are one thing to do. */
  const idle = [...new Set(others.map((server) => idleText(server)))].map((text) =>
    others.filter((server) => idleText(server) === text)
  );
  // The person who chose a project wants to see what is there, also when it is a temporary one.
  const isTemporary = ({ row }: Server) => Boolean(row.only_temporary && !scope.project?.length);
  const temporary = servers.filter(isTemporary);
  const nameless = servers.filter((one) => !isTemporary(one) && hasNoName(one.row.name));
  const named = servers.filter((one) => !isTemporary(one) && !hasNoName(one.row.name));
  const picked = servers.find(({ row }) => row.name === wanted);
  const peek = picked ? (
    <ServerPeek key={picked.row.name} isBeside={isWide} server={picked} />
  ) : null;
  if (peek && !isWide) {
    return (
      <div className={`${PAGE} ${STACK}`}>
        <InBar>
          <BackLink to={PATHS.tools}>All servers</BackLink>
        </InBar>
        {peek}
      </div>
    );
  }
  const hasOpened = (list: readonly Server[]) => list.some(({ row }) => row.name === last);
  const row = (server: Server) => (
    <Item
      key={server.row.name}
      mark={markOf(server)}
      title={<ServerLink id={idOf(server.row.name)} server={server} isPicked={server === picked} />}
      why={server.idleFor.length > 0 ? `${idleText(server)}.` : undefined}
      action={<span className="text-fg-2">{usedText(server)}</span>}
    />
  );
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Tools and MCP</PageTitle>
      <ForWhat />
      {/* The same box with and without a picked server, so that what is open stays open. */}
      <div
        className={
          picked
            ? 'grid items-start gap-5 min-[1417px]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]'
            : undefined
        }
      >
        <div className={STACK}>
          {servers.length === 0 ? (
            <Answer more="Choose more projects, or all agents, at the top.">
              No MCP servers here.
            </Answer>
          ) : (
            <Answer
              more={
                advanced
                  ? 'This is about all time, and the charts below about the chosen period.'
                  : undefined
              }
            >
              {faultsIn(failing.length, others.length) ??
                (isKnown
                  ? 'No fault found in your MCP servers so far'
                  : plural(servers.length, 'MCP server'))}
            </Answer>
          )}
          {reading ? (
            <p role="status" className="m-0 px-1 text-fg-2">
              Continua is still reading your sessions, so it can’t say yet which ones are never
              used.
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
          {failing.length > 0 ? (
            <Block
              icon={Wrench}
              title="Repair"
              note="Fails often. Copy the prompt and paste it to your agent, which then looks for the reason."
            >
              {failing.map((server) => (
                <Item
                  key={server.row.name}
                  mark="repair"
                  title={<ServerLink server={server} isPicked={server === picked} />}
                  why={
                    <>
                      <Failures server={server} />
                      <OffFor off={server.off} />
                    </>
                  }
                  action={
                    <div className="flex flex-wrap gap-2">
                      <CopyForAgent
                        label={isOwn(server) ? 'Copy repair prompt' : 'Copy prompt'}
                        text={repairPrompt(server)}
                        what={serverName(server.row.name)}
                      />
                      <ServerOff isNamed server={server} />
                    </div>
                  }
                />
              ))}
            </Block>
          ) : null}
          {idle.length > 0 ? (
            <Block
              icon={Power}
              title="Consider switching off"
              note="Loaded in your sessions, but never used by the agent that is named here."
            >
              {idle.map((group) => (
                <Item
                  key={group[0].row.name}
                  mark="decide"
                  title={
                    group.length === 1 ? (
                      <ServerLink server={group[0]} isPicked={group[0] === picked} />
                    ) : (
                      namesOf(group)
                    )
                  }
                  why={
                    <>
                      {`${idleText(group[0], group.length === 1 ? 'it' : 'them')}.`}
                      {group.length === 1 ? <OffFor off={group[0].off} /> : null}
                    </>
                  }
                  action={
                    group.length === 1 && group[0].off ? (
                      <ServerOff isNamed server={group[0]} />
                    ) : (
                      <Link to={PATHS.switchOff} className={SECOND_ACTION}>
                        Choose which to switch off
                      </Link>
                    )
                  }
                />
              ))}
            </Block>
          ) : null}
          {servers.length > 0 ? (
            <LookUp
              title={`Your MCP servers (${servers.length})`}
              note="Who added each one, and how often your agents used it. Click a name to see more."
            >
              {ORIGINS.map(({ has, note, title }) => (
                <Group
                  key={title}
                  title={title}
                  note={note}
                  servers={named.filter((server) => has(server.row.origin))}
                  hasOpened={hasOpened}
                >
                  {row}
                </Group>
              ))}
              {nameless.length > 0 ? (
                <Fold
                  isOpen={hasOpened(nameless)}
                  title={`${plural(nameless.length, 'connector')} without a name`}
                  note="The sessions have only an id of them"
                >
                  <ul className={LIST}>{nameless.map(row)}</ul>
                </Fold>
              ) : null}
              {temporary.length > 0 ? (
                <Fold
                  isOpen={hasOpened(temporary)}
                  title={`${plural(temporary.length, 'server')} of temporary folders`}
                  note="Only sessions in temporary folders had them"
                >
                  <ul className={LIST}>{temporary.map(row)}</ul>
                </Fold>
              ) : null}
            </LookUp>
          ) : null}
          <OtherTools />
          {advanced ? <ServerCharts failing={failing.length} toOf={toOf} /> : null}
        </div>
        {peek ? <div className={PICKED_CARD}>{peek}</div> : null}
      </div>
    </div>
  );
}

/** Not after a failure, so that one part that fails does not hold back the others. */
const isFirstTry = (query: { isFetched: boolean; failureCount: number }) =>
  !query.isFetched && query.failureCount === 0;

const ForWhat = () => (
  <Purpose
    of="tools"
    more="An MCP server gives your agent more tools. See which ones fail, and which ones nobody uses."
  >
    Do your agent’s tools work, and does it need them all?
  </Purpose>
);

const ServerLink = ({
  id,
  isPicked,
  server: { row },
}: {
  id?: string;
  isPicked: boolean;
  server: Server;
}) => (
  <Link
    id={id}
    to={toOf(row.name)}
    replace={isPicked}
    aria-current={isPicked ? 'true' : undefined}
    className={NAME}
  >
    {serverName(row.name)}
  </Link>
);

function Group({
  children,
  hasOpened,
  note,
  servers,
  title,
}: {
  children: (server: Server) => ReactNode;
  hasOpened: (list: readonly Server[]) => boolean;
  note: string;
  servers: readonly Server[];
  title: string;
}) {
  const [all, setAll] = useState(() => hasOpened(servers.slice(FIRST)));
  if (servers.length === 0) return null;
  return (
    <Block title={`${title} (${servers.length})`} note={note}>
      {servers.slice(0, all ? undefined : FIRST).map(children)}
      {servers.length > FIRST ? (
        <li className="py-1.5">
          <button
            type="button"
            aria-expanded={all}
            onClick={() => setAll(!all)}
            className={`-ml-2 ${QUIET_ACTION}`}
          >
            {all ? 'Show less' : `Show ${servers.length - FIRST} more`}
          </button>
        </li>
      ) : null}
    </Block>
  );
}

/** What the agent has without a server: its commands and its own tools. */
function OtherTools() {
  const { data, error, isError, isFetching, refetch } = useCodingTools(useAllTime());
  if (!data) {
    return isError ? (
      <LoadError
        title="Could not load the built-in tools and the commands."
        error={error}
        onRetry={() => void refetch()}
        retrying={isFetching}
      />
    ) : (
      <Waiting className="h-[96px]" />
    );
  }
  if (data.commands.length + data.built_in.length === 0) return null;
  return (
    <LookUp
      title="Tools without a server"
      note="What your agents have on their own: the terminal, and tools such as Read and Edit."
    >
      {data.commands.length > 0 ? (
        <Fold title="Commands that fail most" note="In the terminal">
          <FailingCommands commands={data.commands} />
        </Fold>
      ) : null}
      {data.built_in.length > 0 ? (
        <Fold title="Built-in tools" note="How often each one is used, and how often it fails">
          <BuiltInTools tools={data.built_in} />
        </Fold>
      ) : null}
    </LookUp>
  );
}
