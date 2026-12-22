import type { CodingAgentId } from '../../../api/coding';
import { Segmented } from '../kit';
import { useCodingFacets } from '../queries';
import { useScopeName } from '../useScopeName';
import { PERIODS, useCodingView } from '../view';
import { AGENT_MARKS, AGENT_NAMES } from '../words';

const ALL_AGENTS = 'all';

/** Says what every number on the page is about, and changes it. */
export function TopBar() {
  const { agent, period, setAgent, setPeriod } = useCodingView();
  const scopeName = useScopeName();
  const agents = (useCodingFacets().data?.agents ?? []).map(({ value }) => value as CodingAgentId);

  return (
    <div className="z-30 flex flex-wrap items-center gap-x-3.5 gap-y-2 border-b border-line bg-ground px-4 py-2.5 md:px-8 min-[920px]:sticky min-[920px]:top-0">
      <p className="m-0 mr-auto min-w-0 text-fg-2">
        Showing <strong className="font-bold text-fg">{scopeName}</strong> on this computer
      </p>
      <Segmented
        label="Period"
        value={period}
        onChange={setPeriod}
        options={PERIODS.map(({ id, label }) => ({ value: id, label }))}
      />
      {agents.length > 1 ? (
        <Segmented
          label="Agent"
          value={agent ?? ALL_AGENTS}
          onChange={(value) => setAgent(value === ALL_AGENTS ? undefined : value)}
          options={[
            { value: ALL_AGENTS, label: 'All agents' },
            ...agents.map((value) => ({
              value,
              label: (
                <>
                  <span aria-hidden="true">{AGENT_MARKS[value]}</span> {AGENT_NAMES[value]}
                </>
              ),
            })),
          ]}
        />
      ) : null}
    </div>
  );
}
