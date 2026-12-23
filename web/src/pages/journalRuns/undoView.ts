import type { UndoPlan, UndoPlanItem } from '../../api/client';
import { ENGINE_RUNS_POLL_MS } from '../engineRuns/engineRunsView';

/** A plan that waits for the user can do so for days, so it polls less often. */
const BLOCKED_POLL_MS = 15_000;

/** The server name of the steps and tools of an SDK program. */
const SDK_SERVER = 'sdk';

/** "github/create_issue" for the step that the item undoes, or the name of an SDK step. */
export function undoItemName(item: UndoPlanItem): string {
  if (item.step_name) {
    return item.step_name;
  }
  return item.server ? `${item.server}/${item.tool ?? ''}` : (item.tool ?? 'step');
}

/** "github/close_issue": the call that undoes the step, or null when there is none. */
export function undoCallName(item: UndoPlanItem): string | null {
  const spec = item.undo_spec;
  return spec?.args ? `${spec.server}/${spec.tool}` : null;
}

/** True for an item that the plan waits for, now or later. */
export function isOpenUndoItem(item: UndoPlanItem): boolean {
  return Boolean(item.blocks_plan) || item.state === 'queued' || item.state === 'running';
}

/** The item that the plan is at: the first one that waits for its call or for the user. */
export function currentUndoItem(plan: UndoPlan): UndoPlanItem | undefined {
  return plan.items.find(isOpenUndoItem);
}

/** How often to read the plan again, or false when it has ended. */
export function undoPollMs(plan: UndoPlan): number | false {
  const current = currentUndoItem(plan);
  if (!current) {
    return false;
  }
  return current.blocks_plan ? BLOCKED_POLL_MS : ENGINE_RUNS_POLL_MS;
}

/** True for a call that only the program of the run can make. */
export function isSdkUndo(item: UndoPlanItem): boolean {
  return item.undo_spec?.server === SDK_SERVER;
}
