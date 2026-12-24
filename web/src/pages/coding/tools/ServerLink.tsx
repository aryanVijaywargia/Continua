import { Link } from 'react-router-dom';
import { serverName, serverPath } from '../words';

export const ServerLink = ({ name }: { name: string }) => (
  <Link
    to={serverPath(name)}
    className="font-mono text-[12.5px] underline decoration-fg-3 underline-offset-[4px] hover:decoration-fg max-md:-my-1 max-md:inline-block max-md:py-1"
  >
    {serverName(name)}
  </Link>
);
