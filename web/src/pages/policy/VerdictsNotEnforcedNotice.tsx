import { ShieldOff } from 'lucide-react';

/** Goes away with #595, which enforces the verdicts. No other text of the page says this. */
export function VerdictsNotEnforcedNotice() {
  return (
    <section
      aria-label="Verdicts are not enforced"
      className="flex items-start gap-2.5 rounded-[3px] border border-warn-line bg-warn-bg px-3.5 py-2.5 text-[13px] leading-5 text-fg"
    >
      <ShieldOff aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-warn" strokeWidth={1.75} />
      <p className="m-0">
        <strong className="font-semibold">Continua does not enforce verdicts yet.</strong> You can
        store and test <code className="font-mono text-xs">deny</code> and{' '}
        <code className="font-mono text-xs">require_approval</code>, but these calls still run,
        without an approval. This policy does not protect you today.
      </p>
    </section>
  );
}
