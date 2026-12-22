/** The first place of a found text. */
export const findPlace = (text: string, q: string) =>
  q ? new RegExp(q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'i').exec(text) : null;

/**
 * The first place of a found text in the input of a step, which is mostly JSON. JSON has a quote
 * or a line end in its escaped form, and a plain quote there belongs to the JSON itself.
 */
export function findInInput(input: string, q: string) {
  const plain = findPlace(input, q);
  const escaped = findPlace(input, JSON.stringify(q).slice(1, -1));
  return input.startsWith('{') ? (escaped ?? plain) : (plain ?? escaped);
}
