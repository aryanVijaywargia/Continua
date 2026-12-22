import { useId, useState, type ReactNode } from 'react';
import {
  BookOpen,
  Check,
  ChevronDown,
  Eraser,
  FlaskConical,
  Home,
  Lightbulb,
  Link2,
  List,
  Monitor,
  Plug,
  SlidersHorizontal,
  type LucideIcon,
} from 'lucide-react';
import { Link, NavLink, useMatch, useNavigate } from 'react-router-dom';
import { Planned, Switch, TEXT_LINK } from '../kit';
import { useSuggestions } from '../suggestions/useSuggestions';
import { useCodingView } from '../view';
import { PATHS } from '../words';
import { ProjectPicker } from './ProjectPicker';

export function SideMenu() {
  const { advanced, setAdvanced } = useCodingView();
  const { open } = useSuggestions();
  const navigate = useNavigate();
  const onSessionList = useMatch(PATHS.sessions) !== null;

  return (
    <div className="flex flex-1 flex-col gap-[18px] max-[919px]:pt-4">
      <Environment />
      <nav aria-label="Sections" className="flex flex-col gap-0.5">
        <Section to={PATHS.home} icon={Home} end>
          Home
        </Section>
        {advanced ? (
          <Section to={PATHS.sessions} icon={List}>
            Sessions
          </Section>
        ) : null}
        <Section to={PATHS.skills} icon={BookOpen}>
          Skills
        </Section>
        <Section to={PATHS.tools} icon={Plug}>
          Tools and MCP
        </Section>
        <Section to={PATHS.evals} icon={FlaskConical}>
          Evals
        </Section>
        <Section to={PATHS.suggestions} icon={Lightbulb} count={open.length}>
          Suggestions
        </Section>
        <Section to={PATHS.cleanUp} icon={Eraser}>
          Clean up
        </Section>
        <Section to={PATHS.connect} icon={Link2}>
          Connect an agent
        </Section>
      </nav>
      <ProjectPicker />
      <div className="mt-auto flex flex-col gap-2">
        <div className="flex items-center gap-2.5 rounded-[8px] border border-line px-2.5 py-2">
          <div className="min-w-0 flex-1">
            <div className="font-bold">Advanced view</div>
            <div className="text-[12.5px] leading-[1.35] text-fg-3">
              Every session, step and tool call
            </div>
          </div>
          <Switch
            label="Advanced view"
            on={advanced}
            onChange={(on) => {
              setAdvanced(on);
              // The simple view has no list of all sessions.
              if (!on && onSessionList) navigate(PATHS.home);
            }}
          />
        </div>
        <Section to={PATHS.settings} icon={SlidersHorizontal}>
          Settings
        </Section>
        <Link
          to="/traces"
          className="px-2.5 py-1 text-[12.5px] text-fg-3 hover:text-fg max-md:py-2.5"
        >
          Traces and engine of your own agents
        </Link>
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
      className="group flex min-h-[36px] items-center gap-2.5 rounded-[7px] border border-transparent px-2.5 font-medium text-fg-2 hover:bg-hover aria-[current=page]:border-line-strong aria-[current=page]:bg-raised aria-[current=page]:font-bold aria-[current=page]:text-fg max-md:min-h-[42px]"
    >
      <Icon
        aria-hidden="true"
        strokeWidth={1.75}
        className="h-[18px] w-[18px] shrink-0 group-aria-[current=page]:text-accent"
      />
      <span className="flex-1">{children}</span>
      {count > 0 ? (
        <span className="min-w-5 rounded-full bg-accent px-1.5 py-px text-center text-xs font-bold text-accent-on">
          {count}
        </span>
      ) : null}
    </NavLink>
  );
}

/** The machine whose sessions show. Only this one for now. */
function Environment() {
  const [open, setOpen] = useState(false);
  const listId = useId();
  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        onClick={() => setOpen((shown) => !shown)}
        className="flex w-full items-center gap-2.5 rounded-[8px] border border-line-strong bg-raised px-2.5 py-1.5 text-left"
      >
        <Monitor aria-hidden="true" strokeWidth={1.75} className="h-[17px] w-[17px] text-fg-3" />
        <span className="min-w-0 flex-1 leading-[1.25]">
          <span className="block text-xs text-fg-3">Environment</span>
          <span className="block font-bold">This computer</span>
        </span>
        <ChevronDown
          aria-hidden="true"
          className={`h-4 w-4 text-fg-3 ${open ? 'rotate-180' : ''}`}
        />
      </button>
      {open ? (
        <div id={listId} className="mt-1.5 rounded-[8px] border border-line-strong bg-raised py-1">
          <div className="flex items-center px-2.5 py-1.5 font-bold">
            <span className="flex-1">This computer</span>
            <Check aria-hidden="true" className="h-4 w-4 text-accent" />
          </div>
          {['Another computer', 'Cloud sessions'].map((name) => (
            <div key={name} className="flex items-center px-2.5 py-1.5 text-fg-3">
              <span className="flex-1">{name}</span>
              <Planned />
            </div>
          ))}
          <p className="mx-2.5 mb-1.5 mt-1 border-t border-line pt-2 text-[12.5px] leading-[1.4] text-fg-3">
            One environment is one machine where agents run.{' '}
            <Link to={PATHS.settings} className={TEXT_LINK}>
              Settings
            </Link>
          </p>
        </div>
      ) : null}
    </div>
  );
}
