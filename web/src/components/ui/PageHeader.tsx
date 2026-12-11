import { Fragment, type ReactNode } from 'react';
import { Link, type To } from 'react-router-dom';

export interface Crumb {
  label: ReactNode;
  /** Omit for the current page. */
  to?: To;
  /** Ids render in the mono font. */
  mono?: boolean;
  /** Accessible name for a linked crumb, when the label alone is too terse. */
  ariaLabel?: string;
}

/**
 * The page header: an optional breadcrumb row, then the title row (status,
 * title, muted description), then `children` (stats, filters). `actions`
 * sit at the right of the breadcrumb row, or of the title row when there
 * are no breadcrumbs. Set `bordered={false}` when a tab strip with its own
 * bottom border follows the header.
 */
export function PageHeader({
  actions,
  bordered = true,
  breadcrumbs = [],
  children,
  description,
  status,
  title,
}: {
  actions?: ReactNode;
  bordered?: boolean;
  breadcrumbs?: Crumb[];
  children?: ReactNode;
  description?: ReactNode;
  status?: ReactNode;
  title: ReactNode;
}) {
  const hasCrumbs = breadcrumbs.length > 0;
  const actionGroup = actions ? (
    <div className="ml-auto flex flex-wrap items-center gap-1.5">{actions}</div>
  ) : null;

  return (
    <header
      className={`flex flex-col gap-2.5 px-5 pt-3 ${bordered ? 'border-b border-line pb-3.5' : 'pb-2.5'}`}
    >
      {hasCrumbs ? (
        <div className="flex flex-wrap items-center gap-2 text-xs text-fg-3">
          <nav aria-label="Breadcrumb" className="min-w-0">
            <ol className="flex flex-wrap items-center gap-2">
              {breadcrumbs.map((crumb, index) => (
                <Fragment key={index}>
                  {index > 0 ? (
                    <li aria-hidden="true" className="select-none">
                      /
                    </li>
                  ) : null}
                  <li className={`min-w-0 truncate ${crumb.mono ? 'font-mono' : ''}`}>
                    {crumb.to ? (
                      <Link to={crumb.to} aria-label={crumb.ariaLabel} className="hover:text-fg">
                        {crumb.label}
                      </Link>
                    ) : (
                      <span aria-current={index === breadcrumbs.length - 1 ? 'page' : undefined}>
                        {crumb.label}
                      </span>
                    )}
                  </li>
                </Fragment>
              ))}
            </ol>
          </nav>
          {actionGroup}
        </div>
      ) : null}
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        {status}
        <h1 className="m-0 min-w-0 break-words font-condensed text-[22px] font-semibold leading-tight tracking-[-0.01em] text-fg">
          {title}
        </h1>
        {description ? (
          <div className="min-w-0 flex-[1_1_220px] text-xs text-fg-3">{description}</div>
        ) : null}
        {hasCrumbs ? null : actionGroup}
      </div>
      {children}
    </header>
  );
}

/** The label/value row under a detail page title (Duration, Steps, Cost, ...). */
export function PageHeaderStats({
  items,
}: {
  items: ReadonlyArray<{ label: string; value: ReactNode }>;
}) {
  return (
    <dl className="m-0 flex flex-wrap gap-x-7 gap-y-2">
      {items.map((item) => (
        <div key={item.label}>
          <dt className="text-[11px] text-fg-3">{item.label}</dt>
          <dd className="m-0 font-mono text-[13px] text-fg">{item.value}</dd>
        </div>
      ))}
    </dl>
  );
}
