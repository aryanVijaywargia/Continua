import { useState } from 'react';
import { ArrowRight, FileText, Play, Scale, type LucideIcon } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingFinding, CodingSkillAdvice } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { NumberCard, NumberCards, PartsBar } from '../charts/NumberCard';
import { BESIDE } from '../findings/look';
import {
  Bar,
  Card,
  CardHead,
  Label,
  LoadError,
  MAIN_ACTION,
  NUMBER,
  PAGE,
  PageTitle,
  SECOND_ACTION,
  STACK,
  TD,
  TH,
  Waiting,
} from '../kit';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, useProjectLook } from '../projectLook';
import { useCodingDraft, useCodingSkills } from '../queries';
import { useAllTime } from '../view';
import { chipOfNow, useSkillTests } from '../skills/testWords';
import { useScrollToPicked } from '../scrollToPicked';
import { Stats } from '../sessions/SessionPeek';
import { useSuggestions } from '../suggestions/useSuggestions';
import {
  ageText,
  draftPath,
  findingPath,
  findingTitle,
  plural,
  shortAge,
  skillPath,
} from '../words';

const SHOWN = 5;
const TWO_COLUMNS =
  'grid items-start gap-3 min-[1417px]:grid-cols-[minmax(0,1.3fr)_minmax(360px,1fr)]';

/** The evals that Continua can write today, and the skills that are worth a test. */
export function EvalsPage() {
  useDocumentTitle('Evals');
  const isWide = useMediaQuery('(min-width: 1417px)');
  const { findingsQuery, openFindings } = useSuggestions();
  const [picked, setPicked] = useState<string>();
  const ready = openFindings.filter(
    ({ drafts, drafts_off }) => !drafts_off && drafts.includes('eval')
  );
  const open = ready.find(({ id }) => id === picked) ?? ready[0];
  const card = useScrollToPicked<HTMLDivElement>(picked, !isWide);
  const advice = useCodingSkills(useAllTime());
  // The same skills as below "Worth a test" on the page of the skills.
  const toTest = advice.data?.skills
    .filter(({ group }) => group === 'worth_a_test')
    .sort((a, b) => sessionsOf(b).opened - sessionsOf(a).opened);

  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Evals</PageTitle>
      {findingsQuery.isError && !findingsQuery.data ? (
        <LoadError
          title="Could not load what came back in your sessions."
          error={findingsQuery.error}
          onRetry={() => void findingsQuery.refetch()}
        />
      ) : findingsQuery.isPending ? (
        <Waiting className="h-[420px]" />
      ) : (
        <>
          <NumberCards label="Your evals in numbers">
            <NumberCard
              name="Ready to write"
              value={`${ready.length}`}
              note="from what came back in your sessions"
            />
            <NumberCard
              name="Projects with one"
              value={`${new Set(ready.map(({ repository }) => repository.id)).size}`}
              note="each eval repeats a task of one project"
            />
            <NumberCard
              name="Skills worth a test"
              value={toTest ? `${toTest.length}` : '–'}
              note="used often, and nobody knows if they help"
            />
            <SkillsTested />
          </NumberCards>
          <div className={TWO_COLUMNS}>
            <div className={STACK}>
              <Card labelledBy="ready" className="!pb-1.5">
                <CardHead id="ready" title="Evals that Continua can write now" />
                {ready.length === 0 ? (
                  <p className="m-0 pb-2 text-fg-2">
                    None right now. Continua can write one when something comes back in several
                    sessions of a project, and it has the text of those sessions.
                  </p>
                ) : (
                  <Ready findings={ready} open={open?.id} onPick={setPicked} />
                )}
              </Card>
              {!isWide && open ? (
                <div ref={card} className="scroll-mt-[calc(var(--top)+12px)]">
                  <EvalPeek key={open.id} finding={open} />
                </div>
              ) : null}
              {advice.isError && !toTest ? (
                <LoadError
                  title="Could not load the skills."
                  error={advice.error}
                  onRetry={() => void advice.refetch()}
                />
              ) : (
                <SkillsToTest skills={toTest?.slice(0, SHOWN) ?? []} />
              )}
              <Steps />
            </div>
            {isWide && open ? (
              <div className={BESIDE}>
                <EvalPeek key={open.id} finding={open} />
              </div>
            ) : null}
          </div>
        </>
      )}
    </div>
  );
}

function Ready({
  findings,
  onPick,
  open,
}: {
  findings: readonly CodingFinding[];
  onPick: (id: string) => void;
  open?: string;
}) {
  const lookOf = useProjectLook();
  const now = new Date();
  const most = Math.max(1, ...findings.map(({ session_count }) => session_count));
  return (
    <table aria-label="Evals" className="w-full table-fixed border-separate border-spacing-0">
      <thead className="max-md:sr-only">
        <tr>
          <th scope="col" className={`${TH} !pl-2`}>
            Came from
          </th>
          <th scope="col" className={`${TH} w-[120px] max-md:hidden`}>
            Sessions
          </th>
          <th scope="col" className={`${TH} ${NUMBER} w-[74px] !pr-2 max-md:hidden`}>
            Last seen
          </th>
        </tr>
      </thead>
      <tbody>
        {findings.map((finding) => {
          const { id, last_seen_at, repository, session_count } = finding;
          return (
            <tr key={id} className={`relative ${id === open ? 'bg-sel' : 'hover:bg-hover'}`}>
              <th
                scope="row"
                className={`${TD} !h-[52px] rounded-l-[6px] !pl-2 text-left font-normal`}
              >
                <span className="flex items-start gap-2.5">
                  <span className="mt-0.5 flex">
                    <ProjectIcon
                      name={repository.name}
                      size={18}
                      tint={lookOf(repository.id).tint}
                    />
                  </span>
                  <span className="min-w-0">
                    <button
                      type="button"
                      aria-pressed={id === open}
                      onClick={() => onPick(id)}
                      className="block max-w-full truncate text-left font-medium after:absolute after:inset-0"
                    >
                      {findingTitle(finding)}
                    </button>
                    <span className="block truncate text-xs text-fg-3">{fullName(repository)}</span>
                  </span>
                </span>
              </th>
              <td className={`${TD} max-md:hidden`}>
                <span className="font-medium">{session_count}</span>
                <span className="mt-1 block w-20">
                  <Bar share={session_count / most} />
                </span>
              </td>
              <td
                className={`${TD} ${NUMBER} rounded-r-[6px] !pr-2 text-xs text-fg-3 max-md:hidden`}
              >
                {shortAge(last_seen_at, now)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

const LINES = 16;

/** The files of one eval, before the person opens it. */
function EvalPeek({ finding }: { finding: CodingFinding }) {
  const { data, error, isError, refetch } = useCodingDraft(finding.id, 'eval');
  // The task for the agent, and the check at the end. The others only set the stage.
  const files = data ? [data.files[0], ...data.files.slice(1).slice(-1)] : [];
  const now = new Date();
  return (
    <Card label={`The eval of ${findingTitle(finding)}`} className="!px-5 !pb-5 !pt-4">
      <h2 className="m-0 text-base font-semibold leading-[1.35] [overflow-wrap:anywhere]">
        {findingTitle(finding)}
      </h2>
      <Stats
        items={[
          ['Came back in', plural(finding.session_count, 'session')],
          ['Project', fullName(finding.repository)],
          ['Last seen', ageText(finding.last_seen_at, now)],
        ]}
      />
      <Label as="h3" className="mt-5">
        What Continua writes
      </Label>
      {data ? (
        <>
          {files.map(({ path, text }) => {
            const lines = text.split('\n');
            return (
              <div key={path} className="mt-2 overflow-hidden rounded-[8px] border border-line">
                <div className="border-b border-line bg-soft px-3 py-1.5 font-mono text-[11px] text-fg-2">
                  {path}
                </div>
                <pre className="m-0 whitespace-pre-wrap bg-code px-3 py-2.5 font-mono text-xs leading-[1.65] text-fg-2 [overflow-wrap:anywhere]">
                  {lines.slice(0, LINES).join('\n')}
                </pre>
                {lines.length > LINES ? (
                  <p className="m-0 border-t border-line px-3 py-1.5 text-xs text-fg-3">
                    {plural(lines.length - LINES, 'more line')} in the draft
                  </p>
                ) : null}
              </div>
            );
          })}
          {data.files.length > files.length ? (
            <p className="m-0 mt-2 text-xs text-fg-3">
              And{' '}
              {data.files
                .slice(1, -1)
                .map(({ path }) => path)
                .join(', ')}
            </p>
          ) : null}
        </>
      ) : isError ? (
        <div className="mt-2">
          <LoadError
            title="Could not write the eval."
            error={error}
            onRetry={() => void refetch()}
          />
        </div>
      ) : (
        <Waiting className="mt-2 h-[300px] !border-0 !bg-soft" />
      )}
      <div className="mt-4 flex flex-wrap items-center gap-2">
        <Link to={draftPath(finding.id, 'eval')} className={MAIN_ACTION}>
          Open the draft
        </Link>
        <Link to={findingPath(finding.id)} className={SECOND_ACTION}>
          Show the proof
        </Link>
      </div>
    </Card>
  );
}

const sessionsOf = ({ seen }: CodingSkillAdvice) => ({
  opened: seen.reduce((sum, one) => sum + one.opened_sessions, 0),
  all: seen.reduce((sum, one) => sum + one.sessions, 0),
});

/** Those that agents open often, because a wrong one costs there most. */
function SkillsToTest({ skills }: { skills: readonly CodingSkillAdvice[] }) {
  if (skills.length === 0) return null;
  return (
    <Card labelledBy="skills-to-test">
      <CardHead id="skills-to-test" title="Skills worth a test" />
      <ul className="m-0 list-none p-0">
        {skills.map((skill) => {
          const { name } = skill;
          const { all, opened } = sessionsOf(skill);
          return (
            <li
              key={name}
              className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line py-2 first:border-t-0"
            >
              <span className="min-w-0 flex-[1_1_240px]">
                <Link
                  to={skillPath(name)}
                  className="font-mono text-xs font-medium hover:underline max-md:inline-block max-md:py-1"
                >
                  {name}
                </Link>
                <span className="block text-xs text-fg-3">
                  Opened in {opened} of {plural(all, 'session')}, and nobody knows if it helps
                </span>
              </span>
              <Link to={skillPath(name)} className={SECOND_ACTION}>
                How to test it
              </Link>
            </li>
          );
        })}
      </ul>
    </Card>
  );
}

function SkillsTested() {
  const { all, isReady } = useSkillTests();
  const words = all.flatMap(({ results }) => chipOfNow(results)?.text ?? []);
  const counts = [...new Set(words)].map((word) => ({
    word,
    count: words.filter((other) => other === word).length,
  }));
  return (
    <NumberCard
      name="Skills tested"
      value={isReady ? `${words.length}` : '–'}
      note={
        counts.length > 0
          ? counts.map(({ count, word }) => `${count} ${word.toLowerCase()}`).join(', ')
          : 'your agent writes a test, you start it'
      }
    >
      {counts.length > 0 ? (
        <PartsBar
          colors={counts.map(({ word }) => PART_COLORS[word] ?? 'var(--bar)')}
          parts={counts.map(({ count }) => count)}
        />
      ) : null}
    </NumberCard>
  );
}

const PART_COLORS: Record<string, string> = {
  Helps: 'var(--ok)',
  Hurts: 'var(--err)',
  'Not needed': 'var(--warn)',
};

const STEPS: ReadonlyArray<{ Icon: LucideIcon; title: string; text: string }> = [
  {
    Icon: FileText,
    title: 'Your agent writes it',
    text: 'About 8 tasks in your project, each with a check of the result. Continua proves that the checks work.',
  },
  {
    Icon: Play,
    title: 'You start it',
    text: 'In a terminal. For 8 tasks it usually takes 8 to 24 short runs in copies of your project, and it stops at the first clear answer.',
  },
  {
    Icon: Scale,
    title: 'Keep it or not',
    text: 'The test says keep it, try to work without it, or not sure yet. For each model on its own. Few runs see only a large difference.',
  },
];

function Steps() {
  return (
    <Card labelledBy="how">
      <CardHead id="how" title="How a test of a skill works" />
      <ol className="m-0 grid list-none gap-3 p-0 pb-1 md:grid-cols-3">
        {STEPS.map(({ Icon, text, title }, index) => (
          <li key={title} className="relative rounded-[8px] border border-line bg-raised p-3">
            <span className="flex items-center gap-2">
              <Icon aria-hidden="true" className="h-4 w-4 text-accent" />
              <span className="font-medium">{title}</span>
            </span>
            <p className="m-0 mt-1.5 text-xs leading-[1.5] text-fg-3">{text}</p>
            {index < STEPS.length - 1 ? (
              <span
                aria-hidden="true"
                className="absolute -right-[19px] top-1/2 z-[1] -translate-y-1/2 rounded-full border border-line bg-panel p-[3px] text-fg-3 max-md:hidden"
              >
                <ArrowRight className="h-3 w-3" />
              </span>
            ) : null}
          </li>
        ))}
      </ol>
    </Card>
  );
}
