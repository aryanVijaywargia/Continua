import type { CodingAgentHealth } from '../../../api/coding';
import { plural } from '../words';

/** Under this part of known records, the numbers of an agent need a warning. */
const GOOD_COVERAGE = 0.99;

const UNKNOWN_LEVELS: Record<CodingAgentHealth['unknown'][number]['level'], string> = {
  record_type: 'new kind of record',
  subtype: 'new kind of system record',
  block_type: 'new kind of content',
  missing_field: 'missing field',
};

/** How much of the logs of one agent Continua understands. */
export function AgentHealth({ health }: { health: CodingAgentHealth }) {
  const share = health.records === 0 ? 1 : health.known_records / health.records;
  const good = share >= GOOD_COVERAGE;
  // Rounded down, so 99.96% does not read as all of it.
  const percent = Math.floor(share * 1000) / 10;
  const unchecked = health.versions.filter((version) => !version.checked);
  return (
    <div className="mt-3 max-w-[640px]">
      <p className={`m-0 text-[13px] ${good ? 'text-fg-2' : 'font-bold text-warn'}`}>
        Continua understands {percent}% of {plural(health.records, 'record')}
      </p>
      <div aria-hidden="true" className="mt-1.5 flex h-[5px] gap-[2px]">
        <span className={good ? 'bg-ok' : 'bg-warn'} style={{ flex: health.known_records }} />
        {health.known_records < health.records ? (
          <span
            className="min-w-[4px] border border-line-strong"
            style={{ flex: health.records - health.known_records }}
          />
        ) : null}
      </div>
      <dl className="m-0 mt-3 grid grid-cols-[110px_minmax(0,1fr)] gap-y-1.5 text-[13px]">
        <dt className="text-fg-3">Files</dt>
        <dd className="m-0 text-fg">
          {health.files_read} read
          {health.files_failed > 0 ? `, ${health.files_failed} could not be read` : ''}
          {health.skipped_lines > 0
            ? `, ${plural(health.skipped_lines, 'broken line')} left out`
            : ''}
        </dd>
        <dt className="text-fg-3">Versions</dt>
        <dd className="m-0 flex flex-wrap gap-x-4 gap-y-1 text-fg">
          {health.versions.map((version) => (
            <span key={version.version}>
              <span className="font-mono text-xs">{version.version}</span>{' '}
              <span className={version.checked ? 'text-fg-2' : 'text-warn'}>
                {version.checked ? 'checked' : 'not checked yet'}
              </span>
            </span>
          ))}
        </dd>
        {health.unknown.length > 0 ? (
          <>
            <dt className="text-fg-3">Not known</dt>
            <dd className="m-0">
              <ul className="m-0 list-none space-y-0.5 p-0">
                {health.unknown.map((entry) => (
                  <li key={`${entry.level}-${entry.name}`} className="text-fg-2">
                    <span className="font-mono text-xs text-fg">{entry.name}</span> ×{entry.count},{' '}
                    {UNKNOWN_LEVELS[entry.level]}
                    {entry.first_version ? ` since ${entry.first_version}` : ''}
                  </li>
                ))}
              </ul>
            </dd>
          </>
        ) : null}
      </dl>
      {unchecked.length > 0 ? (
        <p className="m-0 mt-3 max-w-[64ch] text-[13px] leading-5 text-warn">
          Sessions of version {unchecked.map((version) => version.version).join(', ')} are marked
          “numbers not checked” in the list. Their numbers can be wrong until Continua knows the new
          format.
        </p>
      ) : null}
    </div>
  );
}
