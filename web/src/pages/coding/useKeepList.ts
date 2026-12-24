import { useSearchParams } from 'react-router-dom';

/** What the person chose in the table, in the address. */
const CHOICES = ['q', 'from', 'sort', 'kind'];

/** Takes the choices along to one of the rows and back. */
export function useKeepList(): (to: string) => string {
  const [params] = useSearchParams();
  return (to) => {
    const [path, search] = to.split('?');
    const next = new URLSearchParams(search);
    for (const name of CHOICES) {
      const value = params.get(name);
      if (value) next.set(name, value);
    }
    return next.size > 0 ? `${path}?${next}` : path;
  };
}
