const words = (s) => s.match(/\S+\s*/g) || [];

// What a new wording changes, word by word: runs of words that stay (''), go ('del') or come ('ins').
export function diff(from, to) {
  const a = words(from);
  const b = words(to);
  const same = (i, j) => a[i].trim() === b[j].trim();
  const len = Array.from({ length: a.length + 1 }, () => new Array(b.length + 1).fill(0));
  for (let i = a.length - 1; i >= 0; i--) for (let j = b.length - 1; j >= 0; j--) len[i][j] = same(i, j) ? len[i + 1][j + 1] + 1 : Math.max(len[i + 1][j], len[i][j + 1]);
  const runs = [];
  const put = (tag, w) => { if (runs.at(-1)?.tag === tag) runs.at(-1).text += w; else runs.push({ tag, text: w }); };
  let i = 0;
  let j = 0;
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && same(i, j)) { put('', b[j]); i++; j++; } else if (j >= b.length || (i < a.length && len[i + 1][j] >= len[i][j + 1])) put('del', a[i++]);
    else put('ins', b[j++]);
  }
  return runs;
}
