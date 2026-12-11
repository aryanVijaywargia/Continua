import { formatDateTime, formatRelativeTime } from '../../utils/format';

/**
 * A timestamp in the shared local format ("Today 14:02:11"), or relative
 * ("3m ago") when `relative` is set. The UTC ISO value is the title tooltip.
 */
export function DateTime({
  className,
  relative = false,
  value,
}: {
  className?: string;
  relative?: boolean;
  value: string | null | undefined;
}) {
  const date = value ? new Date(value) : null;
  if (!date || Number.isNaN(date.getTime())) {
    return <span className={className}>—</span>;
  }

  const iso = date.toISOString();
  return (
    <time className={className} dateTime={iso} title={iso}>
      {relative ? formatRelativeTime(date) : formatDateTime(date)}
    </time>
  );
}
