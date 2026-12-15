import type { ReactNode } from 'react';
import { RefreshCw } from 'lucide-react';
import { Link, type To } from 'react-router-dom';
import { Btn } from '../DebuggerKit';
import { PageHeader } from './PageHeader';

/** A page with nothing to show: a heading, one line of text, and a link out. */
export function NotFoundState({
  description,
  linkLabel,
  linkTo,
  title,
}: {
  description: ReactNode;
  linkLabel: string;
  linkTo: To;
  title: string;
}) {
  return (
    <>
      <PageHeader title={title} description={description} />
      <div className="px-6 py-5">
        <Link
          to={linkTo}
          className="inline-flex h-7 items-center rounded-md border border-[var(--c-border)] bg-[var(--c-surface)] px-2.5 text-xs font-medium text-[var(--c-text-primary)] transition hover:border-[var(--c-border-strong)]"
        >
          {linkLabel}
        </Link>
      </div>
    </>
  );
}

/** A page that could not load: the error text and a Retry button. */
export function LoadErrorState({
  children,
  className = 'px-6 py-5',
  onRetry,
  retrying = false,
}: {
  children: ReactNode;
  /** The space around the alert. The default fits a whole page; a pane passes its own. */
  className?: string;
  onRetry: () => void;
  /** Disables Retry while a load runs. */
  retrying?: boolean;
}) {
  return (
    <div className={className}>
      <div role="alert" className="app-alert-error flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="min-w-0 break-words">{children}</span>
        <Btn
          className="ml-auto"
          disabled={retrying}
          kind="secondary"
          leadingIcon={RefreshCw}
          size="sm"
          onClick={onRetry}
        >
          Retry
        </Btn>
      </div>
    </div>
  );
}
