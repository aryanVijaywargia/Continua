import { useState, type ReactNode } from 'react';
import { Lock } from 'lucide-react';
import type { CodingAgentId, CodingStatus } from '../../api/coding';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { formatBytes } from '../../utils/format';
import { Action, Card, PageTitle } from './kit';
import { useGiveConsent } from './queries';
import { ONE_CARD_PAGE, Problem } from './Row';
import { AGENT_NAMES, LIST, plural } from './words';

/** The first visit. Continua counts the history files here, but opens none before the click. */
export function ConsentPage({ status }: { status: CodingStatus }) {
  useDocumentTitle('Coding agents');
  const found = status.agents.filter((source) => source.found);
  const [chosen, setChosen] = useState<ReadonlySet<CodingAgentId>>(
    () => new Set(found.map((source) => source.agent))
  );
  const [hideText, setHideText] = useState(status.settings.hide_text);
  const consent = useGiveConsent();
  const listOfAgents = LIST.format(status.agents.map(({ agent }) => AGENT_NAMES[agent]));

  const toggle = (agent: CodingAgentId) => {
    const next = new Set(chosen);
    if (!next.delete(agent)) next.add(agent);
    setChosen(next);
  };

  return (
    <div className={ONE_CARD_PAGE}>
      <Card className="!p-4 md:!p-6">
        <PageTitle>See what your coding agents did</PageTitle>
        <p className="m-0 mt-1.5 text-fg-2">
          What they worked on, what went wrong without a warning, and what it cost. Continua reads
          the history that your agents already keep on this computer.
        </p>

        {found.length === 0 ? (
          <p className="m-0 mt-5 border-t border-line pt-4 text-fg-2">
            No sessions yet. Continua looked for the folders of {listOfAgents} and found none. Work
            with one of them once, and open this page again.
          </p>
        ) : (
          <fieldset className="m-0 mt-5 min-w-0 border-0 p-0">
            <legend className="mb-1 p-0 text-xs font-medium text-fg-3">
              Found on this computer
            </legend>
            {found.map((source) => (
              <Choice
                key={source.agent}
                checked={chosen.has(source.agent)}
                onChange={() => toggle(source.agent)}
                title={AGENT_NAMES[source.agent]}
                end={`${plural(source.files, 'file')}, ${formatBytes(source.bytes)}`}
              >
                <span className="block break-all font-mono">{source.folder}</span>
                {source.deletes_after_days ? (
                  <span className="block">
                    {AGENT_NAMES[source.agent]} deletes its own history after{' '}
                    {source.deletes_after_days} days by default. Continua keeps a copy.
                  </span>
                ) : null}
              </Choice>
            ))}
          </fieldset>
        )}

        <div className="mt-3 border-t border-line-strong pt-1.5">
          <Choice checked={hideText} onChange={() => setHideText(!hideText)} title="Store no text">
            Keep only numbers, times and names of tools, without prompts, commands and results.
          </Choice>
        </div>

        <Action
          main
          className="mt-3 w-full !min-h-[40px] !text-[13px]"
          disabled={chosen.size === 0}
          busy={consent.isPending}
          onClick={() => consent.mutate({ agents: [...chosen], hide_text: hideText })}
        >
          Read my sessions
        </Action>
        {consent.isError ? <Problem>{consent.error.message}</Problem> : null}
        <p className="m-0 mt-3 flex items-center justify-center gap-1.5 text-xs text-fg-3">
          <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          The copy stays on this computer. You can delete it at any time.
        </p>
      </Card>
    </div>
  );
}

function Choice({
  checked,
  children,
  end,
  onChange,
  title,
}: {
  checked: boolean;
  children: ReactNode;
  /** At the end of the line of the title. */
  end?: string;
  onChange: () => void;
  title: string;
}) {
  return (
    <label className="flex cursor-pointer items-start gap-3 border-line py-2.5 [&+&]:border-t">
      <input
        type="checkbox"
        checked={checked}
        onChange={onChange}
        className="m-0 mt-0.5 h-4 w-4 shrink-0 cursor-pointer accent-[var(--block)]"
      />
      <span className="min-w-0 flex-1 text-xs leading-[1.5] text-fg-3">
        <span className="flex flex-wrap items-baseline justify-between gap-x-3">
          <span className="text-[13px] font-medium text-fg">{title}</span>
          {end ? <span className="text-fg-2">{end}</span> : null}
        </span>
        {children}
      </span>
    </label>
  );
}
