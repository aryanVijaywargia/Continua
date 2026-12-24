import { useId, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { Card, CardHead } from './kit';

/** Cards of settings or steps, one after the other in as many columns as have room. */
export const COLUMNS =
  'gap-3 min-[1417px]:columns-2 min-[2160px]:columns-3 [&>*]:mb-3 [&>*]:break-inside-avoid';

/** A page with one card and no side menu, such as the first visit. */
export const ONE_CARD_PAGE =
  'mx-auto w-full max-w-[584px] px-3 pb-10 pt-4 md:pt-[calc(10*var(--vh))]';

/** A card with a title and rows. */
export function Group({
  children,
  isPlain = false,
  note,
  title,
}: {
  children: ReactNode;
  /** It asks for nothing, so it has no box. */
  isPlain?: boolean;
  note?: ReactNode;
  title: string;
}) {
  const id = useId();
  if (isPlain) {
    return (
      <section aria-labelledby={id} className="min-w-0 px-1 pb-2 pt-1">
        <CardHead id={id} title={title} note={note} />
        <div className="border-t border-line pt-1">{children}</div>
      </section>
    );
  }
  return (
    <Card labelledBy={id}>
      <CardHead id={id} title={title} note={note} />
      {children}
    </Card>
  );
}

/** One setting or one thing, with its state or its control at the end of the line. */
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
    <div className="border-line py-2 [&+&]:border-t">
      <div className="flex min-h-[28px] flex-wrap items-center gap-x-4 gap-y-1.5">
        <div className="min-w-0 flex-[1_1_220px]">
          <h3 className="m-0 text-[13px] font-medium leading-[1.45] text-fg [overflow-wrap:anywhere]">
            {title}
          </h3>
          {help ? <p className="m-0 text-xs leading-[1.5] text-fg-3">{help}</p> : null}
        </div>
        {children}
      </div>
      {more}
    </div>
  );
}

/** What only some people need, behind one line. */
export function Fold({
  children,
  open,
  summary,
}: {
  children: ReactNode;
  /** How it starts. The person can close and open it after that. */
  open?: boolean;
  summary: ReactNode;
}) {
  return (
    <details open={open} className="group text-xs leading-[1.5]">
      <summary className="flex min-h-[28px] cursor-pointer list-none items-center gap-2 rounded-[6px] text-fg-2 hover:text-fg max-md:min-h-[40px] [&::-webkit-details-marker]:hidden">
        <ChevronRight
          aria-hidden="true"
          className="h-3.5 w-3.5 shrink-0 text-fg-3 group-open:rotate-90"
        />
        {summary}
      </summary>
      <div className="py-1 pl-[22px]">{children}</div>
    </details>
  );
}

/** What went wrong in a card, below its rows. */
export function Problem({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="m-0 mt-2 text-xs text-err">
      {children}
    </p>
  );
}
