import { useState } from 'react';
import type { CodingAgentId, CodingStatus } from '../../api/coding';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { formatBytes } from '../../utils/format';
import { Action, PageTitle } from './kit';
import { useGiveConsent } from './queries';
import { AGENT_NAMES, plural } from './words';

/** The first visit. Continua counts the history files here, but opens none before the click. */
export function ConsentPage({ status }: { status: CodingStatus }) {
  useDocumentTitle('Coding agents');
  const found = status.agents.filter((source) => source.found);
  const [chosen, setChosen] = useState<ReadonlySet<CodingAgentId>>(
    () => new Set(found.map((source) => source.agent))
  );
  const [hideText, setHideText] = useState(status.settings.hide_text);
  const consent = useGiveConsent();
  const listOfAgents = status.agents.map(({ agent }) => AGENT_NAMES[agent]).join(' and ');

  const toggle = (agent: CodingAgentId) => {
    const next = new Set(chosen);
    if (!next.delete(agent)) next.add(agent);
    setChosen(next);
  };

  return (
    <div className="mx-auto w-full max-w-[760px] px-4 pb-16 pt-10 md:px-8 md:pt-16">
      <PageTitle>See what your coding agents did</PageTitle>
      <p className="m-0 mt-3 max-w-[58ch] text-[17px] leading-[1.5] text-fg-2">
        What they worked on, what went wrong without a warning, and what it cost. Continua reads the
        history that your agents already keep on this computer.
      </p>

      {found.length === 0 ? (
        <p className="mt-8 leading-[1.5] text-fg-2">
          No sessions yet. Continua looked for the folders of {listOfAgents} and found none. Work
          with one of them once, and open this page again.
        </p>
      ) : (
        <fieldset className="mt-9 border-0 p-0">
          <legend className="p-0 text-xs font-bold uppercase tracking-[0.06em] text-fg-3">
            Found on this computer
          </legend>
          <div className="mt-2 border-t border-line-strong">
            {found.map((source) => (
              <label
                key={source.agent}
                className="flex cursor-pointer flex-wrap items-baseline gap-x-3 border-b border-line py-3 hover:bg-soft"
              >
                <input
                  type="checkbox"
                  checked={chosen.has(source.agent)}
                  onChange={() => toggle(source.agent)}
                  className="h-4 w-4 translate-y-0.5 accent-[var(--accent)]"
                />
                <span className="w-32 font-bold text-fg">{AGENT_NAMES[source.agent]}</span>
                <span className="text-[13px] text-fg-2">
                  {plural(source.files, 'file')}, {formatBytes(source.bytes)}
                </span>
                <span className="ml-auto font-mono text-[12.5px] text-fg-3">{source.folder}</span>
                {source.deletes_after_days ? (
                  <span className="basis-full pl-7 pt-1 text-[13px] text-fg-2">
                    {AGENT_NAMES[source.agent]} deletes its own history after{' '}
                    {source.deletes_after_days} days by default. Continua keeps a copy.
                  </span>
                ) : null}
              </label>
            ))}
          </div>
        </fieldset>
      )}

      <label className="mt-6 flex max-w-[58ch] cursor-pointer items-start gap-3 text-[13px] leading-5 text-fg-2">
        <input
          type="checkbox"
          checked={hideText}
          onChange={(event) => setHideText(event.target.checked)}
          className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)]"
        />
        <span>
          <span className="font-bold text-fg">Store no text.</span> Keep only numbers, times and
          names of tools, without prompts, commands and results.
        </span>
      </label>

      <div className="mt-8 flex flex-wrap items-center gap-x-4 gap-y-2">
        <Action
          main
          disabled={chosen.size === 0}
          busy={consent.isPending}
          onClick={() => consent.mutate({ agents: [...chosen], hide_text: hideText })}
        >
          Read my sessions
        </Action>
        <span className="text-[13px] text-fg-3">
          The copy stays on this computer. You can delete it at any time.
        </span>
      </div>
      {consent.isError ? (
        <p role="alert" className="mt-3 text-[13px] text-err">
          {consent.error.message}
        </p>
      ) : null}
    </div>
  );
}
