import { Link } from 'react-router-dom';
import type { CodingSharedSetup } from '../../../api/coding';
import { MAIN_ACTION, SECOND_ACTION } from '../kit';
import { fullName } from '../projectLook';
import { LIST, oneSetupPath, plural } from '../words';

/** The projects whose agents have different rules or skills. Each one has a page where the person shares them. */
export function SetupsBody({ setups }: { setups: readonly CodingSharedSetup[] }) {
  return (
    <ul className="m-0 mt-3 list-none divide-y divide-line p-0">
      {setups.map((setup) => {
        const name = fullName(setup.repository);
        return (
          <li
            key={setup.repository.id}
            className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 py-2.5"
          >
            <span className="min-w-0 flex-[1_1_200px] leading-[1.45] [overflow-wrap:anywhere]">
              <span className="block font-medium">{name}</span>
              <span className="block text-xs text-fg-3">{whatOf(setup)}</span>
            </span>
            <Link
              to={oneSetupPath(setup.repository.id)}
              className={setups.length === 1 ? MAIN_ACTION : SECOND_ACTION}
            >
              See the differences
              {setups.length > 1 ? <span className="sr-only"> in {name}</span> : null}
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

function whatOf({ has_open_rules, open_skills, state }: CodingSharedSetup): string {
  const rules = state === 'gone' ? 'The shared rules are gone' : 'Different rules';
  const skills = `${plural(open_skills, 'skill')} not shared`;
  return LIST.format([...(has_open_rules ? [rules] : []), ...(open_skills > 0 ? [skills] : [])]);
}
