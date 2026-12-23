import { Link } from 'react-router-dom';
import type { CodingExtension } from '../../../api/coding';
import { Card, Chip, HERO, Label, PlannedAction, SECOND_ACTION } from '../kit';
import { periodTitle, useCodingView, type Period } from '../view';
import { PATHS } from '../words';
import { PICKED_CARD } from './ExtensionsTable';
import { NotTested } from './NotTested';
import { SkillFacts } from './SkillFacts';
import { UsedBy } from './UsedBy';
import { lastUseText, usedInText, verdictOf } from './verdict';

/** All that the sessions say about one skill, beside the list or on a page of its own. */
export function SkillCard({
  ever,
  isPage,
  period,
  skill,
}: {
  ever?: CodingExtension;
  isPage: boolean;
  period: Period;
  skill: CodingExtension;
}) {
  const { advanced } = useCodingView();
  const verdict = verdictOf(skill, period, ever);
  const Title = isPage ? 'h1' : 'h2';
  const heading = isPage ? 'h2' : 'h3';
  const facts = [
    ['Used in', usedInText(skill)],
    ['Times used', skill.uses.toLocaleString('en-US')],
    ['Last use', lastUseText(skill)],
  ];
  return (
    <Card label={`The skill ${skill.name}`} className={PICKED_CARD}>
      <div className="md:px-1 md:py-1">
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
          <Title className={`${HERO} font-mono !text-base`}>{skill.name}</Title>
          <Chip tone={verdict.tone}>{verdict.text}</Chip>
        </div>
        <p className="m-0 mt-1 text-xs text-fg-3">Numbers: {periodTitle(period)}</p>
        <dl className="m-0 mt-3">
          {facts.map(([label, value]) => (
            <div key={label} className="flex gap-3 border-t border-line py-1.5 first:border-t-0">
              <dt className="flex-1 text-fg-3">{label}</dt>
              <dd className="m-0">{value}</dd>
            </div>
          ))}
        </dl>

        <SkillFacts heading={heading} name={skill.name} />
        <UsedBy heading={heading} usedBy={skill.used_by} />
        {advanced && skill.used_by.length > 0 ? (
          <Link
            to={`${PATHS.sessions}?q=${encodeURIComponent(skill.name)}`}
            className={`mt-3 ${SECOND_ACTION}`}
          >
            Find the sessions that name it
          </Link>
        ) : null}

        <div className="mt-5 flex flex-wrap items-center gap-x-2.5 text-xs text-fg-3">
          <Label as={heading}>Does it help, on each model?</Label>
          <NotTested />
        </div>
        <p className="m-0 mb-3 mt-1 text-fg-2">
          That an agent uses a skill does not show that it helps. Continua will repeat a task of
          this project with the skill and without it, on each model.
        </p>
        <PlannedAction>Test this skill</PlannedAction>
      </div>
    </Card>
  );
}
