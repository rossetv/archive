// One attribute's own page (#/settings/attributes/:key).
import { head } from './ui.js';

// The ready-made ones are keyed by what they are, the household's own by a number.
const PLURAL = new Map([['person', 'People'], ['tag', 'Tags']]);

export function attribute(c, ctx, key) {
  const name = ctx.me().attributes?.find((a) => a.key === key)?.name
    || PLURAL.get(key) || (/^a\d+$/.test(key) ? 'Attribute' : key.charAt(0).toUpperCase() + key.slice(1));
  const title = head(name);
  title.classList.add('attr-head');
  c.append(title);
}
