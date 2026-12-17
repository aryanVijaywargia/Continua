import type { Token, Tokens } from 'marked';
import { Fragment, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import type { AIEntity } from '../../api/client';
import { ErrorBoundary } from '../ui/ErrorBoundary';
import { EvidenceChip, type OpenRecord } from './EvidenceChip';
import { parseMarkdown, withoutMarks } from './markdown';

/** The shortest time between two parses of an answer that grows, in milliseconds. */
const PARSE_INTERVAL_MS = 300;

interface AIAnswerProps {
  evidence: ReadonlyMap<string, AIEntity>;
  openRecord?: OpenRecord;
  text: string;
}

/**
 * The Markdown that a model wrote, as React elements. The text can hold what a
 * recorded payload told the model to write, so HTML stays text, an image is not
 * loaded, and a link shows its address and opens nothing. Only a citation that
 * the run has evidence for becomes a chip.
 */
export function AIAnswer(props: AIAnswerProps) {
  const text = useThrottled(props.text, PARSE_INTERVAL_MS);
  return (
    <div className="flex min-w-0 flex-col gap-2 text-[13px] leading-[1.55] text-fg [overflow-wrap:anywhere]">
      <ErrorBoundary
        fallback={<p className="m-0 whitespace-pre-wrap">{withoutMarks(text)}</p>}
      >
        <Markdown {...props} text={text} />
      </ErrorBoundary>
    </div>
  );
}

/** The value, at most once per interval. The last value always arrives. */
function useThrottled<T>(value: T, intervalMs: number): T {
  const [shown, setShown] = useState(value);
  const shownAt = useRef(0);
  useEffect(() => {
    const wait = Math.max(0, shownAt.current + intervalMs - Date.now());
    const timer = window.setTimeout(() => {
      shownAt.current = Date.now();
      setShown(value);
    }, wait);
    return () => window.clearTimeout(timer);
  }, [intervalMs, value]);
  return shown;
}

function Markdown({ evidence, openRecord, text }: AIAnswerProps) {
  const tokens = useMemo(() => parseMarkdown(text), [text]);

  const renderAll = (children: Token[] | undefined): ReactNode =>
    children?.map((token, index) => <Fragment key={index}>{render(token)}</Fragment>);

  const render = (token: Token): ReactNode => {
    switch (token.type) {
      case 'space':
      case 'def':
        return null;
      case 'heading':
        return <h3 className="m-0 text-[13px] font-semibold text-fg">{renderAll(token.tokens)}</h3>;
      case 'paragraph':
        return <p className="m-0">{renderAll(token.tokens)}</p>;
      case 'list': {
        const { items, ordered, start } = token as Tokens.List;
        const entries = items.map((item, index) => (
          <li key={index} className="pl-0.5">
            {renderAll(item.tokens)}
          </li>
        ));
        return ordered ? (
          <ol className="m-0 flex list-decimal flex-col gap-1 pl-5" start={Number(start)}>
            {entries}
          </ol>
        ) : (
          <ul className="m-0 flex list-disc flex-col gap-1 pl-5">{entries}</ul>
        );
      }
      case 'blockquote':
        return (
          <blockquote className="m-0 flex flex-col gap-2 border-l-2 border-line-strong pl-3 text-fg-2">
            {renderAll(token.tokens)}
          </blockquote>
        );
      case 'code':
        return (
          <pre className="m-0 overflow-x-auto rounded-[3px] border border-line bg-code p-2.5 text-xs">
            {withoutMarks(token.text)}
          </pre>
        );
      case 'table':
        return <AnswerTable table={token as Tokens.Table} renderCell={renderAll} />;
      case 'hr':
        return <hr className="m-0 border-line" />;
      case 'escape':
        return token.text;
      case 'text':
        return 'tokens' in token ? renderAll(token.tokens) : token.text;
      case 'strong':
        return <strong className="font-semibold text-fg">{renderAll(token.tokens)}</strong>;
      case 'em':
        return <em>{renderAll(token.tokens)}</em>;
      case 'del':
        return <del>{renderAll(token.tokens)}</del>;
      case 'codespan':
        return (
          <code className="rounded-[3px] bg-code px-1 py-px text-xs [overflow-wrap:anywhere]">
            {withoutMarks(token.text)}
          </code>
        );
      case 'br':
        return <br />;
      // <bdi>: a character that turns the direction of the text cannot hide an address.
      case 'link':
        return (
          <>
            <bdi>{renderAll(token.tokens)}</bdi>
            {token.text === token.href ? null : (
              <>
                {' '}
                (<bdi>{token.href}</bdi>)
              </>
            )}
          </>
        );
      case 'image':
        return (
          <>
            [image: <bdi>{token.text || 'no description'}</bdi> (<bdi>{token.href}</bdi>)]
          </>
        );
      case 'citation': {
        const entity = evidence.get(token.verified);
        return entity ? (
          <EvidenceChip entity={entity} openRecord={openRecord} />
        ) : (
          <UnverifiedCitation name={token.verified ?? token.name} />
        );
      }
      default:
        return withoutMarks(token.raw);
    }
  };

  return <>{renderAll(tokens)}</>;
}

function AnswerTable({
  renderCell,
  table,
}: {
  renderCell: (tokens: Token[]) => ReactNode;
  table: Tokens.Table;
}) {
  const cellClass = 'border-b border-line px-2 py-1 text-left align-top';
  return (
    <div className="overflow-x-auto rounded-[3px] border border-line">
      <table className="w-full border-collapse text-xs">
        <thead className="bg-code">
          <tr>
            {table.header.map((cell, index) => (
              <th key={index} className={`${cellClass} font-semibold`}>
                {renderCell(cell.tokens)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {table.rows.map((row, rowIndex) => (
            <tr key={rowIndex}>
              {row.map((cell, index) => (
                <td key={index} className={cellClass}>
                  {renderCell(cell.tokens)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function UnverifiedCitation({ name }: { name: string }) {
  return (
    <bdi
      className="text-xs text-fg-3 underline decoration-dashed underline-offset-2"
      title="The model named this, but this chat never read it."
    >
      <bdi>{name}</bdi> (not verified)
    </bdi>
  );
}
