import { useState } from 'react';
import type { CodingTool } from '../../../api/coding';
import { formatDuration } from '../../../utils/format';
import { Bar, Card, CardHead, NUMBER, QUIET_ACTION, TD, TH } from '../kit';
import { NOT_KNOWN, shareText } from '../words';

const SHOWN = 10;
/** More than this part of the calls is a lot. */
const MANY_FAILED = 0.1;

/** The tools that an agent has without a server. */
export function BuiltInTools({ tools }: { tools: readonly CodingTool[] }) {
  const [showsAll, setShowsAll] = useState(false);
  const most = Math.max(...tools.map(({ calls }) => calls));
  return (
    <Card labelledBy="built-in" className="!pb-1.5">
      <CardHead id="built-in" title="Built-in tools" note="what the agents have on their own" />
      {tools.length === 0 ? (
        <p className="m-0 pb-2 text-fg-2">No session used one in this time.</p>
      ) : (
        <table
          aria-label="Built-in tools"
          className="w-full table-fixed border-separate border-spacing-0"
        >
          <thead>
            <tr>
              <th scope="col" className={TH}>
                Tool
              </th>
              <th scope="col" className={`${TH} w-[34%]`}>
                Calls
              </th>
              <th scope="col" className={`${TH} ${NUMBER} w-[18%]`}>
                Failed
              </th>
              <th scope="col" className={`${TH} ${NUMBER} w-[18%] max-md:hidden`}>
                Usually takes
              </th>
            </tr>
          </thead>
          <tbody>
            {tools
              .slice(0, showsAll ? undefined : SHOWN)
              .map(({ calls, failed, median_duration_ms, name, without_result = 0 }) => (
                <tr key={name} className="hover:bg-hover">
                  <th
                    scope="row"
                    title={name}
                    className={`${TD} truncate text-left font-mono text-xs font-medium`}
                  >
                    {name}
                  </th>
                  <td className={TD}>
                    <span className="flex items-center gap-3">
                      <span className="w-12 shrink-0 text-right">
                        {calls.toLocaleString('en-US')}
                      </span>
                      <span className="flex-1">
                        <Bar share={calls / most} />
                      </span>
                    </span>
                  </td>
                  <td
                    className={`${TD} ${NUMBER} ${failed / (calls - without_result) > MANY_FAILED ? 'text-err' : 'text-fg-2'}`}
                  >
                    {without_result < calls ? (
                      <>
                        {failed.toLocaleString('en-US')}
                        <span className="ml-2 inline-block w-9 text-xs text-fg-3 max-md:hidden">
                          {shareText(failed, calls - without_result)}
                        </span>
                      </>
                    ) : (
                      <span className="text-fg-3">{NOT_KNOWN}</span>
                    )}
                  </td>
                  <td className={`${TD} ${NUMBER} text-fg-2 max-md:hidden`}>
                    {median_duration_ms === undefined ? '–' : formatDuration(median_duration_ms)}
                  </td>
                </tr>
              ))}
          </tbody>
        </table>
      )}
      {tools.length > SHOWN ? (
        <button
          type="button"
          aria-expanded={showsAll}
          onClick={() => setShowsAll(!showsAll)}
          className={`-ml-2 mt-1 ${QUIET_ACTION}`}
        >
          {showsAll ? 'Show less' : `Show ${tools.length - SHOWN} more`}
        </button>
      ) : null}
    </Card>
  );
}
