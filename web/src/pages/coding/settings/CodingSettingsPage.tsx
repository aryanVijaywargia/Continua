import type { ReactNode } from 'react';
import { Check } from 'lucide-react';
import { useOutletContext } from 'react-router-dom';
import type { CodingStatus } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { formatBytes } from '../../../utils/format';
import { Action, PAGE, PageTitle, Planned, Switch } from '../kit';
import {
  LIST_POLL_MS,
  useCodingFacets,
  useCodingHealth,
  useCodingStatus,
  useGiveConsent,
  useTakeBackPermission,
} from '../queries';
import { useCodingView } from '../view';
import { AGENT_MARKS, AGENT_NAMES, plural } from '../words';
import { AgentHealth } from './AgentHealth';
import { Group, Row } from './Row';
import { StoredText } from './StoredText';

/** The view, what Continua reads and understands, and what it keeps. */
export function CodingSettingsPage() {
  useDocumentTitle('Settings of coding agents');
  const status = useOutletContext<CodingStatus>();
  useCodingStatus(LIST_POLL_MS);
  const { advanced, setAdvanced } = useCodingView();
  const projects = useCodingFacets().data?.repositories ?? [];

  return (
    <div className={PAGE}>
      <PageTitle>Settings</PageTitle>
      <Group title="View">
        <Row
          title="Advanced view"
          help="Off: summaries and pictures, with one link to the proof. On: also every session, each step and each tool call."
        >
          <span className="flex items-center gap-2.5 text-[13px] text-fg-2">
            {advanced ? 'On' : 'Off'}
            <Switch label="Show the advanced view" on={advanced} onChange={setAdvanced} />
          </span>
        </Row>
      </Group>
      <Agents status={status} />
      <Group
        title="Environments"
        lead="One environment is one machine where agents run. You will be able to look at one of them or at all."
      >
        <Row
          title="This computer"
          help="Reads the session files that the agents already keep here."
        >
          <State>Connected</State>
        </Row>
        <Row title="Another computer" help="Reads the sessions of a second machine that you own.">
          <Planned />
        </Row>
        <Row title="Cloud sessions" help="Sessions that ran on the servers of an agent.">
          <Planned />
        </Row>
      </Group>
      <Group title="Projects" lead="A project is one folder where an agent worked.">
        {projects.map(({ count, label, value }) => (
          <Row key={value} title={label ?? value}>
            <span className="text-[13px] tabular-nums text-fg-2">{plural(count, 'session')}</span>
          </Row>
        ))}
      </Group>
      <Group title="Changes that Continua may make">
        <Row
          title="Ask me first"
          help="Continua writes a draft. You decide, and you make the change."
        >
          <State>In use</State>
        </Row>
        <Row
          title="Full access"
          help="Continua makes the kinds of change that you allowed by itself, and lists each one so you can undo it."
        >
          <Planned />
        </Row>
      </Group>
      <StoredText status={status} />
    </div>
  );
}

function State({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-[13px] font-bold text-ok">
      <Check aria-hidden="true" className="h-4 w-4" />
      {children}
    </span>
  );
}

function Agents({ status }: { status: CodingStatus }) {
  const healthQuery = useCodingHealth();
  const consent = useGiveConsent();
  const takeBack = useTakeBackPermission();
  const allowed = status.projects ?? [];
  const error = consent.error ?? takeBack.error;
  const found = status.agents.filter((source) => source.found || source.consented);
  const read = status.agents.filter((source) => source.consented).map((source) => source.agent);
  return (
    <Group
      title="Agents"
      lead={
        <>
          Whose sessions Continua reads, and how much of them it understands. Last read{' '}
          <DateTime relative value={healthQuery.data?.last_read_at} />.
        </>
      }
    >
      {found.map((source) => {
        const health = healthQuery.data?.agents.find(({ agent }) => agent === source.agent);
        return (
          <Row
            key={source.agent}
            title={
              <>
                <span aria-hidden="true" className="inline-block w-[18px] text-fg-3">
                  {AGENT_MARKS[source.agent]}
                </span>
                {AGENT_NAMES[source.agent]}
              </>
            }
            help={
              source.consented ? (
                <span className="font-mono">{source.folder}</span>
              ) : (
                `${plural(source.files, 'file')} found, ${formatBytes(source.bytes)}, ${
                  allowed.length > 0 ? 'only the projects below are read.' : 'not read.'
                }`
              )
            }
            more={health ? <AgentHealth health={health} /> : null}
          >
            {source.consented ? (
              <State>Connected</State>
            ) : (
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
          </Row>
        );
      })}
      {allowed.map(({ id, name, path }) => (
        <Row
          key={id}
          title={`Only the project ${name}`}
          help={
            <>
              You allowed this in a check-up. When you take it back, your agents get no answers about
              this project. What Continua has read stays until you delete it.{' '}
              {path ? <span className="break-all font-mono">{path}</span> : null}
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
      ))}
      {['Gemini in Antigravity', 'Cursor'].map((name) => (
        <Row key={name} title={name} help="Next on the list.">
          <Planned />
        </Row>
      ))}
      {healthQuery.isError && !healthQuery.data ? (
        <p role="alert" className="mt-3 text-[13px] text-err">
          Could not load how much Continua understands: {healthQuery.error.message}
        </p>
      ) : null}
      {error ? (
        <p role="alert" className="mt-3 text-[13px] text-err">
          {error.message}
        </p>
      ) : null}
    </Group>
  );
}
