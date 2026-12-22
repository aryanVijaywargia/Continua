import { useState } from 'react';
import type { CodingAgentId, CodingStatus } from '../../api/coding';
import { Btn } from '../../components/DebuggerKit';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { formatBytes } from '../../utils/format';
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

  const toggle = (agent: CodingAgentId) => {
    const next = new Set(chosen);
    if (!next.delete(agent)) next.add(agent);
    setChosen(next);
  };

  return (
    <div className="w-full max-w-[720px] px-5 pb-16 pt-10 md:px-10 md:pt-16">
      <h1 className="m-0 font-condensed text-[34px] font-semibold leading-[1.1] tracking-[-0.015em] text-fg">
        See what your coding agents did
      </h1>
      <p className="mt-3 max-w-[58ch] text-[15px] leading-6 text-fg-2">
        Where the time and the tokens went, and what went wrong without a warning. Continua reads
        the history that your agents already keep on this computer.
      </p>

      {found.length === 0 ? (
        <p className="mt-8 text-[13px] text-fg-2">
          There is no history of a coding agent on this computer yet.
        </p>
      ) : (
        <fieldset className="mt-9 border-0 p-0">
          <legend className="p-0 text-xs text-fg-3">Found on this computer</legend>
          <div className="mt-2 border-t border-line-strong">
            {found.map((source) => (
              <label
                key={source.agent}
                className="flex cursor-pointer flex-wrap items-baseline gap-x-3 border-b border-line py-3 hover:bg-hover"
              >
                <input
                  type="checkbox"
                  checked={chosen.has(source.agent)}
                  onChange={() => toggle(source.agent)}
                  className="h-4 w-4 translate-y-0.5 accent-[var(--accent)]"
                />
                <span className="w-28 text-[15px] font-medium text-fg">
                  {AGENT_NAMES[source.agent]}
                </span>
                <span className="font-mono text-xs text-fg-2">
                  {plural(source.files, 'file')}, {formatBytes(source.bytes)}
                </span>
                <span className="ml-auto font-mono text-xs text-fg-3">{source.folder}</span>
                {source.deletes_after_days ? (
                  <span className="basis-full pl-7 pt-1 text-xs text-fg-2">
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
          <span className="font-medium text-fg">Store no text.</span> Keep only numbers, times and
          names of tools, without prompts, commands and results.
        </span>
      </label>

      <div className="mt-8 flex flex-wrap items-center gap-x-4 gap-y-2">
        <Btn
          kind="primary"
          size="lg"
          disabled={chosen.size === 0}
          busy={consent.isPending}
          onClick={() => consent.mutate({ agents: [...chosen], hide_text: hideText })}
        >
          Read my sessions
        </Btn>
        <span className="text-xs text-fg-3">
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
