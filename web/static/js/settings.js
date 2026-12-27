// Settings: one screen, a page per topic (#/settings/:page) and one per attribute (#/settings/attributes/:key).
// Everything shown is what the API sends; secrets are write-only, so a stored key or password is never displayed.
import { h } from './dom.js';
import { icon } from './icons.js';
import { loadStyles } from './shell.js';
import { replace, waiting as spinner } from './router.js';
import { addCleanup, failed, reload } from './settings/ui.js';
import { restorePlace } from './settings/saved.js';

export { canLeave, destroy } from './settings/ui.js';

// [page, label, icon, permission needed]
const NAV = [
  ['You', [['account', 'Your account', 'user', null]]],
  ['Archive', [
    ['signin', 'Sign-in', 'key', 'manage_settings'], ['users', 'Users and groups', 'users', 'manage_users'],
    ['collections', 'Collections', 'folder', 'manage_settings'], ['ai', 'AI providers', 'sparkle', 'manage_settings'],
    ['rules', 'Classification rules', 'rules', 'manage_settings'], ['attributes', 'Attributes', 'tag', 'manage_settings'],
    ['email', 'Email inbox', 'mail', 'manage_settings'],
    ['confirmations', 'Confirmation emails', 'send', 'manage_settings'],
    ['claude', 'Claude connector', 'plug', 'manage_settings'],
  ]],
  ['Records', [['log', 'Security log', 'log', 'manage_settings']]],
];

const PAGES = {
  overview: () => import('./settings/overview.js'),
  account: () => import('./settings/account.js'),
  signin: () => import('./settings/signin.js'),
  users: () => import('./settings/users.js'),
  collections: () => import('./settings/collections.js'),
  ai: () => import('./settings/ai.js'),
  rules: () => import('./settings/rules.js'),
  email: () => import('./settings/email.js'),
  confirmations: () => import('./settings/confirmations.js'),
  // Not in NAV, so its own address is no page: it is reached through an attribute's key.
  attribute: () => import('./settings/attribute.js'),
  claude: () => import('./settings/claude.js'),
  log: () => import('./settings/log.js'),
};

// Puts the warning dot on the pages whose part is failing, and takes it off the others.
function markFailing(nav, ctx) {
  const bad = new Set((ctx.me()?.warnings || []).filter((w) => w.state === 'bad').map((w) => w.key));
  for (const a of nav.querySelectorAll('a[data-page]')) {
    a.querySelector('.dot')?.remove();
    if (bad.has(a.dataset.page)) a.append(h('span', { class: 'dot bad', role: 'img', 'aria-label': 'needs attention' }));
  }
}

// The pages with stylesheets of their own.
const STYLED = ['overview', 'account', 'signin', 'users', 'ai', 'email', 'confirmations', 'rules', 'attributes', 'claude', 'log'];
// Attributes are rows of the rules' kind, and each attribute's page has a values' table too.
const SHEETS = {
  rules: ['rules', 'advice', 'taxonomy', 'attributes'],
  attributes: ['rules', 'advice', 'taxonomy', 'attributes', 'attribute'],
  // The email pages borrow the choice of a kind and the values set under a step.
  email: ['email', 'signin', 'claude'],
  confirmations: ['email', 'claude'],
};

export async function render(root, params, ctx) {
  // A recovery session may fix sign-in and nothing else; a passkey link's session cannot even open the sign-in settings.
  const recovering = Boolean(ctx.me().recovery);
  const groups = NAV.map(([cap, items]) => [cap, items.filter(([k, , , perm]) => (!perm || ctx.can(perm)) && (!recovering || k === 'account' || (k === 'signin' && !ctx.me().link_session)))]).filter(([, items]) => items.length);
  const allowed = new Set(groups.flatMap(([, items]) => items.map(([k]) => k)));
  if (ctx.isAdmin() && !recovering) allowed.add('overview');
  let page = params.page;
  if (!page) page = ctx.isAdmin() && !recovering ? 'overview' : 'account';
  // Links kept from before the page was renamed.
  if (page === 'taxonomy') {
    page = 'attributes';
    replace('#/settings/attributes');
  }
  if (!allowed.has(page)) page = 'account';
  // A phone has no room for the list beside the page, so the bare address shows the list alone.
  const listing = !params.page && page === 'account' && allowed.size > 1;
  const home = ctx.isAdmin() && !recovering ? '#/settings/overview' : '#/settings';

  // Everything the page needs arrives before anything is drawn, so it never shows unstyled.
  // The router empties the root on every navigation, so this render is out of date once its placeholder is gone.
  const waiting = root.appendChild(h('div'));
  const key = page === 'attributes' && params.key;
  // The attributes are a section of the rules' page, with an address of their own.
  const both = !key && (page === 'rules' || page === 'attributes');
  const load = (key ? PAGES.attribute() : PAGES[both ? 'rules' : page]()).catch((e) => { console.error(e); return null; });
  const sheets = STYLED.includes(page) ? SHEETS[both ? 'rules' : page] || [page] : [];
  const [mod] = await Promise.all([load, loadStyles('settings'), ...sheets.map((s) => loadStyles(`settings/${s}`))]);
  if (!waiting.isConnected) return;
  waiting.remove();

  const content = h('div', { class: 'spage' });
  // On that page its two entries only move the view, so nothing typed is lost.
  const move = (e, k) => {
    const section = content.querySelector('#attributes');
    if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || !section) return;
    e.preventDefault();
    replace(`#/settings/${k}`);
    for (const a of nav.querySelectorAll('a[data-page]')) {
      a.classList.toggle('on', a.dataset.page === k);
      if (a.dataset.page === k) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    }
    const behavior = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth';
    if (k === 'rules') scrollTo({ top: 0, behavior });
    else section.scrollIntoView({ block: 'start', behavior });
  };
  const nav = h('nav', { class: 'snav', 'aria-label': 'Settings' }, listing && h('h1', { class: 'title-1 list-title' }, 'Settings'), groups.map(([cap, items]) => h('div', { class: 'grp' },
    h('div', { class: 'cap' }, cap),
    items.map(([k, label, ic]) => h('a', {
      href: '#/settings/' + k, 'data-page': k, class: [page === k && 'on', k === 'attributes' && 'within'], 'aria-current': page === k ? 'page' : null,
      onclick: both && (k === 'rules' || k === 'attributes') ? (e) => move(e, k) : null,
    }, icon(ic, 's'), label)))));
  markFailing(nav, ctx);
  const marked = () => markFailing(nav, ctx);
  addEventListener('archive:me', marked);
  addCleanup(() => removeEventListener('archive:me', marked));
  root.append(h('div', { class: ['sframe', listing && 'listing'] }, nav, h('div', null,
    !listing && page !== 'overview' && allowed.size > 1 && h('a', { class: ['s-back', key && 'sub'], href: key ? '#/settings/attributes' : home },
      icon('chevron-left', 's'), key ? 'Attributes' : 'Settings'),
    content)));
  // The list scrolls by itself on a low screen.
  const here = nav.querySelector('a.on');
  if (here) nav.scrollTop = here.offsetTop - (nav.clientHeight - here.offsetHeight) / 2;
  if (!mod) {
    content.append(failed(new Error('Check your connection and try again.'), () => reload(ctx)));
    return;
  }
  // The router's spinner goes once the list of pages is up, before what the page reads has come.
  // Only one over the body counts: the copy held of the page being left has its own.
  const loading = !document.querySelector('body > .wait') && content.parentNode.appendChild(spinner());
  try {
    if (key) await mod.attribute(content, ctx, key);
    else if (both) await mod.rules(content, ctx, page === 'attributes');
    else await mod[page](content, ctx);
  } catch (e) {
    content.replaceChildren(failed(e));
  } finally {
    if (loading) loading.remove();
    restorePlace(content.isConnected);
  }
}
