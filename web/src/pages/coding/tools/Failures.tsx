import { Link } from 'react-router-dom';
import { Sentence, TEXT_LINK } from '../kit';
import { proofPath } from '../words';
import { failureText, isOwn, type Server } from './serverWords';

/** How a server fails, for each project, with the proof. */
export const Failures = ({ server }: { server: Server }) => (
  <>
    {server.claims.map((claim) => (
      <span key={claim.id} className="block">
        <Sentence>{failureText(claim)}</Sentence>{' '}
        {claim.proof[0] ? (
          <Link to={proofPath(claim.proof[0])} className={TEXT_LINK}>
            Show the proof
          </Link>
        ) : null}
      </span>
    ))}
    {isOwn(server) ? null : (
      <span className="block">
        Your account or an app manages it, so a repair in your setup may not last.
      </span>
    )}
  </>
);
