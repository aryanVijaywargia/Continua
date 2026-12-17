import { useSearchParams } from 'react-router-dom';
import type { AIQuestionScope } from '../../components/ai/aiScope';
import { parseTracesParams } from '../../utils/tracesSearchParams';

/** The scope of the next question, from the same URL keys as the trace list. */
export function useQuestionScope() {
  const [searchParams, setSearchParams] = useSearchParams();
  const { range, status, engine_only } = parseTracesParams(searchParams);
  const scope: AIQuestionScope = { range, status, engine_only };
  const setScope = (key: keyof AIQuestionScope, value: string) =>
    setSearchParams(
      (current) => {
        const next = new URLSearchParams(current);
        if (value) {
          next.set(key, value);
        } else {
          next.delete(key);
        }
        return next;
      },
      { replace: true }
    );
  return { scope, setScope };
}
