// Settings, Attributes: what the AI fills in on each document.
import { head } from './ui.js';

export function attributes(c) {
  c.append(head('Attributes', 'What the AI fills in on each document, beside its title, date and collection.'));
}
