import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Card, PageTitle, SECOND_ACTION, PAGE } from './kit';

/** A page whose content does not exist, with a way out. */
export function NotHere({
  children,
  linkLabel,
  linkTo,
  more,
  title,
}: {
  children: ReactNode;
  linkLabel: string;
  linkTo: string;
  /** What is known about it all the same. */
  more?: ReactNode;
  title: string;
}) {
  return (
    <div className={`${PAGE} max-w-[760px]`}>
      <PageTitle>{title}</PageTitle>
      <Card>
        <p className="m-0 mt-1 text-fg-2">{children}</p>
        {more}
        <Link to={linkTo} className={`mt-3 ${SECOND_ACTION}`}>
          {linkLabel}
        </Link>
      </Card>
    </div>
  );
}
