import type { CodingEffect, CodingEffectNumber } from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import {
  Bar,
  Card,
  CardHead,
  Chip,
  type ChipTone,
  LoadError,
  PAGE,
  PageTitle,
  Sentence,
  STACK,
  Waiting,
} from '../kit';
import { fullName } from '../projectLook';
import { useCodingEffects } from '../queries';
import { useAllTime } from '../view';
import { AGENT_NAMES } from '../words';

/** The verdict `unknown` has no chip. Each but `same` has a sentence that says why it is so. */
const VERDICTS: Record<
  Exclude<CodingEffect['verdict'], 'unknown'>,
  { tone: ChipTone; word: string }
> = {
  better: { tone: 'good', word: 'Better' },
  worse: { tone: 'bad', word: 'Worse' },
  mixed: { tone: 'look', word: 'Better and worse' },
  same: { tone: 'plain', word: 'No big difference' },
};

const TRENDS: Record<CodingEffectNumber['trend'], { bar: string; word: string }> = {
  lower: { bar: 'var(--ok)', word: 'Less than before' },
  higher: { bar: 'var(--alarm)', word: 'More than before' },
  same: { bar: 'var(--fg-2)', word: 'About the same' },
  unknown: { bar: 'var(--fg-2)', word: 'No clear difference' },
};

/** Of which projects the sessions count, when it is not one with a name. */
const SCOPES: Record<CodingEffect['scope'], string> = {
  project: 'One project',
  some_projects: 'Some projects',
  all_projects: 'All projects',
  no_project: 'No project',
};

/** What came after each change of the setup: better, worse, or nothing that shows. */
export function ChangesPage() {
  useDocumentTitle('Did it help?');
  const effects = useCodingEffects(useAllTime());
  const { data } = effects;
  const known = data?.changes.filter(({ verdict }) => verdict !== 'unknown') ?? [];
  const open = data?.changes.filter(({ verdict }) => verdict === 'unknown') ?? [];

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle lead="After each change of your setup, Continua compares the sessions of before with those since then. A difference can also have another reason, such as other work.">
        Did it help?
      </PageTitle>
      {!data ? (
        effects.isError ? (
          <LoadError
            title="Could not compare your sessions."
            error={effects.error}
            onRetry={() => void effects.refetch()}
          />
        ) : (
          <Waiting className="h-[430px]" />
        )
      ) : data.changes.length === 0 ? (
        <Card label="Changes">
          <p className="m-0 max-w-[90ch] leading-[1.5] text-fg-2">
            Continua knows of no change yet. One shows up here when you take a suggestion, switch
            something off, or use another main model or a new skill, and when an agent changes your
            CLAUDE.md or AGENTS.md. What you change in an editor yourself is not in the sessions, so
            it is not here.
          </p>
        </Card>
      ) : (
        <>
          <Changes changes={known} title="What your sessions show" />
          <Changes changes={open} title="Too early or not clear" />
        </>
      )}
    </div>
  );
}

function Changes({ changes, title }: { changes: readonly CodingEffect[]; title: string }) {
  return changes.length > 0 ? (
    <Card label={title}>
      <CardHead title={title} />
      <ul className="m-0 list-none p-0">
        {changes.map((change) => (
          <Change key={change.id} change={change} />
        ))}
      </ul>
    </Card>
  ) : null;
}

function Change({ change }: { change: CodingEffect }) {
  const { agent, at, beside, numbers, repository, says, scope, title, until, verdict } = change;
  return (
    <li className="border-t border-line py-3 first:border-t-0 first:pt-1">
      <h3 className="m-0 text-[length:inherit] font-medium leading-[1.4] [overflow-wrap:anywhere]">
        <Sentence>{title}</Sentence>
      </h3>
      <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-3">
        {verdict === 'unknown' ? null : (
          <Chip tone={VERDICTS[verdict].tone}>{VERDICTS[verdict].word}</Chip>
        )}
        <span>
          <span>{repository ? fullName(repository) : SCOPES[scope]}</span> · {AGENT_NAMES[agent]} ·{' '}
          <DateTime relative value={at} />
          {until ? (
            <>
              , taken back <DateTime relative value={until} />
            </>
          ) : null}
        </span>
      </div>
      {verdict !== 'same' ? (
        <p className="m-0 mt-2 max-w-[90ch] leading-[1.5] text-fg-2">{says}</p>
      ) : null}
      {numbers.length > 0 ? (
        <ul className="m-0 mt-2 list-none space-y-2 p-0">
          {numbers.map((number) => (
            <NumberRow key={number.says} number={number} />
          ))}
        </ul>
      ) : null}
      {beside ? (
        <p className="m-0 mt-2 max-w-[90ch] break-words text-xs leading-[1.5] text-fg-3">
          <Sentence>{beside}</Sentence>
        </p>
      ) : null}
    </li>
  );
}

/** Two bars, before over since, with the sentence that has the numbers. */
function NumberRow({ number: { after, before, says, trend } }: { number: CodingEffectNumber }) {
  const { bar, word } = TRENDS[trend];
  const most = Math.max(before, after) || 1;
  return (
    <li className="flex items-start gap-3">
      <span className="mt-1 w-[72px] shrink-0 space-y-[3px]" title={word}>
        <Bar share={before / most} color="var(--bar)" />
        <Bar share={after / most} color={bar} />
      </span>
      <span className="min-w-0 max-w-[90ch] break-words leading-[1.45] text-fg">
        <span className="sr-only">{word}: </span>
        <Sentence>{says}</Sentence>
      </span>
    </li>
  );
}
