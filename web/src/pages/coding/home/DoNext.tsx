import { Link } from 'react-router-dom';
import type { CodingOverview } from '../../../api/coding';
import { Label, LoadError, Planned, SECOND_ACTION, Sentence, TEXT_LINK, WaitingRows } from '../kit';
import { ScopeChip } from '../suggestions/ScopeChip';
import { useSuggestions } from '../suggestions/useSuggestions';
import { findingPath, modelName, PATHS, plainSentence } from '../words';

const SHOWN = 3;
const NEW_MODEL_MS = 14 * 24 * 3_600_000;

/** The first suggestions, which make the setup of the person better. */
export function DoNext({ overview }: { overview: CodingOverview }) {
  const { claimsQuery, findingsQuery, open } = useSuggestions();
  const failed = [findingsQuery, claimsQuery].find(({ data, isError }) => isError && !data);
  const since = Date.now() - NEW_MODEL_MS;
  const [oldest] = overview.weeks.filter(({ sessions }) => sessions > 0);
  const [newest] = [...overview.done.by_model].sort((a, b) =>
    b.first_seen_at.localeCompare(a.first_seen_at)
  );
  const isNew =
    newest !== undefined &&
    Date.parse(newest.first_seen_at) > since &&
    oldest !== undefined &&
    Date.parse(newest.first_seen_at) >= Date.parse(oldest.to);

  return (
    <section aria-labelledby="do-next" className="min-w-0">
      <Label>
        <span id="do-next">Do next, to make your setup better</span>
      </Label>
      {failed?.error ? (
        <LoadError
          title="Could not load the suggestions."
          error={failed.error}
          onRetry={() => void failed.refetch()}
        />
      ) : findingsQuery.isPending || claimsQuery.isPending ? (
        <WaitingRows rows={3} />
      ) : (
        <ol className="m-0 mt-2 list-none p-0">
          {open.slice(0, SHOWN).map((suggestion, index) => (
            <li
              key={suggestion.id}
              className="flex items-start gap-3 border-b border-line py-3 last:border-b-0"
            >
              <span aria-hidden="true" className="w-3.5 shrink-0 font-extrabold text-accent">
                {index + 1}
              </span>
              <span className="min-w-0 flex-1">
                <span className="block break-words font-semibold leading-[1.4]">
                  <Sentence>{suggestion.title}</Sentence>
                </span>
                <span className="mt-1 block">
                  <ScopeChip suggestion={suggestion} />
                </span>
              </span>
              <Link
                to={
                  suggestion.finding
                    ? findingPath(suggestion.id)
                    : `${PATHS.suggestions}#${suggestion.id}`
                }
                aria-label={`Open: ${plainSentence(suggestion.title)}`}
                className={SECOND_ACTION}
              >
                Open
              </Link>
            </li>
          ))}
          {open.length === 0 ? (
            <li className="py-3 leading-[1.5] text-fg-2">
              Nothing to change right now. A suggestion shows up here when something comes back in
              several sessions.
            </li>
          ) : null}
          {isNew ? (
            <li className="flex items-start gap-3 border-t border-line py-3">
              <span aria-hidden="true" className="w-3.5 shrink-0 text-accent">
                ◆
              </span>
              <span className="min-w-0 flex-1 leading-[1.45] text-fg-2">
                <strong className="block text-fg">{modelName(newest.model)} is new here</strong>
                A skill that helped an older model may do nothing for this one. Testing your skills
                again: <Planned />
              </span>
              <Link to={PATHS.evals} className={SECOND_ACTION}>
                Evals
              </Link>
            </li>
          ) : null}
        </ol>
      )}
      {open.length > SHOWN ? (
        <Link to={PATHS.suggestions} className={`mt-1 inline-block ${TEXT_LINK}`}>
          All {open.length} suggestions
        </Link>
      ) : null}
    </section>
  );
}
