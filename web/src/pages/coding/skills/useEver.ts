import type { CodingExtension } from '../../../api/coding';
import { useCodingExtensions } from '../queries';
import { useAllTime } from '../view';

/** Finds the counts of a skill or a server over all the time that Continua knows. */
export function useEver() {
  const { data, isPending } = useCodingExtensions(useAllTime());
  return {
    everOf: ({ kind, name }: Pick<CodingExtension, 'kind' | 'name'>) =>
      data?.extensions.find((one) => one.kind === kind && one.name === name),
    isPending,
  };
}
