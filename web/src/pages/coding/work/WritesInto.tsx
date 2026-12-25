import { Fragment } from 'react';
import { Code } from '../kit';

/** So many are in view. */
const NAMED = 3;

/**
 * Which files a button changes, before the click. The name of a project is not enough for somebody who has several
 * copies of it.
 */
export function WritesInto({
  files,
  isNew = false,
}: {
  files: readonly string[];
  /** Of a single file that is not there yet. */
  isNew?: boolean;
}) {
  const all = [...new Set(files)];
  const more = all.length - NAMED;
  return all.length > 0 ? (
    <span className="[overflow-wrap:anywhere]">
      Continua{' '}
      {isNew
        ? 'makes this new file'
        : `writes into ${all.length === 1 ? 'this file' : 'these files'}`}
      :{' '}
      {all.slice(0, NAMED).map((file, index) => (
        <Fragment key={file}>
          {index > 0 ? ', ' : null}
          <Code>{file}</Code>
        </Fragment>
      ))}
      {more > 0 ? ` and ${more} more` : null}
    </span>
  ) : null;
}
