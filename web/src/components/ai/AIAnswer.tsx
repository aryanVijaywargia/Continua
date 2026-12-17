import { Marked, type Token, type Tokens } from 'marked';
import { Fragment, useMemo, type ReactNode } from 'react';
import type { AIEntity } from '../../api/client';
import { EvidenceChip, type OpenTrace } from './EvidenceChip';

const CITATION = /^\[\[(unverified:)?([^[\]\n]+)\]\]/;

const markdown = new Marked({
  extensions: [
    {
      name: 'citation',
      level: 'inline',
      start: (source) => source.indexOf('[['),
      tokenizer: (source) => {
        const match = CITATION.exec(source);
        return match
          ? { type: 'citation', raw: match[0], unverified: Boolean(match[1]), key: match[2] }
          : undefined;
      },
    },
  ],
});

/**
 * The Markdown that a model wrote, as React elements. The text can hold what a
 * recorded payload told the model to write, so HTML stays text, an image is not
 * loaded, and a link shows its address and opens nothing. Only a citation that
 * the run has evidence for becomes a chip.
 */
export function AIAnswer({
  evidence,
  openTrace,
  text,
}: {
  evidence: ReadonlyMap<string, AIEntity>;
  openTrace: OpenTrace;
  text: string;
}) {
  const tokens = useMemo(() => markdown.lexer(text), [text]);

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
            {token.text}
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
            {token.text}
          </code>
        );
      case 'br':
        return <br />;
      case 'link':
        return (
          <>
            {renderAll(token.tokens)}
            {token.text === token.href ? null : ` (${token.href})`}
          </>
        );
      case 'image':
        return `[image: ${token.text || 'no description'} (${token.href})]`;
      case 'citation': {
        const entity = token.unverified ? undefined : evidence.get(token.key);
        return entity ? (
          <EvidenceChip entity={entity} openTrace={openTrace} />
        ) : (
          <UnverifiedCitation name={token.key} />
        );
      }
      default:
        return token.raw;
    }
  };

  return (
    <div className="flex min-w-0 flex-col gap-2 text-[13px] leading-[1.55] text-fg [overflow-wrap:anywhere]">
      {renderAll(tokens)}
    </div>
  );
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
    <span
      className="text-xs text-fg-3 underline decoration-dashed underline-offset-2"
      title="The model named this, but this chat never read it."
    >
      {name} (not verified)
    </span>
  );
}
