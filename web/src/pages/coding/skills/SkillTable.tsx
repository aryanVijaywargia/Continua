import { Link } from 'react-router-dom';
import type { CodingSkillAdvice } from '../../../api/coding';
import { CutName } from '../kit';
import { Agents, NAME_LINK, Nothing, State, UsedIn } from '../listCells';
import { ListTable, type Column, type Filter } from '../ListTable';
import { entryOf, type ToDo } from '../suggestions/toDo';
import { useKeepList } from '../useKeepList';
import { agentsText, ageText, countText, skillPath, toDoPath } from '../words';
import { isCommand, sessionsOf, stateOf } from './skillWords';
import { useSkillTests } from './testWords';

const FILTERS: ReadonlyArray<Filter<CodingSkillAdvice>> = [
  { id: 'yours', name: 'Yours', has: ({ origin }) => origin?.kind === 'user' },
  { id: 'project', name: 'In a project', has: ({ origin }) => origin?.kind === 'project' },
  { id: 'plugin', name: 'From a plugin', has: ({ origin }) => origin?.kind === 'plugin' },
  { id: 'other', name: 'Not known', has: ({ origin }) => origin === undefined },
];

function sourceOf({ origin }: CodingSkillAdvice): string | undefined {
  if (!origin) return undefined;
  if (origin.kind === 'user') return 'Yours';
  if (origin.kind === 'plugin') return origin.plugin ?? 'Plugin';
  return origin.repository?.name ?? 'Several projects';
}

const lastOf = ({ seen }: CodingSkillAdvice) =>
  seen
    .flatMap(({ last_opened_at }) => last_opened_at ?? [])
    .sort()
    .at(-1);

/** All skills, with where each one comes from, what it costs and what is so for it. */
export function SkillTable({
  entries,
  picked,
  skills,
}: {
  entries: readonly ToDo[];
  picked?: string;
  skills: readonly CodingSkillAdvice[];
}) {
  const { of } = useSkillTests();
  const keep = useKeepList();
  const now = new Date();
  const pathOf = ({ name }: CodingSkillAdvice) => keep(skillPath(name, 'all'));
  const columns: Array<Column<CodingSkillAdvice>> = [
    {
      id: 'name',
      title: 'Skill',
      share: 28,
      by: ({ name }) => name,
      cell: (skill) => (
        <span className="flex items-baseline gap-2">
          <Link to={pathOf(skill)} aria-label={skill.name} title={skill.name} className={NAME_LINK}>
            <CutName>{skill.name}</CutName>
          </Link>
          {isCommand(skill) ? (
            <span className="shrink-0 text-[11px] text-fg-3">command</span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'source',
      title: 'From',
      share: 12,
      isExtra: true,
      by: sourceOf,
      cell: (skill) => (
        <span title={sourceOf(skill)} className="text-fg-2">
          {sourceOf(skill) ?? <Nothing />}
        </span>
      ),
    },
    {
      id: 'agents',
      title: 'Agents',
      isWhole: true,
      isExtra: true,
      by: ({ seen }) => agentsText(seen.map(({ agent }) => agent)) || undefined,
      cell: ({ seen }) => <Agents agents={seen.map(({ agent }) => agent)} />,
    },
    {
      id: 'used',
      title: 'Used in',
      isNumber: true,
      by: (skill) => sessionsOf(skill).opened,
      cell: (skill) => {
        const { all, opened } = sessionsOf(skill);
        return <UsedIn had={all} used={opened} />;
      },
    },
    {
      id: 'last',
      title: 'Last use',
      isNumber: true,
      isExtra: true,
      by: lastOf,
      cell: (skill) => {
        const last = lastOf(skill);
        return last ? <span className="text-fg-2">{ageText(last, now)}</span> : <Nothing />;
      },
    },
    {
      id: 'cost',
      title: 'Tokens',
      isNumber: true,
      isExtra: true,
      by: ({ start_tokens }) => start_tokens,
      cell: ({ start_tokens }) =>
        start_tokens === undefined ? (
          <Nothing />
        ) : (
          <span title="About so many tokens at the start of each session">
            {countText(start_tokens)}
          </span>
        ),
    },
    {
      id: 'state',
      title: 'State',
      share: 19,
      // What asks for something is first.
      by: (skill) => {
        const mark = entryOf(entries, 'skills', skill.name)?.mark;
        const text = stateOf(skill, of(skill.name).results);
        return `${mark === 'repair' ? 0 : mark === 'decide' ? 1 : mark ? 2 : 3} ${text}`;
      },
      cell: (skill) => {
        const entry = entryOf(entries, 'skills', skill.name);
        return (
          <State mark={entry?.mark} name={skill.name} to={entry && toDoPath('skills', entry.id)}>
            {stateOf(skill, of(skill.name).results)}
          </State>
        );
      },
    },
  ];
  return (
    <ListTable
      columns={columns}
      filters={FILTERS}
      isNarrow={picked !== undefined}
      keyOf={({ name }) => name}
      label="All skills"
      nameOf={({ name }) => name}
      picked={picked}
      rows={skills}
      sort="-used"
      toOf={pathOf}
      what="skill"
    />
  );
}
