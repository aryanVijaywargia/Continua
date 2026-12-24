import { Link } from 'react-router-dom';
import { MAIN_ACTION } from '../kit';
import { Block, Item } from '../simple';
import { LIST, plural } from '../words';
import { oneSetupPath, useOpenProjects } from './store';

/** The suggestion that leads to the page, while there is a project with different rules. */
export function OneSetupSuggestion() {
  const open = useOpenProjects();
  if (open.length === 0) return null;
  return (
    <Block title="You use two agents in the same project">
      <Item
        mark="repair"
        title={`Claude Code and Codex follow different rules in ${plural(open.length, 'project')}`}
        why={`${LIST.format(open.map(({ name }) => name))}. A rule that you give to one agent never reaches the other one. You can keep them in one file for both.`}
        action={
          <Link to={oneSetupPath(open[0].id)} className={MAIN_ACTION}>
            See the differences
          </Link>
        }
      />
    </Block>
  );
}
