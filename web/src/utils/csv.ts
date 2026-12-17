/**
 * A spreadsheet runs a cell that starts with one of these signs, also in their
 * full-width and small forms. Some drop the spaces and invisible characters before it.
 */
const FORMULA_START = /^(?:[\s\p{Cf}]*[=+\-@＝＋－＠﹦﹢﹣﹫]|[\t\r\n])/u;

/** Without this mark, Excel reads the file in the code page of the system. */
const BYTE_ORDER_MARK = '\uFEFF';

/**
 * The rows as CSV (RFC 4180). Every field is in quotes, and one that a
 * spreadsheet would run as a formula gets an apostrophe before it, because the
 * text can come from a recorded program.
 */
export function toCsv(rows: string[][]): string {
  return BYTE_ORDER_MARK + rows.map((row) => `${row.map(quoteField).join(',')}\r\n`).join('');
}

function quoteField(value: string): string {
  const text = FORMULA_START.test(value) ? `'${value}` : value;
  return `"${text.replaceAll('"', '""')}"`;
}
