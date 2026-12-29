// What differs between two texts, by whole words. A pure function, with nothing of the screen in it.

// Words with the space after them, so that joined again they are the text.
const words = (text) => text.match(/\S+\s*/g) ?? [];
const same = (a, b) => a.trim() === b.trim();

// Below this share of words in common, marks would only be in the way of reading the two.
const ALIKE = 0.35;

// Past this many words each, the two are only shown: the table below grows with their product.
const MOST = 600;

// The words of both in order, as [[text, state]]: state is '' for what both have, else 'gone' or 'come'. Null where
// they are too different, or too long, to be compared.
export function differ(was, now) {
  const a = words(was);
  const b = words(now);
  if (!a.length || !b.length || a.length > MOST || b.length > MOST) return null;
  // The longest run of words both have, from each pair of places on.
  const most = Array.from({ length: a.length + 1 }, () => new Uint16Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) most[i][j] = same(a[i], b[j]) ? most[i + 1][j + 1] + 1 : Math.max(most[i + 1][j], most[i][j + 1]);
  }
  if (most[0][0] / Math.max(a.length, b.length) < ALIKE && most[0][0] / Math.min(a.length, b.length) < 0.8) return null;
  const out = [];
  const put = (word, state) => {
    if (out.at(-1)?.[1] === state) out.at(-1)[0] += word;
    else out.push([word, state]);
  };
  for (let i = 0, j = 0; i < a.length || j < b.length;) {
    if (i < a.length && j < b.length && same(a[i], b[j])) { put(b[j], ''); i++; j++; }
    else if (j === b.length || (i < a.length && most[i + 1][j] >= most[i][j + 1])) put(a[i++], 'gone');
    else put(b[j++], 'come');
  }
  return out;
}

// One side of it: 'gone' for what was before, 'come' for what is now.
export const side = (parts, state) => parts.filter(([, s]) => !s || s === state);

// The same with long stretches of unchanged words cut to the keep nearest a change. Cut before the two sides are
// taken from it, so that both leave out the same words.
export function near(parts, keep = 8) {
  return parts.map(([text, state], i) => {
    const all = words(text);
    const before = i > 0 ? keep : 0;
    const after = i < parts.length - 1 ? keep : 0;
    // A cut that saves little only gets in the way.
    if (state || parts.length === 1 || all.length <= before + after + 6) return [text, state];
    return [[all.slice(0, before).join('').trimEnd(), '…', all.slice(all.length - after).join('')].filter(Boolean).join(' '), state];
  });
}
