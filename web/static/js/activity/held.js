// Mail held back from filing: why, and what an admin does with it.
import { load } from '../activity.js';
import { A, settled } from './ui.js';

// Why a message is held: in a few words for the desk, and in full.
const WHY = {
  unknown: ['Not an allowed sender', 'You haven’t said this sender may send things in. The AI has not read it.'],
  auth: ['May be forged: the sender couldn’t be checked', 'It could not be checked that this sender really sent it, so it may be forged.'],
  no_upload: ['Its person may not upload', 'The person this sender’s mail is filed for may not upload documents.'],
  failed: ['Filing it failed', 'Filing it failed.'],
  virus: ['It holds a virus', 'Amazon’s virus check found a virus in it, so it can’t be filed.'],
  virus_unsure: ['The virus check couldn’t tell', 'Amazon’s virus check couldn’t tell whether it holds a virus. File it only if you trust it.'],
  in_part: ['Not all of it was filed', 'Not all of it was read or filed. File it once more for the next files it holds. If nothing more comes, ask for what is missing in another message.'],
  no_document: ['Nothing in it can be filed', 'It has nothing Archive can file.'],
};

export const forged = (m) => m.reason === 'auth';
// Nothing of it can be opened or filed: it can only be discarded.
export const infected = (m) => m.reason === 'virus';
export const shortWhy = (m) => WHY[m.reason]?.[0] || '';

export function fullWhy(m) {
  const papers = `${m.filed} ${m.filed === 1 ? 'paper is' : 'papers are'} in the archive.`;
  if (infected(m)) return m.filed ? `${WHY.virus[1]} ${papers}` : WHY.virus[1];
  if (!m.filed) return WHY[m.reason]?.[1] || 'It waits for someone to decide.';
  return [
    ['auth', 'no_upload', 'failed', 'virus_unsure'].includes(m.reason) && WHY[m.reason][1],
    `Partly filed: ${papers} File it once more for the next files it holds.`,
    m.reason === 'in_part' && 'If nothing more comes, ask for what is missing in another message.',
  ].filter(Boolean).join(' ');
}

export function ask(m) {
  if (infected(m)) return 'This one holds a virus';
  if (m.filed > 0) return 'File the rest?';
  return m.reason === 'no_document' ? 'Nothing here to file' : 'File this email?';
}

export const mayAllow = (m) => m.can_allow !== false && !forged(m) && !!m.from && !m.from.includes('*');

// Messages being decided on, until the screen has been read again, each with whether the server has yet to answer: one
// decision at a time, and what is open leaves them be meanwhile.
const busy = new Map();
export const deciding = (id) => busy.has(id);
export const unanswered = (id) => busy.get(id) === true;

// Sends one decision and reads the screen again. send says whether the message is then known to be gone.
// Resolves true once it has left the list, and nothing where one is already on its way. A refusal is thrown.
async function decide(m, send) {
  if (busy.has(m.id)) return undefined;
  busy.set(m.id, true);
  const { ctx } = A.st;
  let gone = false;
  try {
    gone = await send(ctx);
  } catch (e) {
    // Someone else may have dealt with it since the list was drawn.
    if (e.status !== 404) throw e;
    gone = true;
    ctx.toast('That message is already gone');
  } finally {
    busy.set(m.id, false);
    if (A.st) {
      if (gone && A.st.data) A.st.data.held = A.st.data.held.filter((x) => x.id !== m.id);
      // Filing that fails may still have filed part of the message.
      await load();
    }
    busy.delete(m.id);
  }
  return !A.st?.data?.held.some((x) => x.id === m.id);
}

// The server says who may add files. The user list needs a permission an admin may lack; then the admin can only
// file as themselves.
export async function people() {
  const { ctx } = A.st;
  try {
    return (await ctx.api.get('/api/users')).users.filter((u) => u.may_upload && !u.invited);
  } catch (e) {
    if (e.status !== 403) throw e;
    const { id, name } = ctx.me().user;
    return ctx.can('upload') ? [{ id, name }] : [];
  }
}

const sent = (n) => `${n} ${n === 1 ? 'document' : 'documents'} sent for filing`;
const stay = (n) => `${n} ${n === 1 ? 'message stays' : 'messages stay'} held`;

// Allowing a sender files their other held mail too, so this says all that happened.
function allowed(m, r) {
  const filed = r?.documents_filed || 0;
  const mails = r?.mails_filed || 0;
  const unverified = r?.held_unverified || 0;
  const kept = r?.held_kept || 0;
  return [
    `${m.from} allowed`,
    filed ? `${sent(filed)}${mails > 1 ? ` from ${mails} messages` : ''}` : 'No document was sent for filing',
    unverified && `${stay(unverified)}, not verified`,
    kept && `${stay(kept)}; ${kept === 1 ? 'its envelope says' : 'their envelopes say'} why`,
  ].filter(Boolean).join('. ') + '.';
}

// Files the message just this once, or also adds its sender to the allow-list.
export async function file(m, userId, allow) {
  const left = await decide(m, async (ctx) => {
    const r = await ctx.api.post(`/api/held/${m.id}/${allow ? 'allow' : 'accept'}`, { user_id: userId });
    const filed = r?.documents_filed;
    ctx.toast(allow ? allowed(m, r) : filed ? `${sent(filed)}${r.kept ? '. Not all of the message was filed, so it stays held' : ''}` : 'The message gave no document to file, so it stays held', { kind: 'ok' });
    return false;
  });
  if (left) settled(1);
  return left;
}

// The Undo message and the drops it speaks of: a later drop joins them while it is still shown.
let note;
let dropped;

// leaving runs as the server takes it, while the envelope is still on screen.
export function drop(m, leaving) {
  return decide(m, async (ctx) => {
    const r = await ctx.api.post(`/api/held/${m.id}/drop`);
    leaving?.();
    settled(1);
    if (!r?.undo) {
      ctx.toast('Message discarded', { kind: 'ok' });
      return true;
    }
    if (!note?.shown()) dropped = new Set();
    dropped.add(m.id);
    offerUndo(ctx, dropped);
    return true;
  });
}

function offerUndo(ctx, ids) {
  note = ctx.toast(ids.size === 1 ? 'Message discarded' : `${ids.size} messages discarded`, { kind: 'ok', undo: () => undrop(ctx, ids) });
}

// One that cannot come back does not stop the rest.
async function undrop(ctx, ids) {
  const all = [...ids];
  let back = 0;
  let gone = 0;
  let problem;
  for (const id of all) {
    try {
      await ctx.api.post(`/api/held/${id}/undrop`);
      back++;
      settled(-1);
    } catch (e) {
      // 404: it is no longer dropped, so there is nothing left to undo.
      if (e.status !== 404) {
        problem = e;
        continue;
      }
      gone++;
    }
    ids.delete(id);
  }
  if (A.st) {
    // One alone lies where it did: the one that took its place goes beneath it again.
    if (all.length === 1 && back) A.st.letter = all[0];
    await load();
  }
  if (gone) ctx.toast(back ? `Brought back ${back} of ${all.length} messages. The rest were no longer discarded.` : 'There was nothing left to bring back.');
  if (problem) {
    offerUndo(ctx, ids);
    throw problem;
  }
}
