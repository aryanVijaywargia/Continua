import type { ReactNode } from 'react';
import type { CodingExtension } from '../../../api/coding';
import { TD, TH } from '../kit';
import type { Period } from '../view';
import { lastUseOrVerdict, usedInText } from './verdict';

/** The name of a row, which picks it. On a phone it reaches below what is under it, for a finger. */
export const PICK =
  'block max-w-full text-left font-mono text-xs font-medium text-fg underline-offset-[3px] [overflow-wrap:anywhere] hover:underline max-md:-mb-5 max-md:pb-5 max-md:pt-1';

/** The card of the picked one stays in view beside a long list. */
export const PICKED_CARD =
  'min-[1181px]:sticky min-[1181px]:top-[calc(var(--top)+16px)] min-[1181px]:max-h-[calc(100vh-var(--top)-32px)] min-[1181px]:overflow-y-auto';

const WIDE = 'max-md:hidden';

/** Skills or servers, one in a row, and whether the agents used them. */
export function ExtensionsTable({
  everOf,
  extensions,
  label,
  last,
  nameOf,
  nameTitle,
  period,
  picked,
}: {
  /** The counts of all time. */
  everOf: (extension: CodingExtension) => CodingExtension | undefined;
  extensions: readonly CodingExtension[];
  label: string;
  /** The column at the end. */
  last: { title: string; cell: (extension: CodingExtension) => ReactNode; isNumber?: boolean };
  /** The link or the button that picks the row. */
  nameOf: (extension: CodingExtension) => ReactNode;
  nameTitle: string;
  period: Period;
  picked?: string;
}) {
  const lastAlign = last.isNumber ? '!text-right' : '';
  return (
    <table aria-label={label} className="w-full table-fixed border-separate border-spacing-0">
      <thead className="max-md:sr-only">
        <tr>
          <th scope="col" className={`${TH} !pl-2`}>
            {nameTitle}
          </th>
          <th scope="col" className={`${TH} w-[36%] !text-right md:w-[23%]`}>
            Used in
          </th>
          <th scope="col" className={`${TH} ${WIDE} w-[28%]`}>
            Last use
          </th>
          <th scope="col" className={`${TH} ${WIDE} w-[15%] !pr-2 ${lastAlign}`}>
            {last.title}
          </th>
        </tr>
      </thead>
      <tbody>
        {extensions.map((extension) => {
          const { name, uses } = extension;
          const use = lastUseOrVerdict(extension, period, everOf(extension));
          return (
            <tr key={name} className={name === picked ? 'bg-sel' : 'hover:bg-hover'}>
              <th scope="row" className={`${TD} rounded-l-[5px] !pl-2 text-left font-normal`}>
                {nameOf(extension)}
                <span className="pointer-events-none mb-1 block text-xs text-fg-3 md:hidden">
                  {use}
                </span>
              </th>
              <td
                className={`${TD} text-right max-md:rounded-r-[5px] max-md:!pr-2 ${uses > 0 ? '' : 'text-fg-3'}`}
              >
                {usedInText(extension)}
              </td>
              <td className={`${TD} ${WIDE} text-fg-2`}>{use}</td>
              <td className={`${TD} ${WIDE} rounded-r-[5px] !pr-2 text-fg-2 ${lastAlign}`}>
                {last.cell(extension)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
