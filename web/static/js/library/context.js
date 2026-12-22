// What the Library leaves for later, in sessionStorage, for one person until they sign out:
// the list it last showed (the document page steps through it) and the place to come back to.
//
// setList({ids, query, cursor, total}): ids in the order shown; query is the /api/documents query string that
//   made them, without a cursor; cursor is '' at the end, else GET /api/documents?${query}&cursor=${cursor}
//   gives the next ones; total counts every match. Whoever fetches more calls setList again with all ids.
// getList(): the same object, or null when there is none for whoever is signed in.
// clearList(): forgets it.
import { session } from '../api.js';
import { me } from '../shell.js';

const LIST = 'archive-list';
const PLACE = 'archive-place';

function keep(key, value) {
  if (me()) session.set(key, JSON.stringify({ person: me().user.id, value }));
}

function kept(key) {
  const text = session.get(key);
  if (!text || !me()) return null;
  const { person, value } = JSON.parse(text);
  if (person === me().user.id) return value;
  session.drop(key);
  return null;
}

export const setList = ({ ids, query, cursor, total }) => keep(LIST, { ids, query, cursor, total });
export const getList = () => kept(LIST);
export const clearList = () => session.drop(LIST);

// The place is {query, count, y, current}.
export const setPlace = (place) => keep(PLACE, place);
export const getPlace = () => kept(PLACE);

// Drops what was kept for anyone but this person.
export function forgetOthers(person) {
  for (const key of [LIST, PLACE]) {
    const text = session.get(key);
    if (text && JSON.parse(text).person !== person) session.drop(key);
  }
}

export function forget() {
  clearList();
  session.drop(PLACE);
}

addEventListener('archive:signout', forget);
