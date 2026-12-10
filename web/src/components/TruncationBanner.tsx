import { formatBytes } from '../utils/format';

interface TruncationBannerProps {
  originalSizeBytes?: number;
  reason?: string;
  title: string;
  truncated?: boolean;
}

export function TruncationBanner({
  originalSizeBytes,
  reason,
  title,
  truncated,
}: TruncationBannerProps) {
  if (!truncated) {
    return null;
  }

  const details = [
    originalSizeBytes !== undefined
      ? `Original size: ${formatBytes(originalSizeBytes)}`
      : null,
    reason ? `Reason: ${formatReason(reason)}` : null,
  ].filter((detail): detail is string => detail !== null);

  return (
    <div className="mb-2 rounded-[3px] border border-warn-line bg-warn-bg px-3 py-2 text-xs text-fg">
      <div className="text-[11px] font-medium uppercase tracking-[0.04em] text-warn">
        Payload truncated
      </div>
      <p className="mt-1">{title} was truncated before storage.</p>
      {details.length > 0 && <p className="mt-1 text-fg-2">{details.join(' | ')}</p>}
    </div>
  );
}

function formatReason(reason: string): string {
  return reason.replaceAll('_', ' ');
}
