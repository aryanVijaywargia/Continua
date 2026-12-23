import type { ReactNode } from 'react';
import type { LucideIcon } from 'lucide-react';

/** A list of the engine with nothing to show: why, and what to do about it. */
export function EmptyRunsState({
  body,
  children,
  icon: Icon,
  state,
  title,
}: {
  body: ReactNode;
  children?: ReactNode;
  icon: LucideIcon;
  state: 'empty-project' | 'filter-no-matches' | 'engine-unavailable';
  title: string;
}) {
  return (
    <section
      data-state={state}
      className="flex flex-col items-center gap-2.5 px-6 py-14 text-center"
    >
      <span className="inline-flex h-[38px] w-[38px] items-center justify-center rounded-full bg-code text-fg-2">
        <Icon aria-hidden="true" className="h-[19px] w-[19px]" strokeWidth={1.5} />
      </span>
      <h2 className="font-condensed text-base font-semibold text-fg">{title}</h2>
      <p className="max-w-[430px] text-[13px] leading-[1.6] text-fg-2">{body}</p>
      {children ? (
        <div className="mt-0.5 flex flex-wrap items-center justify-center gap-3">{children}</div>
      ) : null}
    </section>
  );
}
