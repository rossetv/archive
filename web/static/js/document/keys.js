// What a key does on this page. A dialog's layer, such as the pages close up, has the keys to itself while it is there;
// the others share them, the one added last first.
const layers = [];

const TYPING = 'input, textarea, select, [contenteditable="true"]';

// table: a function for each key, by its name, letters in lower case; one that returns false leaves the key to the
// browser. over: the dialog the layer belongs to, if it is one. Returns what takes the layer away.
export function layer(table, { over = null } = {}) {
  const own = { table, over };
  if (!layers.length) addEventListener('keydown', press);
  // The page under a dialog may be drawn anew, as when the window turns, and is not to take the dialog's keys.
  const dialog = over ? -1 : layers.findIndex((one) => one.over);
  layers.splice(dialog < 0 ? layers.length : dialog, 0, own);
  return () => {
    const i = layers.indexOf(own);
    if (i < 0) return;
    layers.splice(i, 1);
    if (!layers.length) removeEventListener('keydown', press);
  };
}

function press(e) {
  if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
  const letter = /^\p{L}$/u.test(e.key);
  // A sign may need Shift to be typed at all.
  if (e.shiftKey && (letter || e.key.length > 1)) return;
  const key = letter ? e.key.toLowerCase() : e.key;
  const { table, over } = layers.findLast((one) => one.table[key] || one.over) ?? layers.at(-1);
  const fn = table[key];
  if (!fn || e.target.closest?.(TYPING)) return;
  if ([...document.querySelectorAll('.menu, .overlay')].some((el) => el !== over)) return;
  if (fn(e) !== false) e.preventDefault();
}
