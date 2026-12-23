import { Link } from 'react-router-dom';
import type { CodingFailingCommand } from '../../../api/coding';
import { Card, CardHead } from '../kit';
import { proofPath, shareText, whenInSentence } from '../words';

const SHOWN = 7;

/** The commands that fail most, because each failure costs the agent another try. */
export function FailingCommands({ commands }: { commands: readonly CodingFailingCommand[] }) {
  const rows = commands.slice(0, SHOWN);
  const most = Math.max(...rows.map(({ runs }) => runs));
  return (
    <Card labelledBy="commands">
      <CardHead id="commands" title="Commands that fail most" note="failed of all runs" />
      {rows.length === 0 ? <p className="m-0 text-fg-2">No command failed in this time.</p> : null}
      <ul className="-mx-2 my-0 list-none p-0">
        {rows.map(({ failed, last_failed_at, name, proof, runs }) => (
          <li key={name}>
            <Link
              to={proofPath(proof)}
              title={`${name}\nLast failed ${whenInSentence(last_failed_at)}`}
              className="block rounded-[6px] px-2 py-2 hover:bg-hover"
            >
              <span className="mb-1.5 flex items-baseline gap-2">
                <span className="min-w-0 flex-1 truncate font-mono text-xs">{name}</span>
                <span className="font-medium">
                  {failed.toLocaleString('en-US')}{' '}
                  <span className="font-normal text-fg-3">of {runs.toLocaleString('en-US')}</span>
                </span>
                <span className="w-[34px] text-right text-xs text-fg-3">
                  {shareText(failed, runs)}
                </span>
              </span>
              <span aria-hidden="true" className="flex h-1.5 gap-0.5">
                <span
                  className="min-w-[2px] rounded-[2px] bg-alarm"
                  style={{ width: `${(100 * failed) / most}%` }}
                />
                <span
                  className="rounded-[2px] bg-bar"
                  style={{ width: `${(100 * (runs - failed)) / most}%` }}
                />
              </span>
            </Link>
          </li>
        ))}
      </ul>
    </Card>
  );
}
