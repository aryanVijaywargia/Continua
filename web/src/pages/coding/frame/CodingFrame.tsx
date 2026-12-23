import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react';
import { Link, Outlet, useLocation, useNavigationType, type Location } from 'react-router-dom';
import { Menu, X } from 'lucide-react';
import type { CodingStatus } from '../../../api/coding';
import { BrandMark } from '../../../components/BrandMark';
import { ThemeMenu } from '../../../components/ThemeMenu';
import { PageErrorBoundary } from '../../../components/ui/PageErrorBoundary';
import { useElementHeight } from '../../../hooks/useElementWidth';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { BarPlaceContext } from '../barPlace';
import { ConsentPage } from '../ConsentPage';
import {
  Bar,
  Card,
  Code,
  LoadError,
  MAIN_ACTION,
  PAGE,
  PageTitle,
  QUIET_ACTION,
  STACK,
  Waiting,
} from '../kit';
import {
  CHANGE_POLL_MS,
  hasReadAll,
  useCodingFacets,
  useCodingProjects,
  useCodingStatus,
  useRefreshCoding,
  useReloadAfterChanges,
} from '../queries';
import { ONE_CARD_PAGE } from '../Row';
import { CameFromContext, CodingViewContext, useCodingViewState, type CodingView } from '../view';
import { PATHS, plural, whenInSentence } from '../words';
import { NoticeProvider } from '../work/notice';
import { SideMenu } from './SideMenu';
import { TopBar } from './TopBar';

const WIDE = '(min-width: 1104px)';
const RAIL =
  'border-line bg-rail px-2.5 py-3 min-[1104px]:sticky min-[1104px]:top-0 min-[1104px]:flex min-[1104px]:h-[calc(100*var(--vh))] min-[1104px]:w-[248px] min-[1104px]:shrink-0 min-[1104px]:flex-col min-[1104px]:gap-3 min-[1104px]:overflow-y-auto min-[1104px]:[scroll-padding-bottom:150px] max-[1103px]:border-b min-[1104px]:border-r';
const RAIL_HEAD = 'flex h-8 items-center gap-1 pl-2 max-[1103px]:h-10';
/** As high as the bar with one line, so that nothing moves when it comes. */
const BAR = 'min-h-[53px] border-b border-line bg-ground';

/**
 * The frame of the coding agents section: the side menu, the filters, and one page. Nothing is
 * read or shown before the consent.
 */
export function CodingFrame() {
  // Again and again, so that the pages say it when Continua stops.
  const statusQuery = useCodingStatus(CHANGE_POLL_MS);
  const status = statusQuery.data;
  const refresh = useRefreshCoding();
  // Not the state: just after its start Continua is ready, but has not looked for new sessions.
  const reading = status !== undefined && !hasReadAll(status);
  const wasReading = useRef(reading);
  useEffect(() => {
    if (wasReading.current && !reading) refresh();
    wasReading.current = reading;
  }, [reading, refresh]);
  useReloadAfterChanges(status);
  useTopOfNewPage(status?.state === 'consent_needed');

  if (status?.state === 'ready' || status?.state === 'importing') {
    return (
      <Section
        status={status}
        goneSince={statusQuery.isError ? new Date(statusQuery.dataUpdatedAt) : undefined}
      />
    );
  }
  if (!status && !statusQuery.isError) return <WaitingFrame />;
  return (
    <div className="logbook min-h-[calc(100*var(--vh))]">
      <header className="flex h-[53px] items-center gap-3 border-b border-line bg-rail px-3 md:px-6">
        <Brand />
        <span className="flex-1" />
        <Link to="/traces" className={QUIET_ACTION}>
          Traces and engine
        </Link>
        <ThemeMenu />
      </header>
      <main>
        {status?.state === 'consent_needed' ? (
          <ConsentPage status={status} />
        ) : (
          <div className={ONE_CARD_PAGE}>
            {status ? (
              <Card className="!p-4 md:!p-6">
                <PageTitle>
                  {status.state === 'failed'
                    ? 'Coding agents could not open'
                    : 'Not available here'}
                </PageTitle>
                <p className="m-0 mt-1.5 text-fg-2 [overflow-wrap:anywhere]">{status.message}</p>
              </Card>
            ) : (
              <LoadError
                title="Could not load the coding agents."
                error={statusQuery.error}
                onRetry={() => void statusQuery.refetch()}
                retrying={statusQuery.isFetching}
              />
            )}
          </div>
        )}
      </main>
    </div>
  );
}

/** The frame while nobody knows yet whether there is something to show in it. */
function WaitingFrame() {
  return (
    <div className="logbook min-h-[calc(100*var(--vh))] min-[1104px]:flex min-[1104px]:items-start">
      <aside className={RAIL}>
        <div className={RAIL_HEAD}>
          <Brand />
          <span className="flex-1" />
          <ThemeMenu />
        </div>
      </aside>
      <main aria-busy="true" className="min-w-0 flex-1">
        <div className={BAR} />
        <div className={`${PAGE} ${STACK}`}>
          <Waiting className="h-[108px]" />
          <Waiting className="h-[376px]" />
        </div>
      </main>
    </div>
  );
}

/** Each address is a page that starts anew, but a picked skill or a tab only changes a part of it. */
function pageKey(pathname: string): string {
  if (pathname.startsWith(`${PATHS.skills}/`)) return PATHS.skills;
  return pathname === PATHS.done ? PATHS.suggestions : pathname;
}

/**
 * A link opens a page at its top, and so does the answer to the first question. Back and Forward
 * keep the place that the browser restores.
 */
function useTopOfNewPage(isAsking: boolean) {
  const { pathname } = useLocation();
  const type = useNavigationType();
  const shown = useRef(pathname);
  useLayoutEffect(() => {
    if (shown.current === pathname) return;
    shown.current = pathname;
    if (type === 'PUSH') window.scrollTo(0, 0);
  }, [pathname, type]);
  const wasAsking = useRef(isAsking);
  useLayoutEffect(() => {
    if (wasAsking.current && !isAsking) window.scrollTo(0, 0);
    wasAsking.current = isAsking;
  }, [isAsking]);
}

/**
 * Drops a project or an agent from the filters when Continua has no session of it any more. For a
 * folder that was joined with a project, that project takes its place.
 */
function useKnownScope({ agent, projects, setAgent, setProjects }: CodingView) {
  const { data } = useCodingFacets();
  const list = useCodingProjects().data?.projects;
  useEffect(() => {
    if (!data || !list) return;
    const known = projects.flatMap((id) => {
      const own = list.find(
        ({ joined, repository }) => repository.id === id || joined.some((each) => each.id === id)
      );
      if (own) return [own.repository.id];
      // The one list can be a little older than the other one.
      return data.repositories.some(({ value }) => value === id) ? [id] : [];
    });
    const next = [...new Set(known)];
    if (next.join() !== projects.join()) setProjects(next);
  }, [data, list, projects, setProjects]);
  useEffect(() => {
    if (!data) return;
    if (agent && !data.agents.some(({ value }) => value === agent)) setAgent(undefined);
  }, [agent, data, setAgent]);
}

function Section({ goneSince, status }: { goneSince?: Date; status: CodingStatus }) {
  const view = useCodingViewState();
  useKnownScope(view);
  const [topBarHeight, topBar] = useElementHeight<HTMLDivElement>();
  const [barPlace, setBarPlace] = useState<HTMLElement | null>(null);
  const content = useRef<HTMLElement>(null);
  const location = useLocation();
  const cameFrom = useRef<Location>();
  if (!location.pathname.startsWith(`${PATHS.sessions}/`)) cameFrom.current = location;
  const isWide = useMediaQuery(WIDE);
  const [menuOpen, setMenuOpen] = useState(false);
  // Also when the page that shows is chosen again.
  useEffect(() => setMenuOpen(false), [location.key]);

  return (
    <CodingViewContext.Provider value={view}>
      <CameFromContext.Provider value={cameFrom.current}>
        <div className={`logbook min-h-[calc(100*var(--vh))] ${isWide ? 'flex items-start' : ''}`}>
          <button
            type="button"
            onClick={() => content.current?.focus()}
            className={`sr-only focus:not-sr-only focus:!fixed focus:left-3 focus:top-3 focus:z-50 ${MAIN_ACTION}`}
          >
            Skip to the page
          </button>
          <aside className={RAIL}>
            <div className={RAIL_HEAD}>
              <Brand />
              <span className="flex-1" />
              <ThemeMenu />
              {isWide ? null : (
                <button
                  type="button"
                  aria-expanded={menuOpen}
                  onClick={() => setMenuOpen((open) => !open)}
                  className="ml-1 inline-flex min-h-[40px] items-center gap-2 rounded-[6px] border border-line-strong bg-raised px-3 text-xs font-medium text-fg"
                >
                  {menuOpen ? (
                    <X aria-hidden="true" className="h-4 w-4" />
                  ) : (
                    <Menu aria-hidden="true" className="h-4 w-4" />
                  )}
                  {menuOpen ? 'Close' : 'Menu'}
                </button>
              )}
            </div>
            {isWide || menuOpen ? <SideMenu /> : null}
          </aside>
          <div
            className="min-w-0 flex-1"
            // What sticks to the top of a page stands below the bar, which can have two lines.
            style={{ '--top': `${isWide ? topBarHeight : 0}px` } as CSSProperties}
          >
            <div ref={topBar} className="z-30 min-[1104px]:sticky min-[1104px]:top-0">
              <TopBar place={setBarPlace} />
            </div>
            {goneSince ? (
              <p
                role="alert"
                className="m-0 border-b border-line bg-warn-bg px-3 py-2 text-xs text-fg md:px-6"
              >
                <strong>Continua does not answer.</strong> What you see is from{' '}
                {whenInSentence(goneSince.toISOString())}. If it is not running, start it with{' '}
                <Code>continua</Code>.
              </p>
            ) : null}
            {status.state === 'importing' && status.import ? (
              <ImportStrip progress={status.import} />
            ) : null}
            <main ref={content} tabIndex={-1} className="outline-none">
              <NoticeProvider>
                <PageErrorBoundary key={pageKey(location.pathname)} resetKey={location.pathname}>
                  <BarPlaceContext.Provider value={barPlace}>
                    <Outlet context={status} />
                  </BarPlaceContext.Provider>
                </PageErrorBoundary>
              </NoticeProvider>
            </main>
          </div>
        </div>
      </CameFromContext.Provider>
    </CodingViewContext.Provider>
  );
}

function Brand() {
  return (
    <Link
      to="/agents"
      aria-label="Continua, coding agents"
      className="flex min-h-[28px] items-center gap-2 rounded-[6px] text-sm font-semibold text-fg [&_svg]:h-5 [&_svg]:w-5"
    >
      <BrandMark />
      Continua
    </Link>
  );
}

function ImportStrip({ progress }: { progress: NonNullable<CodingStatus['import']> }) {
  const share = progress.files_total === 0 ? 0 : progress.files_done / progress.files_total;
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-3 py-2 text-xs text-fg-3 md:px-6">
      <span role="status" className="text-fg-2">
        Reading your sessions: {progress.files_done} of {plural(progress.files_total, 'file')}
      </span>
      <span className="w-[120px]">
        <Bar share={share} />
      </span>
      You can use the pages while this runs.
    </div>
  );
}
