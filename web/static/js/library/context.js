// What the Library leaves for later, in sessionStorage, for one person until they sign out:
// the list it last showed (the document page steps through it) and the place to come back to.
// Activity keeps its place here too, under the same rules.
//
// setList({ids, query, cursor, total}): ids in the order shown; query is the /api/documents query string that
//   made them, without a cursor; cursor is '' at the end, else GET /api/documents?${query}&cursor=${cursor}
//   gives the next ones; total counts every match. Whoever fetches more calls setList again with all ids.
// getList(): the same object, or null when there is none for whoever is signed in.
// clearList(): forgets it.
import { session, signedIn, PERSON } from '../api.js';
import { me } from '../shell.js';

const LIST = 'archive-list';
const PLACE = 'archive-place';
const ACTIVITY = 'archive-activity';
const SORT = 'archive-sort';
const SPOT = 'archive-spot';
const SAID = 'archive-said';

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
export const setActivity = (place) => keep(ACTIVITY, place);
export const getActivity = () => kept(ACTIVITY);

// {query, q, note}: what was said of a search's words, noted as it is said, for a reload.
export const setSaid = (said) => (said ? keep(SAID, said) : session.drop(SAID));
export const getSaid = () => kept(SAID);

// The Library as it was left: the bare address is the desk.
export function libraryAddress() {
  const query = getPlace()?.query;
  return query ? `#/library?${query}` : '#/library';
}

// The order last picked in the sort menu, or null.
export const setSort = (sort) => keep(SORT, sort);
export const getSort = () => kept(SORT) ?? null;

// Where a document is being read, as its history entry also keeps it. What is put in an entry only as its page goes is
// lost, by Chromium on a reload and by WebKit often, so it is noted here at every move, for a reload to take once.
export const setSpot = (spot) => (spot ? keep(SPOT, spot) : session.drop(SPOT));
export function takeSpot(id) {
  const spot = kept(SPOT);
  session.drop(SPOT);
  return spot?.id === id ? spot : null;
}
// Anything but a reload of that document is on its way elsewhere.
if (performance.getEntriesByType('navigation')[0]?.type !== 'reload' || !location.hash.startsWith('#/doc/')) session.drop(SPOT);

// The last answer the Library showed, for coming back without a wait. In memory only, for one person with the
// access they had then. A recovery session has no list.
let answer = null;
const holder = () => (me() && !me().recovery ? JSON.stringify([me().user.id, me().perms, me().all_collections, me().collections?.map((c) => c.id)]) : null);

export const setAnswer = (query, value) => { answer = value && holder() ? { holder: holder(), query, value } : null; };
export function getAnswer(query) {
  if (answer && answer.holder !== holder()) answer = null;
  return answer?.query === query ? answer.value : null;
}

// The desk's answers, kept the same way beside the list's.
let desk = null;
export const setDesk = (value) => { desk = value && holder() ? { holder: holder(), value } : null; };
export function getDesk() {
  if (desk && desk.holder !== holder()) desk = null;
  return desk?.value ?? null;
}

export function forget() {
  answer = null;
  desk = null;
  clearList();
  session.drop(PLACE);
  session.drop(ACTIVITY);
  session.drop(SORT);
  session.drop(SPOT);
  session.drop(SAID);
  session.drop('archive-order');
  session.drop(PERSON);
  // What one recovery finished says nothing of the next.
  session.drop('archive-secured');
}

// Notes whose this tab is now, and says whether it was someone else's, whose search is then forgotten.
export function nowFor(person) {
  signedIn();
  const before = session.get(PERSON);
  const other = before !== '' && Number(before) !== person;
  if (other) forget();
  session.set(PERSON, String(person));
  return other;
}

addEventListener('archive:signout', forget);
