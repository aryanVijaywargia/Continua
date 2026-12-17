import { UNAVAILABLE_DURATION_TITLE } from '../../utils/format';

/** Visible text for a duration with no end time. The tooltip says why. */
export const UNAVAILABLE_DURATION_LABEL = 'No end time';

/**
 * Stands in for the duration of a trace that ended without an end time. The
 * reason is visible text, not only a tooltip, so keyboard and screen-reader
 * users get it too (#313).
 */
export function UnavailableDuration({ className }: { className?: string }) {
  return (
    <span className={className} title={UNAVAILABLE_DURATION_TITLE}>
      {UNAVAILABLE_DURATION_LABEL}
    </span>
  );
}
