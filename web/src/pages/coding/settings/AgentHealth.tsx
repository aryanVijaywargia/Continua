import type { CodingAgentHealth } from '../../../api/coding';
import { Fold } from '../Row';
import { LIST, plural } from '../words';

/** Under this part of known records, the numbers of an agent need a warning. */
const GOOD_COVERAGE = 0.99;

const UNKNOWN_LEVELS: Record<CodingAgentHealth['unknown'][number]['level'], string> = {
  record_type: 'new kind of record',
  subtype: 'new kind of system record',
  block_type: 'new kind of content',
  missing_field: 'missing field',
};

/** More versions than this are folded: an agent with updates each day has dozens. */
const VERSIONS_SHOWN = 4;

/** How much of the logs of one agent Continua understands. Open when a number can be wrong. */
export function AgentHealth({ health }: { health: CodingAgentHealth }) {
  const share = health.records === 0 ? 1 : health.known_records / health.records;
  const good = share >= GOOD_COVERAGE;
  // Rounded down, so 99.96% does not read as all of it.
  const percent = Math.floor(share * 1000) / 10;
  const unchecked = health.versions.filter((version) => !version.checked);
  const versions = health.versions.map((version) => (
    <span key={version.version}>
      <span className="font-mono text-fg">{version.version}</span>{' '}
      <span className={version.checked ? 'text-fg-2' : 'text-warn'}>
        {version.checked ? 'checked' : 'not checked yet'}
      </span>
    </span>
  ));
  return (
    <>
      <span aria-hidden="true" className="my-1.5 block h-1.5 overflow-hidden rounded-[2px] bg-bar">
        <span
          className={`block h-full ${good ? 'bg-ok' : 'bg-warn'}`}
          style={{ width: `${share * 100}%` }}
        />
      </span>
      <Fold
        open={!good || unchecked.length > 0 || health.files_failed > 0}
        summary={
          <>
            <span className={good ? '' : 'font-medium text-warn'}>
              Continua understands {percent}% of {plural(health.records, 'record')}
            </span>
          </>
        }
      >
        <dl className="m-0 grid grid-cols-[76px_minmax(0,1fr)] gap-y-1">
          {/* OpenCode has all its sessions in one file. */}
          <dt className="text-fg-3">{health.agent === 'opencode' ? 'Sessions' : 'Files'}</dt>
          <dd className="m-0 text-fg-2">
            {health.files_read} read
            {health.files_failed > 0 ? (
              <span className="text-warn">, {health.files_failed} could not be read</span>
            ) : null}
            {health.skipped_lines > 0
              ? `, ${plural(health.skipped_lines, 'broken line')} left out`
              : ''}
          </dd>
          <dt className="text-fg-3">Versions</dt>
          <dd className="m-0 flex flex-wrap gap-x-4 gap-y-1">
            {health.versions.length === 0 && health.files_read > 0 ? (
              <span className="text-fg-2">The files do not say which version wrote them</span>
            ) : null}
            {versions.length > VERSIONS_SHOWN ? (
              <details>
                <summary className="cursor-pointer text-fg-2 hover:text-fg">
                  {versions.length} versions
                  {unchecked.length > 0 ? `, ${unchecked.length} not checked yet` : ''}
                </summary>
                <div className="mt-1 flex flex-wrap gap-x-4 gap-y-1">{versions}</div>
              </details>
            ) : (
              versions
            )}
          </dd>
          {health.unknown.length > 0 ? (
            <>
              <dt className="text-fg-3">Not known</dt>
              <dd className="m-0">
                <ul className="m-0 list-none space-y-0.5 p-0">
                  {health.unknown.map((entry) => (
                    <li key={`${entry.level}-${entry.name}`} className="text-fg-2">
                      <span className="break-words font-mono text-fg">{entry.name}</span> ×
                      {entry.count}, {UNKNOWN_LEVELS[entry.level]}
                      {entry.first_version ? ` since ${entry.first_version}` : ''}
                    </li>
                  ))}
                </ul>
              </dd>
            </>
          ) : null}
        </dl>
        {unchecked.length > 0 ? (
          <p className="m-0 mt-2 text-warn">
            Sessions of{' '}
            {unchecked.length > VERSIONS_SHOWN
              ? `${unchecked.length} versions`
              : `${unchecked.length === 1 ? 'version' : 'versions'} ${LIST.format(unchecked.map(({ version }) => version))}`}{' '}
            are marked “numbers not checked” in the list. Their numbers can be wrong until Continua
            knows the new format.
          </p>
        ) : null}
      </Fold>
    </>
  );
}
