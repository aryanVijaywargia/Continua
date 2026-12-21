import { useQuery } from '@tanstack/react-query';
import { useState } from 'react';
import { fetchPlanModels } from '../../api/client';
import { queryErrorMessage } from '../traceDetail/queryError';

const MODELS_ID = 'ai-plan-models';

/**
 * The models of the plan. The server asks OpenAI for them only after the user wants to choose
 * one: input goes on the model fields.
 */
export function usePlanModels(enabled: boolean) {
  const [wanted, setWanted] = useState(false);
  const { data, error, isFetching } = useQuery({
    queryKey: ['ai-plan-models'],
    queryFn: () => fetchPlanModels('chatgpt'),
    enabled: enabled && wanted,
    retry: false,
    staleTime: Infinity,
  });
  if (!enabled) {
    return { input: {}, note: undefined, options: null };
  }
  let note = 'Select the field to see the models of your plan.';
  if (error) {
    note = `The models of your plan did not load: ${queryErrorMessage(error)}`;
  } else if (data) {
    note = `Models of your plan: ${data.models.map(({ id }) => id).join(', ')}`;
  } else if (isFetching) {
    note = 'Loading the models of your plan…';
  }
  return {
    input: { list: MODELS_ID, onFocus: () => setWanted(true) },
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
