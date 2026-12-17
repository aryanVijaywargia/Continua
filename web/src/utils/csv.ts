/** A spreadsheet runs a cell that starts with one of these, also in its full-width form. */
const FORMULA_START = /^[=+\-@\t\r\n＝＋－＠]/;

/**
 * The rows as CSV (RFC 4180). Every field is in quotes, and one that a
 * spreadsheet would run as a formula gets an apostrophe before it, because the
 * text can come from a recorded program.
 */
export function toCsv(rows: string[][]): string {
  return rows.map((row) => `${row.map(quoteField).join(',')}\r\n`).join('');
}

function quoteField(value: string): string {
  const text = FORMULA_START.test(value) ? `'${value}` : value;
  return `"${text.replaceAll('"', '""')}"`;
}
