import type { ReactNode } from 'react';
import {
  Activity,
  BookOpen,
  Eraser,
  FlaskConical,
  Home,
  Lightbulb,
  Link2,
  List,
  Monitor,
  Plug,
  Scale,
  SlidersHorizontal,
  type LucideIcon,
} from 'lucide-react';
import { NavLink } from 'react-router-dom';
import { Switch } from '../kit';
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

  return (
    <div className="flex flex-1 flex-col gap-3 max-[1103px]:pt-3">
      <ProjectPicker />
      <nav aria-label="Sections" className="flex flex-col gap-px border-t border-line pt-3">
        <Section to={PATHS.home} icon={Home} end>
          Home
        </Section>
        <Section to={PATHS.sessions} icon={List}>
          Sessions
        </Section>
        <Section to={PATHS.skills} icon={BookOpen}>
          Skills
        </Section>
        <Section to={PATHS.tools} icon={Plug}>
          Tools and MCP
        </Section>
        <Section to={PATHS.evals} icon={FlaskConical}>
          Evals
        </Section>
        <Section to={PATHS.suggestions} icon={Lightbulb} count={problemsOf(open).length}>
          Suggestions
        </Section>
        <Section to={PATHS.cleanUp} icon={Eraser}>
          Clean up
        </Section>
        <Section to={PATHS.changes} icon={Scale}>
          Did it help?
        </Section>
        <Section to={PATHS.connect} icon={Link2}>
          Connect an agent
        </Section>
      </nav>
      {/* Stays in view in a low window. */}
      <div className="mt-auto flex flex-col gap-px border-t border-line bg-rail pt-3 -mb-3 pb-3 min-[1104px]:sticky min-[1104px]:-bottom-3">
        <div className={ROW} title="Every step of a session, and its raw log">
          <span className="flex-1">Advanced view</span>
          <Switch label="Advanced view" on={advanced} onChange={setAdvanced} />
        </div>
        <Section to={PATHS.settings} icon={SlidersHorizontal}>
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
