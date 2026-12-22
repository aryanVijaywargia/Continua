const placeIn = (text: string, part: string) =>
  new RegExp(part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'i').exec(text);

/** The first place of a found text. A JSON text has a quote or a line end in its escaped form. */
export const findPlace = (text: string, q: string) =>
  q ? (placeIn(text, q) ?? placeIn(text, JSON.stringify(q).slice(1, -1))) : null;
