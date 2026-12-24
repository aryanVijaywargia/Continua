import type { ReactNode } from 'react';
import { Activity, Monitor, type LucideIcon } from 'lucide-react';
import { NavLink } from 'react-router-dom';
import { Switch } from '../kit';
import { useOpenSetups } from '../oneSetup/useOpenSetups';
import { SECTION_ICONS } from '../sections';
import { problemsOf } from '../suggestions/kinds';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useCodingView } from '../view';
import { PATHS } from '../words';
import { ProjectPicker } from './ProjectPicker';

const ROW =
  'flex min-h-[30px] items-center gap-[9px] rounded-[6px] px-2 text-[13px] text-fg-2 max-[1103px]:min-h-[40px]';

export function SideMenu() {
  const { advanced, setAdvanced } = useCodingView();
  const { open } = useSuggestions();
  const isTwoSetups = useOpenSetups().length > 0;

  return (
    <div className="flex flex-1 flex-col gap-3 max-[1103px]:pt-3">
      <ProjectPicker />
      <nav aria-label="Sections" className="flex flex-col gap-px">
        <Section to={PATHS.home} icon={SECTION_ICONS.home} end>
          Home
        </Section>
        <Section to={PATHS.sessions} icon={SECTION_ICONS.sessions}>
          Sessions
        </Section>
        <Section to={PATHS.skills} icon={SECTION_ICONS.skills}>
          Skills
        </Section>
        <Section to={PATHS.tools} icon={SECTION_ICONS.tools}>
          Tools and MCP
        </Section>
        <Section to={PATHS.evals} icon={SECTION_ICONS.evals}>
          Evals
        </Section>
        <Section
          to={PATHS.suggestions}
          icon={SECTION_ICONS.suggestions}
          count={problemsOf(open).length + (isTwoSetups ? 1 : 0)}
        >
          Suggestions
        </Section>
        <Section to={PATHS.connect} icon={SECTION_ICONS.connect}>
          Connect an agent
        </Section>
      </nav>
      {/* Stays in view in a low window. */}
      <div className="mt-auto flex flex-col gap-px border-t border-line bg-rail pt-3 -mb-3 pb-3 min-[1104px]:sticky min-[1104px]:-bottom-3">
        <div className={ROW} title="Every step of a session, and its raw log">
          <span className="flex-1">Advanced view</span>
          <Switch label="Advanced view" on={advanced} onChange={setAdvanced} />
        </div>
        <Section to={PATHS.settings} icon={SECTION_ICONS.settings}>
          Settings
        </Section>
        <Section to="/traces" icon={Activity}>
          Traces and engine
        </Section>
        <div className={`${ROW} !text-fg-3`} title="The machine whose sessions you see">
          <Monitor aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0" />
          This computer
        </div>
      </div>
    </div>
  );
}

function Section({
  children,
  count = 0,
  end,
  icon: Icon,
  to,
}: {
  children: ReactNode;
  count?: number;
  end?: boolean;
  icon: LucideIcon;
  to: string;
}) {
  return (
    <NavLink
      to={to}
      end={end}
      className={`${ROW} hover:bg-hover aria-[current=page]:bg-sel aria-[current=page]:font-medium aria-[current=page]:text-fg`}
    >
      <Icon aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0" />
      <span className="flex-1">{children}</span>
      {count > 0 ? <span className="text-xs font-normal text-fg-3">{count}</span> : null}
    </NavLink>
  );
}
