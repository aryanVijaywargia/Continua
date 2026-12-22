import type { ReactNode } from 'react';
import { Check } from 'lucide-react';
import { useOutletContext } from 'react-router-dom';
import type { CodingStatus } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { formatBytes } from '../../../utils/format';
import { Action, PageTitle, Planned, Switch, Waiting } from '../kit';
import { ProjectIcon } from '../ProjectIcon';
import { useProjectLook } from '../projectLook';
import {
  LIST_POLL_MS,
  useCodingFacets,
  useCodingHealth,
  useCodingStatus,
  useGiveConsent,
  useTakeBackPermission,
} from '../queries';
import { Group, NARROW_PAGE, Problem, Row } from '../Row';
import { useCodingView } from '../view';
import { AGENT_MARKS, AGENT_NAMES, plural } from '../words';
import { AgentHealth } from './AgentHealth';
import { StoredText } from './StoredText';

/** The view, what Continua reads and understands, and what it keeps. */
export function CodingSettingsPage() {
  useDocumentTitle('Settings of coding agents');
  const status = useOutletContext<CodingStatus>();
  useCodingStatus(LIST_POLL_MS);
  const { advanced, setAdvanced } = useCodingView();

  return (
    <div className={NARROW_PAGE}>
      <PageTitle>Settings</PageTitle>
      <Group title="View">
        <Row
          title="Advanced view"
          help="On: also every session, each step and each tool call. Off: summaries and pictures, with one link to the proof."
        >
          <Switch label="Show the advanced view" on={advanced} onChange={setAdvanced} />
        </Row>
      </Group>
      <Agents status={status} />
      <StoredText status={status} />
      <Group title="Changes that Continua may make">
        <Row
          title="Ask me first"
          help="Continua writes a draft. You decide, and you make the change."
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
  );
}

function Projects() {
  const { data, error } = useCodingFacets();
  const lookOf = useProjectLook();
  return (
    <Group title="Projects" note="A project is one folder where an agent worked.">
      {data ? null : error ? (
        <Problem>Could not load the projects: {error.message}</Problem>
      ) : (
        <Waiting className="h-[180px] !border-0 !bg-soft" />
      )}
      {data?.repositories.length === 0 ? (
        <p className="m-0 text-xs text-fg-3">No project yet.</p>
      ) : null}
      {data?.repositories.map(({ count, label, value }) => {
        const name = label ?? value;
        return (
          <Row
            key={value}
            title={
              <span className="flex items-center gap-2">
                <ProjectIcon name={name} tint={lookOf(value).tint} />
                {name}
              </span>
            }
          >
            <span className="text-xs text-fg-3">{plural(count, 'session')}</span>
          </Row>
        );
      })}
    </Group>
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
      note={
        healthQuery.data ? (
          <>
            Last read <DateTime relative value={healthQuery.data.last_read_at} />
          </>
        ) : null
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
                <span className="break-all font-mono">{source.folder}</span>
              ) : (
                `${plural(source.files, 'file')} found, ${formatBytes(source.bytes)}, ${
                  allowed.length > 0 ? 'only the projects below are read.' : 'not read.'
                }`
              )
            }
            more={
              health ? (
                <AgentHealth health={health} />
              ) : source.consented && healthQuery.isPending ? (
                <Waiting className="h-7 !border-0 !bg-soft" />
              ) : null
            }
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
              You allowed this in a check-up. When you take it back, your agents get no answers
              about this project. What Continua has read stays until you delete it.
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
      ))}
      <Row title="Gemini in Antigravity, and Cursor" help="Next on the list.">
        <Planned />
      </Row>
      {healthQuery.isError && !healthQuery.data ? (
        <Problem>Could not load how much Continua understands: {healthQuery.error.message}</Problem>
      ) : null}
      {error ? <Problem>{error.message}</Problem> : null}
    </Group>
  );
}
