// An instruction and a detail that are about the same thing: the heading of the one names the other, as "People: …"
// does the detail People. Said on both, with which of the two wins.
const NAMED = /^([^.!?:\n]{1,40}):\s+/;
const words = (text) => ` ${text.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, ' ').trim()} `;

export const heading = (text) => NAMED.exec(text)?.[1] || '';
export const unheaded = (text) => text.replace(NAMED, '');
// What a line is called where its number is not enough: its heading, else its first words.
export const called = (text) => heading(text) || (text.length > 40 ? `${text.slice(0, 40).trimEnd()}…` : text.replace(/[.!?]+$/, ''));

// Where in rules, [{ text }], the first line stands that is about the detail called name, or -1.
export const lineAbout = (rules, name) => rules.findIndex((r) => heading(r.text) && words(heading(r.text)).includes(words(name)));
// The details, as GET /api/attributes gives them, that a line is about.
export const detailsIn = (text, details) => details.filter((a) => a.on && lineAbout([{ text }], a.name) === 0);
