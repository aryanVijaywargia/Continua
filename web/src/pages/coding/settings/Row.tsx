import type { ReactNode } from 'react';
import { SectionTitle } from '../kit';

export function Group({
  children,
  lead,
  title,
}: {
  children: ReactNode;
  lead?: ReactNode;
  title: string;
}) {
  return (
    <section aria-label={title} className="mt-9 first:mt-6">
      <SectionTitle>{title}</SectionTitle>
      {lead ? (
        <p className="m-0 mt-1 max-w-[72ch] text-[13px] leading-[1.5] text-fg-2">{lead}</p>
      ) : null}
      <div className="mt-2.5 border-t border-line">{children}</div>
    </section>
  );
}

/** One setting or one thing, with its state or its control at the right. */
export function Row({
  children,
  help,
  more,
  title,
}: {
  children?: ReactNode;
  help?: ReactNode;
  /** Under both sides, over the whole width. */
  more?: ReactNode;
  title: ReactNode;
}) {
  return (
    <div className="border-b border-line py-3.5">
      <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
        <div className="min-w-0 flex-[1_1_260px]">
          <h3 className="m-0 text-sm font-bold">{title}</h3>
          {help ? <p className="m-0 mt-0.5 text-[13px] leading-[1.45] text-fg-3">{help}</p> : null}
        </div>
        {children}
      </div>
      {more}
    </div>
  );
}
