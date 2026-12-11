import type { EngineProjectionState } from '../api/client';
import { formatProjectionStateLabel } from './engineProjectionState';

type ProjectionBannerTone = {
  className: string;
  title: string;
  message: string;
};

const bannerToneByState: Partial<Record<EngineProjectionState, ProjectionBannerTone>> = {
  catching_up: {
    className: 'border-warn-line bg-warn-bg',
    title: 'Projection catching up',
    message: 'Projected spans and events may lag behind the latest engine state for a short time.',
  },
  summary_only: {
    className: 'border-line-strong bg-panel',
    title: 'Summary retained',
    message: 'Detailed span and event rows were cleaned up. Summary state is still available.',
  },
  journal_expired: {
    className: 'border-err-line bg-err-bg',
    title: 'Journal expired',
    message: 'Detailed engine history is no longer available for this trace.',
  },
};

export function EngineProjectionBanner({
  projectionState,
}: {
  projectionState?: EngineProjectionState;
}) {
  if (!projectionState || projectionState === 'up_to_date') {
    return null;
  }

  const banner = bannerToneByState[projectionState];
  if (!banner) {
    return null;
  }

  return (
    <section className={`rounded-[3px] border px-3 py-2 text-fg ${banner.className}`}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-[13px] font-medium">{banner.title}</h2>
        <span className="font-mono text-[11px] text-fg-3">
          {formatProjectionStateLabel(projectionState)}
        </span>
      </div>
      <p className="mt-1 text-xs leading-5 text-fg-2">{banner.message}</p>
    </section>
  );
}
