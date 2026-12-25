import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Code, Sentence, TEXT_LINK } from '../kit';
import { findingPath, findingTitle, toolName } from '../words';
import { Decide } from './Decide';
import { Change, OneLine, Part } from './parts';
import type { Suggestion } from './useSuggestions';

/** So many are there at once. The others come with a click. */
const SHOWN = 3;

/** A suggestion that several things ask for: the change once, and below it all of them. */
export function GroupBody({ suggestion: { claim, reasons } }: { suggestion: Suggestion }) {
  return (
    <>
      <Part title="What to do">
        {claim.where && claim.change ? (
          <OneLine file={claim.where}> It helps with all {reasons.length} cases.</OneLine>
        ) : (
          <>
            One change helps with all {reasons.length} cases.{' '}
            {claim.change ? <Sentence>{claim.change}</Sentence> : null}
          </>
        )}
      </Part>
      {claim.where && claim.change ? (
        <Change file={claim.where} path={claim.file} text={claim.change} />
      ) : null}
      <Decide
        reasons={reasons}
        change={claim.where ? claim.change : undefined}
        file={claim.can_add ? claim.where : undefined}
        path={claim.file}
      />
      <Part title="What Continua saw">
        It saw {reasons.length} cases. Open one for its proof, or to make a skill or an eval from
        it.
      </Part>
      <Rows
        name="the ones of this change"
        rows={reasons.map(({ about, finding, id }) => (
          <li key={id} className="border-b border-line leading-[1.45] last:border-b-0">
            {finding ? (
              <Link
                to={findingPath(finding.id)}
                className="block py-2 underline-offset-[3px] [overflow-wrap:anywhere] hover:underline max-md:py-2.5"
              >
                {findingTitle(finding)}
              </Link>
            ) : (
              <span className="block py-2">
                {id === claim.id ? <Sentence>{about}</Sentence> : <Code>{toolName(about)}</Code>}
              </span>
            )}
          </li>
        ))}
      />
    </>
  );
}

function Rows({ name, rows }: { name: string; rows: readonly ReactNode[] }) {
  const [all, setAll] = useState(false);
  // One more row takes no more room than the button.
  const shown = all || rows.length <= SHOWN + 1 ? rows : rows.slice(0, SHOWN);
  return (
    <>
      <ul className="m-0 mt-2.5 list-none border-t border-line p-0">{shown}</ul>
      {shown.length < rows.length ? (
        <button
          type="button"
          aria-label={`Show all ${rows.length}, ${name}`}
          onClick={() => setAll(true)}
          className={`mt-1 max-md:min-h-[40px] ${TEXT_LINK}`}
        >
          Show all {rows.length}
        </button>
      ) : null}
    </>
  );
}
