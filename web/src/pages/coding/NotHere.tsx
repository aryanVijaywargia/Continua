import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { PAGE, PageTitle, SECOND_ACTION } from './kit';

/** A page whose content does not exist, with a way out. */
export function NotHere({
  children,
  linkLabel,
  linkTo,
  title,
}: {
  children: ReactNode;
  linkLabel: string;
  linkTo: string;
  title: string;
}) {
  return (
    <div className={PAGE}>
      <PageTitle lead={children}>{title}</PageTitle>
      <Link to={linkTo} className={`mt-5 ${SECOND_ACTION}`}>
        {linkLabel}
      </Link>
    </div>
  );
}
