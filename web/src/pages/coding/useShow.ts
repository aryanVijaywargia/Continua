import { useSearchParams } from 'react-router-dom';
import type { PageShow } from './words';

/** Their lists of what to do are on the page of the suggestions now. An old link can still name them. */
export function useWasToDo(): boolean {
  const [params] = useSearchParams();
  return params.get('show') === 'to-do';
}

/** The list of the page that is open, from the address. */
export function useShow(): PageShow | undefined {
  const [params] = useSearchParams();
  const show = params.get('show');
  return show === 'all' || show === 'time' ? show : undefined;
}
