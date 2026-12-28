// An envelope opened: the email, what came with it, and what is done with them.
import { A, lettersOf } from './ui.js';

const found = (id) => lettersOf(A.st).find((m) => m.id === id);

export const part = {
  label: 'Held mail',
  // Whether there is one to open; where not, says why.
  opens({ id }) {
    if (found(id)) return true;
    const { ctx } = A.st;
    const may = ctx.isAdmin() && ctx.me().all_collections !== false;
    ctx.toast(may ? 'That message is no longer held. It has been filed or discarded.' : 'Held mail isn’t available to you. Only an admin who sees every collection can open it.');
    return false;
  },
  draw() {},
  move() {},
  refresh() {},
  closed() {},
  from: ({ id }, within) => within.querySelector(`[data-k="env-${id}"]`),
};
