import { useCallback, useEffect } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import {
  parseSpanParam,
  serializeSpanParam,
} from '../utils/traceDetailSearchParams';

export function useTraceDetailSearchParams() {
  const [searchParams, setSearchParams] = useSearchParams();
  // Span changes replace the history entry; carry its state (the Back
  // destination) along, or the back link falls back to /traces.
  const { state } = useLocation();
  const rawSpanParam = searchParams.get('span');
  const spanParam = parseSpanParam(searchParams);

  useEffect(() => {
    if (rawSpanParam !== '') {
      return;
    }

    setSearchParams(serializeSpanParam(searchParams, null), { replace: true, state });
  }, [rawSpanParam, searchParams, setSearchParams, state]);

  const setSpanParam = useCallback(
    (spanId: string | null) => {
      setSearchParams(serializeSpanParam(searchParams, spanId), { replace: true, state });
    },
    [searchParams, setSearchParams, state]
  );

  return {
    spanParam,
    setSpanParam,
  };
}
