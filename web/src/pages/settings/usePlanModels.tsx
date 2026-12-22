import { useQuery } from '@tanstack/react-query';
import { fetchPlanModels } from '../../api/client';
import { queryErrorMessage } from '../traceDetail/queryError';

const MODELS_ID = 'ai-plan-models';

/** The list is of one account: a sign-in and a sign-out reset it. */
export const PLAN_MODELS_KEY = [MODELS_ID];

/**
 * The models of the plan. The server asks OpenAI for them only after the user wants to choose
 * one: input goes on the model fields. After an error, the next focus asks again.
 */
export function usePlanModels(enabled: boolean) {
  const { data, error, isFetching, refetch } = useQuery({
    queryKey: PLAN_MODELS_KEY,
    queryFn: () => fetchPlanModels('chatgpt'),
    enabled: false,
    retry: false,
  });
  if (!enabled) {
    return { input: {}, note: undefined, options: null };
  }
  let note = 'Select the field to see the models of your plan.';
  if (isFetching) {
    note = 'Loading the models of your plan…';
  } else if (error) {
    note = `The models of your plan did not load: ${queryErrorMessage(error)}`;
  } else if (data) {
    note = `Models of your plan: ${data.models.map(({ id }) => id).join(', ')}`;
  }
  return {
    input: {
      list: MODELS_ID,
      onFocus: () => {
        if (!data && !isFetching) {
          void refetch();
        }
      },
    },
    note,
    options: (
      <datalist id={MODELS_ID}>
        {data?.models.map(({ id, name }) => (
          <option key={id} value={id}>
            {name}
          </option>
        ))}
      </datalist>
    ),
  };
}
