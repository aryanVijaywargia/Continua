import { useEffect, useRef } from 'react';
import { Outlet } from 'react-router-dom';
import type { CodingStatus } from '../../api/coding';
import { LoadErrorState } from '../../components/ui/PageState';
import { ConsentPage } from './ConsentPage';
import { useCodingStatus, useRefreshCoding } from './queries';
import { plural } from './words';

/** The frame of every coding agents page: nothing is read or shown before the consent. */
export function CodingLayout() {
  const statusQuery = useCodingStatus();
  const status = statusQuery.data;
  const refresh = useRefreshCoding();
  const importing = status?.state === 'importing';
  const wasImporting = useRef(importing);
  useEffect(() => {
    if (wasImporting.current && !importing) refresh();
    wasImporting.current = importing;
  }, [importing, refresh]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <p className="m-0 border-b border-line bg-code px-5 py-1.5 text-xs text-fg-2">
        <strong className="font-semibold text-fg">Made-up data.</strong> These sessions,
        repositories and numbers are invented to show the design.
      </p>
      {statusQuery.isError ? (
        <LoadErrorState onRetry={() => void statusQuery.refetch()}>
          Could not load the coding agents: {statusQuery.error.message}
        </LoadErrorState>
      ) : status ? (
        <Section status={status} />
      ) : null}
    </div>
  );
}

function Section({ status }: { status: CodingStatus }) {
  if (status.state === 'consent_needed') {
    return <ConsentPage status={status} />;
  }
  if (status.state === 'unavailable' || status.state === 'failed') {
    return (
      <div className="px-5 py-6 text-[13px] text-fg-2">
        <h1 className="m-0 font-condensed text-[22px] font-semibold text-fg">
          {status.state === 'failed' ? 'Coding agents could not open' : 'Not available here'}
        </h1>
        <p className="mt-2 max-w-prose">{status.message}</p>
      </div>
    );
  }
  return (
    <>
      {status.state === 'importing' && status.import ? (
        <ImportStrip progress={status.import} />
      ) : null}
      <Outlet context={status} />
    </>
  );
}

function ImportStrip({ progress }: { progress: NonNullable<CodingStatus['import']> }) {
  const share = progress.files_total === 0 ? 1 : progress.files_done / progress.files_total;
  return (
    <div className="relative border-b border-line px-5 py-2 text-xs text-fg-2">
      <span role="status">
        Reading your sessions: {progress.files_done} of {plural(progress.files_total, 'file')}. You
        can use the pages while this runs.
      </span>
      <span
        aria-hidden="true"
        className="absolute inset-x-0 bottom-[-1px] h-0.5 origin-left bg-accent transition-transform duration-300"
        style={{ transform: `scaleX(${share})` }}
      />
    </div>
  );
}
