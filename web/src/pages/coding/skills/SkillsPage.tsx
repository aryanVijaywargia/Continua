import { useState } from 'react';
import { ChevronRight } from 'lucide-react';
import { Link, useParams } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { NumberCard, NumberCards, PartsBar, TrendLine } from '../charts/NumberCard';
import { RankedBars } from '../charts/RankedBars';
import { StackedChart } from '../charts/StackedChart';
import { REST } from '../home/chartData';
import { useModelColor } from '../home/useHomeChart';
import {
  BackLink,
  Card,
  CardHead,
  InBar,
  LoadError,
  PAGE,
  PICKED_CARD,
  PageTitle,
  SECOND_ACTION,
  STACK,
  Waiting,
} from '../kit';
import { NotHere } from '../NotHere';
import { SERIES } from '../projectLook';
import { useCodingExtensions } from '../queries';
import { periodTitle, useCodingView, type Period } from '../view';
import { modelName, PATHS, plural, shortAge, skillPath, whenInSentence } from '../words';
import { UseList } from './UseList';
import { SkillFacts } from './SkillFacts';
import { SkillModels } from './SkillModels';
import { SkillPeek } from './SkillPeek';
import { SkillToDo } from './SkillToDo';
import { chipOfAll, chipOfNow, useSkillTests } from './testWords';
import { useEver } from './useEver';
import { allUsesIn, slotsOf, usesIn } from './uses';

const TWO_COLUMNS = '(min-width: 1800px)';
const NOT_IN: Record<Exclude<Period, 'all'>, string> = {
  today: ' today',
  '7d': ' in the last 7 days',
  '30d': ' in the last 30 days',
};
const NOT_HERE =
  'No session that you are looking at names this skill. Choose a longer period at the top, or more projects.';

/** Which skills the agents open, what to do about them, and all about the picked one. */
export function SkillsPage() {
  const { name } = useParams();
  useDocumentTitle(name ?? 'Skills');
  const isWide = useMediaQuery(TWO_COLUMNS);
  const { period, query } = useCodingView();
  const skillsQuery = useCodingExtensions(query);
  const { everOf, isPending } = useEver();
  const { isReady, of } = useSkillTests();
  const skills = skillsQuery.data?.extensions.filter(({ kind }) => kind === 'skill');
  const isPage = !isWide && name !== undefined;

  if (!skills) {
    return (
      <div className={`${PAGE} ${STACK}`}>
        <PageTitle>Skills</PageTitle>
        {skillsQuery.isError ? (
          <LoadError
            title="Could not load the skills."
            error={skillsQuery.error}
            onRetry={() => void skillsQuery.refetch()}
          />
        ) : (
          <Waiting className="h-[620px]" />
        )}
      </div>
    );
  }
  const used = skills.filter(({ uses }) => uses > 0);
  const unused = skills.filter(({ uses }) => uses === 0);
  const tested = used.filter((skill) => chipOfNow(of(skill.name).results)).length;
  const slots = slotsOf(used, period, query.from);
  const order = used.map((skill) => skill.name);
  const colorOf = (skill: string) => {
    const place = order.indexOf(skill);
    return place === -1 || place >= SERIES ? REST : `var(--series-${place + 1})`;
  };
  const here = name ? skills.find((skill) => skill.name === name) : used[0];
  const picked = here ?? (name ? everOf({ kind: 'skill', name }) : undefined);
  const peek = picked ? (
    <SkillPeek
      key={picked.name}
      color={colorOf(picked.name)}
      ever={everOf(picked)}
      isAllTime={!here}
      isPage={isPage}
      skill={picked}
      slots={slots}
    />
  ) : null;

  // A link can name a skill that no session names.
  const aside = !isWide ? null : peek ? (
    <div className={`rounded-[10px] ${PICKED_CARD}`}>{peek}</div>
  ) : name && !isPending ? (
    <Card label={`The skill ${name}`} className="!px-5 !py-4">
      <h2 className="m-0 truncate font-mono text-base font-semibold">{name}</h2>
      <p className="m-0 mt-1.5 text-fg-2">{NOT_HERE}</p>
      <SkillFacts key={name} heading="h3" name={name} />
    </Card>
  ) : null;

  if (isPage) {
    if (!peek && !isPending) {
      return (
        <NotHere
          title={name}
          linkLabel="All skills"
          linkTo={PATHS.skills}
          more={<SkillFacts key={name} heading="h2" name={name} />}
        >
          {NOT_HERE}
        </NotHere>
      );
    }
    return (
      <div className={`${PAGE} ${STACK}`}>
        <InBar>
          <BackLink to={PATHS.skills}>All skills</BackLink>
        </InBar>
        {peek ?? <Waiting className="h-[380px]" />}
      </div>
    );
  }
  const toDo = <SkillToDo picked={isWide ? picked?.name : undefined} replace={isWide} />;
  return (
    <div className={`${PAGE} ${STACK}`}>
      <PageTitle>Skills</PageTitle>
      {skills.length === 0 ? (
        <>
          <Card className="!py-6 text-fg-2">
            The sessions that you are looking at name no skills. Choose a longer period at the top,
            or more projects.
          </Card>
          {toDo}
          {name ? aside : null}
        </>
      ) : (
        <>
          <Numbers skills={skills} step={slots.step} trend={allUsesIn(used, slots)} />
          {toDo}
          {used.length > 0 ? (
            <Card labelledBy="uses">
              <CardHead
                id="uses"
                title="How often your skills were opened"
                note={`per ${slots.step}`}
              />
              <div className="flex flex-1 flex-col gap-x-7 gap-y-4 min-[1920px]:grid min-[1920px]:grid-cols-[minmax(0,1fr)_260px]">
                <StackedChart
                  label="Uses of skills over time"
                  least={1}
                  series={[
                    ...used.slice(0, SERIES).map((skill) => ({
                      id: skill.name,
                      name: skill.name,
                      color: colorOf(skill.name),
                      values: usesIn(skill, slots),
                    })),
                    {
                      id: 'others',
                      name: 'Others',
                      color: REST,
                      values: allUsesIn(used.slice(SERIES), slots),
                    },
                  ]}
                  slots={slots.slots}
                  write={(value) => value.toLocaleString('en-US')}
                />
                <div className="hidden min-[1920px]:block">
                  <RankedBars
                    parts={used.slice(0, 7).map((skill) => ({
                      id: skill.name,
                      name: skill.name,
                      color: colorOf(skill.name),
                      value: skill.uses,
                    }))}
                    toOf={skillPath}
                    total={sum(used.map(({ uses }) => uses))}
                    write={(value) => value.toLocaleString('en-US')}
                  />
                </div>
              </div>
            </Card>
          ) : null}
          <div className="grid items-start gap-3 min-[1800px]:grid-cols-[minmax(0,1.75fr)_minmax(320px,1fr)]">
            <div className={STACK}>
              <Card labelledBy="in-use" className="!pb-1.5">
                <CardHead id="in-use" title="In use" note={periodTitle(period)}>
                  {isReady ? (
                    <span className="text-xs text-fg-3">
                      {tested > 0
                        ? `${tested} of ${used.length} tested`
                        : 'None of them is tested yet, so Continua does not say which ones help'}
                    </span>
                  ) : null}
                </CardHead>
                {used.length === 0 ? (
                  <p className="m-0 pb-2 text-fg-2">No skill was opened in this time.</p>
                ) : (
                  <UseList
                    beside={isWide}
                    extensions={used}
                    label="Skills in use"
                    nameTitle="Skill"
                    usesTitle="Opened"
                    toOf={skillPath}
                    colorOf={colorOf}
                    picked={isWide ? picked?.name : undefined}
                    replace={isWide}
                    slots={slots}
                    tagOf={({ name: skill }) => chipOfAll(of(skill).results)}
                  />
                )}
              </Card>
              <SkillModels skills={used} replace={isWide} />
              {unused.length > 0 ? (
                <Unused everOf={everOf} period={period} skills={unused} replace={isWide} />
              ) : null}
            </div>
            {aside}
          </div>
        </>
      )}
    </div>
  );
}

const sum = (values: readonly number[]) => values.reduce((all, value) => all + value, 0);

function Numbers({
  skills,
  step,
  trend,
}: {
  skills: readonly CodingExtension[];
  step: string;
  trend: readonly number[];
}) {
  const modelColor = useModelColor();
  const used = skills.filter(({ uses }) => uses > 0);
  const uses = sum(used.map((skill) => skill.uses));
  const byModel = new Map<string, number>();
  for (const { model = '', uses: own } of used.flatMap(({ used_by }) => used_by)) {
    byModel.set(model, (byModel.get(model) ?? 0) + own);
  }
  const models = [...byModel].sort((a, b) => b[1] - a[1]);
  return (
    <NumberCards label="Your skills in numbers">
      <NumberCard
        name="Skills in use"
        value={`${used.length} of ${skills.length}`}
        note={`${skills.length - used.length} were there, and nobody opened them`}
      >
        <PartsBar
          colors={['var(--series-1)', 'var(--bar)']}
          parts={[used.length, skills.length - used.length]}
        />
      </NumberCard>
      <NumberCard
        name="Times opened"
        value={uses.toLocaleString('en-US')}
        note={`${(uses / Math.max(1, trend.length)).toFixed(1)} per ${step}`}
      >
        <TrendLine color="var(--series-1)" values={trend} />
      </NumberCard>
      <NumberCard
        name="Opened most by"
        value={models[0] ? modelName(models[0][0]) : 'None'}
        note={
          models[0]
            ? `${Math.round((100 * models[0][1]) / uses)}% of the times, ${plural(models.length, 'model')} in all`
            : undefined
        }
      >
        <PartsBar
          colors={models.map(([model]) => modelColor(model))}
          parts={models.map(([, own]) => own)}
        />
      </NumberCard>
      <NumberCard
        name="Opened most"
        value={used[0]?.name ?? 'None'}
        note={
          used[0]
            ? `${Math.round((100 * used[0].uses) / uses)}% of the times`
            : 'no skill was opened'
        }
      />
    </NumberCards>
  );
}

/** What nobody opened, in one line until the person asks. */
function Unused({
  everOf,
  period,
  replace,
  skills,
}: {
  everOf: (skill: CodingExtension) => CodingExtension | undefined;
  period: Period;
  replace: boolean;
  skills: readonly CodingExtension[];
}) {
  const now = new Date();
  const [isOpen, setIsOpen] = useState(false);
  return (
    <Card label="Not opened" className="!py-2">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <button
          type="button"
          aria-expanded={isOpen}
          onClick={() => setIsOpen(!isOpen)}
          className="-ml-1.5 flex min-h-9 min-w-0 flex-1 items-center gap-2 rounded-[6px] px-1.5 text-left hover:bg-hover"
        >
          <ChevronRight
            aria-hidden="true"
            className={`h-3.5 w-3.5 shrink-0 text-fg-3 transition-transform ${isOpen ? 'rotate-90' : ''}`}
          />
          <span className="font-medium">
            {plural(skills.length, 'skill')} nobody opened
            {period === 'all' ? '' : NOT_IN[period]}
          </span>
          <span className="truncate text-xs text-fg-3 max-md:hidden">
            {isOpen
              ? 'Their names still take room in each session'
              : skills
                  .slice(0, 6)
                  .map(({ name }) => name)
                  .join(', ')}
          </span>
        </button>
        <Link to={PATHS.cleanUp} className={SECOND_ACTION}>
          Clean up
        </Link>
      </div>
      {isOpen ? (
        <ul className="m-0 grid list-none grid-cols-[repeat(auto-fill,minmax(210px,1fr))] gap-x-4 border-t border-line p-0 pb-1.5 pt-1.5">
          {skills.map((skill) => {
            const { listed_sessions, name } = skill;
            const before = everOf(skill)?.last_used_at;
            return (
              <li key={name} className="min-w-0">
                <Link
                  to={skillPath(name)}
                  replace={replace}
                  className="-mx-1.5 flex min-h-[30px] items-center justify-between gap-2 rounded-[6px] px-1.5 hover:bg-hover"
                >
                  <span className="truncate font-mono text-xs">{name}</span>
                  <span
                    className="shrink-0 text-xs text-fg-3"
                    title={
                      before
                        ? `Last opened ${whenInSentence(before)}`
                        : `It was there in ${plural(listed_sessions, 'session')}, and nobody opened it`
                    }
                  >
                    {before ? `${shortAge(before, now)} ago` : `0 of ${listed_sessions}`}
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      ) : null}
    </Card>
  );
}
