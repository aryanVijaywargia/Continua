import { useState, type ReactNode } from 'react';
import { useOutletContext } from 'react-router-dom';
import type { CodingAgentHealth, CodingStatus } from '../../api/coding';
import { Btn } from '../../components/DebuggerKit';
import { SegmentedToggle } from '../../components/trace/SegmentedToggle';
import { DateTime } from '../../components/ui/DateTime';
import { PageHeader } from '../../components/ui/PageHeader';
import { LoadErrorState } from '../../components/ui/PageState';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { formatBytes } from '../../utils/format';
import { ConfirmDialog } from './ConfirmDialog';
import { SectionTitle } from './parts';
import {
  useCodingHealth,
  useDeleteCodingData,
  useGiveConsent,
  useUpdateCodingSettings,
} from './queries';
import { AGENT_NAMES, plural } from './words';

/** Under this part of known records, the numbers of an agent need a warning. */
const GOOD_COVERAGE = 0.99;

const UNKNOWN_LEVELS: Record<CodingAgentHealth['unknown'][number]['level'], string> = {
  record_type: 'new kind of record',
  subtype: 'new kind of system record',
  block_type: 'new kind of content',
  missing_field: 'missing field',
};

/** What Continua could read, how long it keeps it, and the way to delete all of it. */
export function ReaderPage() {
  useDocumentTitle('Reader');
  const status = useOutletContext<CodingStatus>();
  const healthQuery = useCodingHealth();
  const consent = useGiveConsent();
  const read = status.agents.filter((source) => source.consented).map((source) => source.agent);
  const unread = status.agents.filter((source) => source.found && !source.consented);

  return (
    <>
      <PageHeader
        title="Reader"
        description={
          <>
            How much of your agents’ history Continua understands. Last read{' '}
            <DateTime relative value={healthQuery.data?.last_read_at} />
          </>
        }
      />
      <div className="max-w-[920px] px-5 pb-16 pt-2">
        {healthQuery.isError ? (
          <LoadErrorState className="py-4" onRetry={() => void healthQuery.refetch()}>
            Could not load the state of the reader: {healthQuery.error.message}
          </LoadErrorState>
        ) : (
          healthQuery.data?.agents.map((health) => (
            <AgentHealth key={health.agent} health={health} />
          ))
        )}
        {unread.map((source) => (
          <div
            key={source.agent}
            className="flex flex-wrap items-center gap-3 border-b border-line py-4 text-[13px] text-fg-2"
          >
            <span className="font-medium text-fg">{AGENT_NAMES[source.agent]}</span>
            {plural(source.files, 'file')} found, not read.
            <Btn
              kind="secondary"
              size="sm"
              busy={consent.isPending}
              onClick={() => consent.mutate({ agents: [...read, source.agent] })}
            >
              Read these too
            </Btn>
          </div>
        ))}
        <StoredText status={status} />
      </div>
    </>
  );
}

function AgentHealth({ health }: { health: CodingAgentHealth }) {
  const share = health.records === 0 ? 1 : health.known_records / health.records;
  const good = share >= GOOD_COVERAGE;
  // Rounded down, so 99.96% does not read as all of it.
  const percent = Math.floor(share * 1000) / 10;
  const unchecked = health.versions.filter((version) => !version.checked);
  return (
    <section aria-label={AGENT_NAMES[health.agent]} className="border-b border-line py-5">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <SectionTitle>{AGENT_NAMES[health.agent]}</SectionTitle>
        <span className={`text-[13px] ${good ? 'text-fg-2' : 'font-medium text-warn'}`}>
          {percent}% of {plural(health.records, 'record')} understood
        </span>
      </div>
      <div aria-hidden="true" className="mt-2 flex h-[5px] gap-[2px]">
        <span className={good ? 'bg-ok' : 'bg-warn'} style={{ flex: health.known_records }} />
        {health.known_records < health.records ? (
          <span
            className="min-w-[4px] border border-line-strong"
            style={{ flex: health.records - health.known_records }}
          />
        ) : null}
      </div>
      <dl className="m-0 mt-3 grid grid-cols-[110px_minmax(0,1fr)] gap-y-1.5 text-[13px]">
        <dt className="text-fg-3">Files</dt>
        <dd className="m-0 text-fg">
          {health.files_read} read
          {health.files_failed > 0 ? `, ${health.files_failed} could not be read` : ''}
          {health.skipped_lines > 0
            ? `, ${plural(health.skipped_lines, 'broken line')} left out`
            : ''}
        </dd>
        <dt className="text-fg-3">Versions</dt>
        <dd className="m-0 flex flex-wrap gap-x-4 gap-y-1 text-fg">
          {health.versions.map((version) => (
            <span key={version.version}>
              <span className="font-mono text-xs">{version.version}</span>{' '}
              <span className={version.checked ? 'text-fg-2' : 'text-warn'}>
                {version.checked ? 'checked' : 'not checked yet'}
              </span>
            </span>
          ))}
        </dd>
        {health.unknown.length > 0 ? (
          <>
            <dt className="text-fg-3">Not known</dt>
            <dd className="m-0">
              <ul className="m-0 list-none space-y-0.5 p-0">
                {health.unknown.map((entry) => (
                  <li key={`${entry.level}-${entry.name}`} className="text-fg-2">
                    <span className="font-mono text-xs text-fg">{entry.name}</span> ×{entry.count},{' '}
                    {UNKNOWN_LEVELS[entry.level]}
                    {entry.first_version ? ` since ${entry.first_version}` : ''}
                  </li>
                ))}
              </ul>
            </dd>
          </>
        ) : null}
      </dl>
      {unchecked.length > 0 ? (
        <p className="m-0 mt-3 max-w-[64ch] text-[13px] leading-5 text-warn">
          Sessions of version {unchecked.map((version) => version.version).join(', ')} are marked
          “not checked” in the list. Their numbers can be wrong until Continua knows the new format.
        </p>
      ) : null}
    </section>
  );
}

const KEEP_CHOICES = [
  ['30', '30 days'],
  ['90', '90 days'],
  ['0', 'For ever'],
] as const;
type KeepDays = CodingStatus['settings']['keep_text_days'];

function StoredText({ status }: { status: CodingStatus }) {
  const { hide_text, keep_text_days } = status.settings;
  const update = useUpdateCodingSettings();
  const deletion = useDeleteCodingData();
  const [asking, setAsking] = useState<'hide' | 'shorten' | 'delete' | null>(null);
  const [nextDays, setNextDays] = useState<KeepDays>(keep_text_days);
  const close = () => setAsking(null);
  const keepFor = (days: KeepDays) => {
    // 0 keeps the text for ever, so every other choice is shorter.
    const shorter = days !== 0 && (keep_text_days === 0 || days < keep_text_days);
    if (!shorter) {
      update.mutate({ keep_text_days: days });
      return;
    }
    setNextDays(days);
    setAsking('shorten');
  };

  return (
    <section aria-labelledby="stored" className="pt-7">
      <SectionTitle id="stored">What Continua keeps</SectionTitle>
      <p className="m-0 mt-1 text-[13px] text-fg-2">
        {plural(status.import?.sessions ?? 0, 'session')}, {formatBytes(status.stored_bytes)}, in a
        file of its own on this computer.
      </p>
      <Setting
        title="Keep text for"
        help="Prompts, commands and results. Numbers and times stay until you delete them."
      >
        <SegmentedToggle
          label="Keep text for"
          options={KEEP_CHOICES}
          value={String(keep_text_days) as (typeof KEEP_CHOICES)[number][0]}
          onChange={(value) => keepFor(Number(value) as KeepDays)}
        />
      </Setting>
      <Setting
        title="Store no text"
        help={
          hide_text
            ? 'On. New sessions bring only numbers, times and names of tools.'
            : 'Keep only numbers, times and names of tools.'
        }
      >
        {hide_text ? (
          <Btn kind="secondary" size="sm" onClick={() => update.mutate({ hide_text: false })}>
            Store text again
          </Btn>
        ) : (
          <Btn kind="secondary" size="sm" onClick={() => setAsking('hide')}>
            Delete the text and store no more
          </Btn>
        )}
      </Setting>
      <Setting
        title="Delete everything"
        help="Continua’s copy of all sessions and findings. The files of your agents stay."
      >
        <Btn kind="secondary" size="sm" className="!text-err" onClick={() => setAsking('delete')}>
          Delete all sessions
        </Btn>
      </Setting>
      {update.isError ? (
        <p role="alert" className="mt-3 text-[13px] text-err">
          {update.error.message}
        </p>
      ) : null}
      {asking === 'hide' ? (
        <ConfirmDialog
          title="Delete the text of all sessions?"
          action="Delete the text"
          busy={update.isPending}
          error={update.error}
          onClose={close}
          onConfirm={() => update.mutate({ hide_text: true }, { onSuccess: close })}
        >
          Titles, prompts, commands and results go away, and Continua stores no new ones. Numbers
          and times stay. This cannot be undone.
        </ConfirmDialog>
      ) : null}
      {asking === 'shorten' ? (
        <ConfirmDialog
          title={`Keep text for ${nextDays} days only?`}
          action="Delete the older text"
          busy={update.isPending}
          error={update.error}
          onClose={close}
          onConfirm={() => update.mutate({ keep_text_days: nextDays }, { onSuccess: close })}
        >
          Prompts, commands and results that are older go away now. Numbers and times stay. This
          cannot be undone.
        </ConfirmDialog>
      ) : null}
      {asking === 'delete' ? (
        <ConfirmDialog
          title="Delete all sessions from Continua?"
          action="Delete all sessions"
          busy={deletion.isPending}
          error={deletion.error}
          onClose={close}
          onConfirm={() => deletion.mutate(undefined, { onSuccess: close })}
        >
          Continua deletes its copy of {plural(status.import?.sessions ?? 0, 'session')} and stops
          reading. Sessions that your agents have deleted themselves are then gone. This cannot be
          undone.
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

function Setting({ children, help, title }: { children: ReactNode; help: string; title: string }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 border-b border-line py-3.5">
      <div className="min-w-0">
        <h3 className="m-0 text-[13px] font-medium text-fg">{title}</h3>
        <p className="m-0 mt-0.5 text-xs text-fg-2">{help}</p>
      </div>
      {children}
    </div>
  );
}
