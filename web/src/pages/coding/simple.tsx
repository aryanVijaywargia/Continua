/** The parts of a page: what it is for, what is wrong now, what to do about it, and what to look up. */

import { createContext, useContext, useId, useState, type ReactNode } from 'react';
import { ChevronRight, type LucideIcon } from 'lucide-react';
import { CopyButton } from '../../components/CopyButton';
import { Dot, MAIN_ACTION, QUIET_ACTION, SECOND_ACTION, SectionTitle } from './kit';
import { SECTION_ICONS, type SectionId } from './sections';

/** What a page is for: the question that it answers, and what the person can do here. */
export function Purpose({
  children,
  more,
  of,
}: {
  children: ReactNode;
  more: ReactNode;
  of: SectionId;
}) {
  const Icon = SECTION_ICONS[of];
  return (
    <div className="flex gap-3.5 px-1 pb-3 pt-2">
      <span className="grid h-10 w-10 shrink-0 place-items-center rounded-[10px] border border-line-strong bg-raised text-fg-2 max-md:hidden">
        <Icon aria-hidden="true" strokeWidth={1.75} className="h-5 w-5" />
      </span>
      <div className="min-w-0">
        <p className="m-0 text-[21px] font-semibold leading-[1.3] tracking-[-0.015em] text-fg [text-wrap:balance]">
          {children}
        </p>
        <p className="m-0 mt-1 max-w-[76ch] text-fg-2 [text-wrap:pretty]">{more}</p>
      </div>
    </div>
  );
}

/** How it is now, in one sentence, above the boxes that it is about. */
export function Answer({ children, more }: { children: ReactNode; more?: ReactNode }) {
  return (
    <div className="px-1 pt-1">
      <p className="m-0 text-[15px] font-semibold leading-[1.4] text-fg [text-wrap:balance]">
        {children}
      </p>
      {more ? <p className="m-0 mt-0.5 max-w-[76ch] text-fg-2">{more}</p> : null}
    </div>
  );
}

/** The title of a part of a page with several lists or cards. */
export function PartHead({
  children,
  id,
  note,
}: {
  children: ReactNode;
  id?: string;
  note?: ReactNode;
}) {
  return (
    <div className="px-1 pb-3">
      <h2 id={id} className="m-0 text-[15px] font-semibold leading-[1.4] text-fg">
        {children}
      </h2>
      {note ? <p className="m-0 mt-0.5 max-w-[76ch] text-fg-2">{note}</p> : null}
    </div>
  );
}

/** Only a box asks for something. Inside of `LookUp`, a list stands on the page itself. */
const LookUpContext = createContext(false);
const BOX = 'rounded-[10px] border border-line bg-panel px-3 md:px-4';
const PLAIN = 'border-t border-line px-1';

/** Lists that ask for nothing: what is there, for a person who wants to know. */
export function LookUp({
  children,
  note,
  title,
}: {
  children: ReactNode;
  note?: ReactNode;
  title: string;
}) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="mt-5 min-w-0">
      <PartHead id={id} note={note}>
        {title}
      </PartHead>
      <LookUpContext.Provider value={true}>{children}</LookUpContext.Provider>
    </section>
  );
}

/** What a mark asks for: red to repair, yellow to decide, and a ring for what nobody knows. */
export type Mark = 'repair' | 'decide' | 'unknown' | 'good' | 'plain';
const MARKS: Record<Mark, ReactNode> = {
  repair: <Dot />,
  decide: <Dot color="var(--warn)" />,
  good: <Dot color="var(--ok)" />,
  plain: <Dot color="var(--series-rest)" />,
  unknown: (
    <span
      aria-hidden="true"
      className="inline-block h-[7px] w-[7px] shrink-0 rounded-full border border-fg-3"
    />
  ),
};

export const MarkDot = ({ mark }: { mark: Mark }) => MARKS[mark];

/** A list with a short title, and in one line what it is for. */
export function Block({
  children,
  icon: Icon,
  isPlain: asksNothing = false,
  note,
  title,
}: {
  children: ReactNode;
  /** Tells what the box asks for, before the title is read. */
  icon?: LucideIcon;
  /** Without a box, as in `LookUp`, because it asks for nothing. */
  isPlain?: boolean;
  note?: ReactNode;
  title: string;
}) {
  const id = useId();
  const isInLookUp = useContext(LookUpContext);
  const isPlain = isInLookUp || asksNothing;
  return (
    <section
      aria-labelledby={id}
      className={`min-w-0 pb-1.5 pt-3 ${isPlain ? `${PLAIN} [&+&]:mt-3` : BOX}`}
    >
      <div className="flex items-center gap-2">
        {Icon ? (
          <Icon aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0 text-fg-2" />
        ) : null}
        <SectionTitle as={isInLookUp ? 'h3' : 'h2'} id={id}>
          {title}
        </SectionTitle>
      </div>
      {note ? <p className="m-0 max-w-[76ch] text-xs leading-[1.5] text-fg-3">{note}</p> : null}
      <ul className="m-0 mt-1 list-none divide-y divide-line p-0">{children}</ul>
    </section>
  );
}

/** One thing: what it is, why, and what to do. The rest is behind a click on its name. */
export function Item({
  action,
  children,
  mark,
  title,
  why,
}: {
  action?: ReactNode;
  /** Stands below the line, such as the names that it is about. */
  children?: ReactNode;
  mark: Mark;
  title: ReactNode;
  why?: ReactNode;
}) {
  return (
    <li className="py-3">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2.5">
        <div className="flex min-w-0 flex-[1_1_280px] gap-2.5">
          <span className="flex h-[1.45em] items-center">{MARKS[mark]}</span>
          <div className="min-w-0 leading-[1.45]">
            <div className="font-medium text-fg [overflow-wrap:anywhere]">{title}</div>
            {why ? (
              <div className="max-w-[76ch] text-fg-2 [overflow-wrap:anywhere]">{why}</div>
            ) : null}
          </div>
        </div>
        {action ? <div className="max-md:w-full max-md:pl-[17px]">{action}</div> : null}
      </div>
      {children ? <div className="pl-[17px]">{children}</div> : null}
    </li>
  );
}

/** Copies what the person says to their agent. The place around it says what the agent does then. */
export function CopyForAgent({
  label = 'Copy prompt',
  main = false,
  quiet = false,
  text,
  what,
}: {
  label?: string;
  main?: boolean;
  /** Beside a button that does the same here. */
  quiet?: boolean;
  text: string;
  /** What it is about, for a screen reader with several of these buttons on a page. */
  what?: string;
}) {
  return (
    <CopyButton
      bare
      value={text}
      title={text}
      idleLabel={
        <>
          {label}
          {what ? <span className="sr-only">: {what}</span> : null}
        </>
      }
      successLabel="Copied"
      errorLabel="Could not copy"
      className={
        quiet
          ? `min-w-[92px] justify-center ${QUIET_ACTION}`
          : `min-w-[112px] ${main ? MAIN_ACTION : SECOND_ACTION}`
      }
    />
  );
}

/** A line that is closed until the person asks for what is in it. */
export function Fold({
  children,
  isOpen: startsOpen = false,
  isPlain: asksNothing = false,
  note,
  title,
}: {
  children: ReactNode;
  isOpen?: boolean;
  /** Without a box, as in `LookUp`, because it asks for nothing. */
  isPlain?: boolean;
  note?: ReactNode;
  title: ReactNode;
}) {
  const [isOpen, setIsOpen] = useState(startsOpen);
  const isInLookUp = useContext(LookUpContext);
  const isPlain = isInLookUp || asksNothing;
  const Heading = isInLookUp ? 'h3' : 'h2';
  return (
    <section className={`min-w-0 ${isPlain ? PLAIN : BOX}`}>
      <Heading className="m-0 text-[length:inherit] font-normal">
        <button
          type="button"
          aria-expanded={isOpen}
          onClick={() => setIsOpen(!isOpen)}
          className="-mx-2 flex min-h-[42px] w-[calc(100%+16px)] items-center gap-2 rounded-[6px] px-2 text-left hover:text-fg"
        >
          <ChevronRight
            aria-hidden="true"
            className={`h-3.5 w-3.5 shrink-0 text-fg-3 transition-transform ${isOpen ? 'rotate-90' : ''}`}
          />
          <span className="min-w-0 py-1.5 leading-[1.4]">
            <span className="mr-2.5 font-medium">{title}</span>
            {note ? <span className="text-xs text-fg-3">{note}</span> : null}
          </span>
        </button>
      </Heading>
      {isOpen ? <div className="pb-4 pt-1">{children}</div> : null}
    </section>
  );
}
