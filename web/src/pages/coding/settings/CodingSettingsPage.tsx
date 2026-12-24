import type { ReactNode } from 'react';
import { Check } from 'lucide-react';
import { useOutletContext } from 'react-router-dom';
import type { CodingStatus } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { formatBytes } from '../../../utils/format';
import { Action, Card, PAGE, PageTitle, Planned, STACK, Switch, Waiting } from '../kit';
import { fullName, useProjects } from '../projectLook';
import {
  CHANGE_POLL_MS,
  useCodingHealth,
  useCodingStatus,
  useGiveConsent,
  useTakeBackPermission,
} from '../queries';
import { COLUMNS, Group, Problem, Row } from '../Row';
import { Purpose } from '../simple';
import { useCodingView } from '../view';
import { AGENT_MARKS, AGENT_NAMES, AGENT_NOTES, plural } from '../words';
import { AgentHealth } from './AgentHealth';
import { HelperRow } from './HelperRow';
import { Projects } from './Projects';
import { StoredText } from './StoredText';

/** The view, what Continua reads and understands, and what it keeps. */
export function CodingSettingsPage() {
  useDocumentTitle('Settings of coding agents');
  const status = useOutletContext<CodingStatus>();
  useCodingStatus(CHANGE_POLL_MS);
  const { advanced, setAdvanced } = useCodingView();

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Settings</PageTitle>
      <Purpose
        of="settings"
        more="See which agents it reads and what it may change on this computer, and choose how long it keeps the text of your sessions."
      >
        What may Continua read, keep and change?
      </Purpose>
      <Agents status={status} />
      <div className={COLUMNS}>
        <Group title="View">
          <Row
            title="Advanced view"
            help="On: also each step, each tool call and more tables. Off: summaries and pictures, with one link to the proof."
          >
            <Switch label="Show the advanced view" on={advanced} onChange={setAdvanced} />
          </Row>
        </Group>
        <StoredText status={status} />
        <Group title="Changes that Continua may make">
          <HelperRow />
          <Row
            title="Ask me first"
            help="Continua changes a file only when you press a button for it. You can undo each change."
          >
            <State>In use</State>
          </Row>
          <Row
            title="Full access"
            help="It makes the kinds of change that you allowed, and lists each one so you can undo it."
          >
            <Planned />
          </Row>
        </Group>
        <Group title="Environments" note="One environment is one machine where agents run.">
          <Row
            title="This computer"
            help="Reads the session files that the agents already keep here."
          >
            <State>Connected</State>
          </Row>
          <Row
            title="Another computer, and cloud sessions"
            help="A second machine that you own, and what ran on the servers of an agent."
          >
            <Planned />
          </Row>
        </Group>
        <Projects />
      </div>
    </div>
  );
}

function State({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-xs font-medium text-ok">
      <Check aria-hidden="true" className="h-3.5 w-3.5" />
      {children}
    </span>
  );
}

function Agents({ status }: { status: CodingStatus }) {
  const known = useProjects().projects;
  const healthQuery = useCodingHealth();
  const consent = useGiveConsent();
  const takeBack = useTakeBackPermission();
  const allowed = status.projects ?? [];
  const error = consent.error ?? takeBack.error;
  // Those that wait for a permission are first.
  const found = status.agents
    .filter((source) => source.found || source.consented)
    .sort((a, b) => Number(a.consented) - Number(b.consented));
  const read = status.agents.filter((source) => source.consented).map((source) => source.agent);
  return (
    <section aria-label="Agents" className={STACK}>
      <div className="grid items-stretch gap-3 min-[864px]:grid-cols-2 min-[1800px]:grid-cols-4">
        {found.map((source) => {
          const health = healthQuery.data?.agents.find(({ agent }) => agent === source.agent);
          return (
            <Card key={source.agent} label={AGENT_NAMES[source.agent]} className="!pb-3">
              <div className="flex min-h-7 items-center gap-2">
                <span aria-hidden="true" className="text-fg-2">
                  {AGENT_MARKS[source.agent]}
                </span>
                <h2 className="m-0 text-[15px] font-semibold">{AGENT_NAMES[source.agent]}</h2>
                <span className="ml-auto">
                  {source.consented ? <State>Connected</State> : null}
                </span>
              </div>
              <p className="m-0 mb-1 text-xs text-fg-3">
                {source.consented ? (
                  <span className="break-all font-mono text-[11px]">{source.folder}</span>
                ) : (
                  `${plural(source.files, 'file')} found, ${formatBytes(source.bytes)}, ${
                    health && allowed.length > 0 ? 'only the projects below are read.' : 'not read.'
                  }`
                )}
              </p>
              {source.consented ? null : (
                <Action
                  busy={consent.isPending}
                  onClick={() => {
                    takeBack.reset();
                    consent.mutate({ agents: [...read, source.agent] });
                  }}
                >
                  Read all sessions
                </Action>
              )}
              {AGENT_NOTES[source.agent] ? (
                <p className="m-0 mt-1 text-xs text-fg-3">{AGENT_NOTES[source.agent]}</p>
              ) : null}
              {health ? (
                <AgentHealth health={health} />
              ) : source.consented && healthQuery.isPending ? (
                <Waiting className="h-7 !border-0 !bg-soft" />
              ) : null}
            </Card>
          );
        })}
      </div>
      {healthQuery.data ? (
        <p className="m-0 text-xs text-fg-3">
          Last read <DateTime relative value={healthQuery.data.last_read_at} />
        </p>
      ) : null}
      {allowed.length > 0 ? (
        <Group title="Only these projects">
          {allowed.map((repository) => {
            const { id, path } = repository;
            const name = fullName(known?.find((project) => project.id === id) ?? repository);
            return (
              <Row
                key={id}
                title={`Only the project ${name}`}
                help={
                  <>
                    You allowed this in a check-up. When you take it back, your agents get no
                    answers about this project. What Continua has read stays until you delete it.
                    {path ? <span className="block break-all font-mono">{path}</span> : null}
                  </>
                }
              >
                <Action
                  aria-label={`Take back the permission for ${name}`}
                  busy={takeBack.isPending}
                  onClick={() => {
                    consent.reset();
                    takeBack.mutate(id);
                  }}
                >
                  Take back
                </Action>
              </Row>
            );
          })}
        </Group>
      ) : null}
      {healthQuery.isError && !healthQuery.data ? (
        <Problem>Could not load how much Continua understands: {healthQuery.error.message}</Problem>
      ) : null}
      {error ? <Problem>{error.message}</Problem> : null}
    </section>
  );
}
