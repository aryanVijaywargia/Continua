import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { useModelColor } from '../home/useHomeChart';
import { Bar, Dot, NUMBER, TD, TH } from '../kit';
import { modelName } from '../words';
import { hasTimes, usesIn, type UseSlots } from './uses';
import { lastUseText } from './verdict';

const WIDE = 'max-md:hidden';
/** The models and the last use need more room when a card stands beside the list. */
const WIDEST = { alone: 'max-[1279px]:hidden', beside: 'max-[1849px]:hidden' };
interface Tag {
  text: string;
  tone: string;
}

/** Skills or servers, the most used one first, with their use over time. */
export function UseList({
  beside = false,
  colorOf,
  extensions,
  label,
  nameOf = ({ name }) => name,
  nameTitle,
  picked,
  replace,
  slots,
  tagOf,
  toOf,
  usesTitle,
}: {
  /** Whether a card stands beside the list. */
  beside?: boolean;
  colorOf: (name: string) => string;
  picked?: string;
  replace: boolean;
  slots: UseSlots;
  extensions: readonly CodingExtension[];
  label: string;
  nameOf?: (extension: CodingExtension) => string;
  nameTitle: string;
  tagOf?: (extension: CodingExtension) => Tag | undefined;
  toOf: (name: string) => string;
  usesTitle: string;
}) {
  const modelColor = useModelColor();
  const most = Math.max(1, ...extensions.map(({ uses }) => uses));
  const widest = beside ? WIDEST.beside : WIDEST.alone;
  const showsTimes = hasTimes(extensions);
  return (
    <table aria-label={label} className="w-full table-fixed border-separate border-spacing-0">
      <thead className="max-md:sr-only">
        <tr>
          <th scope="col" className={`${TH} !pl-2`}>
            {nameTitle}
          </th>
          {showsTimes ? (
            <th scope="col" className={`${TH} ${WIDE} w-[150px]`}>
              Use over time
            </th>
          ) : null}
          <th scope="col" className={`${TH} ${NUMBER} w-[84px]`}>
            {usesTitle}
          </th>
          <th scope="col" className={`${TH} ${WIDE} w-[17%]`}>
            In sessions
          </th>
          <th scope="col" className={`${TH} ${widest} w-[21%]`}>
            Models
          </th>
          <th scope="col" className={`${TH} ${widest} w-[122px] !pr-2`}>
            Last use
          </th>
        </tr>
      </thead>
      <tbody>
        {extensions.map((extension) => {
          const { listed_sessions, name, used_by, used_sessions, uses } = extension;
          const next = tagOf?.(extension);
          const all = Math.max(listed_sessions, used_sessions);
          return (
            <tr key={name} className={`relative ${name === picked ? 'bg-sel' : 'hover:bg-hover'}`}>
              <th scope="row" className={`${CELL} rounded-l-[6px] !pl-2 text-left font-normal`}>
                <span className="flex min-w-0 items-center gap-x-2 max-md:flex-wrap">
                  <Dot color={colorOf(name)} />
                  <Link
                    to={toOf(name)}
                    replace={replace}
                    aria-current={name === picked ? 'true' : undefined}
                    className="truncate font-mono text-[12.5px] font-medium after:absolute after:inset-0"
                  >
                    {nameOf(extension)}
                  </Link>
                  {next ? (
                    <span
                      className={`shrink-0 rounded-[5px] px-1.5 text-[11px] font-medium leading-[18px] ${next.tone}`}
                    >
                      {next.text}
                    </span>
                  ) : null}
                </span>
              </th>
              {showsTimes ? (
                <td className={`${CELL} ${WIDE}`}>
                  <Spark color={colorOf(name)} values={usesIn(extension, slots)} />
                </td>
              ) : null}
              <td className={`${CELL} ${NUMBER}`}>
                <span className="font-medium">{uses.toLocaleString('en-US')}</span>
                <span className="ml-auto mt-1 block w-14">
                  <Bar color={colorOf(name)} share={uses / most} />
                </span>
              </td>
              <td className={`${CELL} ${WIDE} text-fg-2`}>
                {used_sessions} <span className="text-fg-3">of {all}</span>
              </td>
              <td className={`${CELL} ${widest} text-fg-2`}>
                <Shares
                  parts={used_by.map(({ model, uses: own }) => ({
                    name: modelName(model),
                    color: model ? modelColor(model) : 'var(--series-rest)',
                    value: own,
                  }))}
                />
              </td>
              <td className={`${CELL} ${widest} rounded-r-[6px] !pr-2 text-xs text-fg-2`}>
                {lastUseText(extension)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

const CELL = `${TD} !h-[46px]`;

/** A small column for each day. */
export function Spark({
  color,
  height = 24,
  values,
}: {
  color: string;
  height?: number;
  values: readonly number[];
}) {
  const most = Math.max(1, ...values);
  return (
    <span aria-hidden="true" className="flex items-end gap-px" style={{ height }}>
      {values.map((value, index) => (
        <span
          key={index}
          className="min-h-[2px] flex-1 rounded-[1px]"
          style={{
            background: value > 0 ? color : 'var(--heat-0)',
            height: `${(value / most) * 100}%`,
          }}
        />
      ))}
    </span>
  );
}

function Shares({
  parts,
}: {
  parts: Array<{ name: string; color: string; value: number }>;
}): ReactNode {
  const total = parts.reduce((sum, { value }) => sum + value, 0);
  const text = parts.map(({ name, value }) => `${name} ${Math.round((100 * value) / total)}%`);
  return (
    <span title={text.join(', ')}>
      <span className="block truncate text-xs">
        {parts[0]?.name}
        {parts.length > 1 ? <span className="text-fg-3"> +{parts.length - 1}</span> : null}
        <span className="sr-only">{text.join(', ')}</span>
      </span>
      <span aria-hidden="true" className="mt-1.5 flex h-1 gap-0.5">
        {parts.map(({ color, value }, index) => (
          <span
            key={index}
            className="rounded-[2px]"
            style={{ background: color, flex: `${value} 1 0` }}
          />
        ))}
      </span>
    </span>
  );
}
