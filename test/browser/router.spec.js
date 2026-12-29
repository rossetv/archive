// A screen that exports move() stays on show while its own address changes: small screens made here, on the real router.
const { test, expect } = require('./support/fixtures');

// Registers #/one, a screen that stays, #/two of the same source, #/plain, which has no move(), and opens #/one.
// window.log tells what they heard; window.may is what the first two say to being left.
async function open(page) {
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  await page.evaluate(async () => {
    window.router = await window.appModule('router.js');
    window.log = [];
    window.may = true;
    const { log } = window;
    const screen = (text) => (root, params) => {
      log.push(`draw ${text} ${JSON.stringify(params)}`);
      const field = document.createElement('input');
      field.setAttribute('aria-label', text);
      root.append(field);
    };
    const stays = {
      render: screen('Stays'),
      move: (params, fresh) => log.push(`move ${JSON.stringify(params)} ${location.hash}${fresh ? ' fresh' : ''}`),
      canLeave: async (next) => { log.push(`leave for ${next?.hash}`); return window.may; },
    };
    const source = () => stays;
    window.router.register('one/:id?', source);
    window.router.register('two/:id?', source);
    window.router.register('plain/:id?', () => ({ render: screen('Plain') }));
  });
  await go(page, '#/one');
  await expect(page.getByRole('textbox', { name: 'Stays' })).toBeVisible();
  await log(page);
}

const go = (page, hash) => page.evaluate((to) => window.router.navigate(to), hash);
// What was heard since the last look.
const log = (page) => page.evaluate(() => window.log.splice(0));
const heard = (page, wanted) => expect.poll(() => page.evaluate(() => window.log)).toEqual(wanted).then(() => log(page));

test('a move within a screen is heard and draws nothing anew, by a link, Back and Forward', async ({ page }) => {
  await open(page);
  await page.getByRole('textbox').fill('typed');
  await go(page, '#/one/5');
  await heard(page, ['leave for #/one/5', 'move {"id":"5"} #/one/5 fresh']);
  await page.goBack();
  await heard(page, ['leave for #/one', 'move {} #/one']);
  await page.goForward();
  await heard(page, ['leave for #/one/5', 'move {"id":"5"} #/one/5']);
  await expect(page.getByRole('textbox')).toHaveValue('typed');
});

test('two steps that differ only behind the ? are moves, whose next address holds that part', async ({ page }) => {
  await open(page);
  await go(page, '#/one?q=bill');
  await heard(page, ['leave for #/one?q=bill', 'move {} #/one?q=bill fresh']);
  await go(page, '#/one?q=letter');
  await heard(page, ['leave for #/one?q=letter', 'move {} #/one?q=letter fresh']);
  await page.goBack();
  await heard(page, ['leave for #/one?q=bill', 'move {} #/one?q=bill']);
});

test('a move the screen refuses puts the address and the history back', async ({ page }) => {
  await open(page);
  await go(page, '#/one/5');
  await heard(page, ['leave for #/one/5', 'move {"id":"5"} #/one/5 fresh']);
  await page.evaluate(() => { window.may = false; });
  await go(page, '#/plain');
  await expect.poll(() => page.evaluate(() => [window.log.length, location.hash])).toEqual([1, '#/one/5']);
  await page.goBack();
  await expect.poll(() => page.evaluate(() => [window.log.length, location.hash])).toEqual([2, '#/one/5']);
  expect(await log(page)).toEqual(['leave for #/plain', 'leave for #/one']);
  // The entry beneath is still the one it was.
  await page.evaluate(() => { window.may = true; });
  await page.goBack();
  await heard(page, ['leave for #/one', 'move {} #/one']);
});

test('refused after the screen has itself stepped back and rewritten the address, Back stays on that entry', async ({ page }) => {
  await open(page);
  const entry = () => page.evaluate(() => [location.hash, history.state?.n]);
  const [, first] = await entry();
  await go(page, '#/one/5');
  await heard(page, ['leave for #/one/5', 'move {"id":"5"} #/one/5 fresh']);
  await page.evaluate(() => new Promise((resolve) => {
    addEventListener('popstate', () => { window.router.replace('#/one/3'); resolve(); }, { once: true });
    history.back();
  }));
  expect(await entry()).toEqual(['#/one/3', first]);
  await page.evaluate(() => { window.may = false; });
  await page.goBack();
  await heard(page, ['leave for #/library']);
  await expect.poll(entry).toEqual(['#/one/3', first]);
});

test('two routes of one source are one screen, whose name, title and params follow', async ({ page }) => {
  await open(page);
  await go(page, '#/two/7');
  await heard(page, ['leave for #/two/7', 'move {"id":"7"} #/two/7 fresh']);
  expect(await page.evaluate(() => window.router.current())).toEqual({ name: 'two', params: { id: '7' } });
  await page.goBack();
  await heard(page, ['leave for #/one', 'move {} #/one']);
});

test('the address can be rewritten after a move, and from one name to the other and back', async ({ page }) => {
  await open(page);
  await go(page, '#/two/7');
  await heard(page, ['leave for #/two/7', 'move {"id":"7"} #/two/7 fresh']);
  const replaced = (hash) => page.evaluate((to) => {
    window.router.replace(to);
    return [location.hash, window.router.current().name];
  }, hash);
  expect(await replaced('#/two/8')).toEqual(['#/two/8', 'two']);
  expect(await replaced('#/one')).toEqual(['#/one', 'one']);
  expect(await replaced('#/two/9')).toEqual(['#/two/9', 'two']);
  expect(await log(page)).toEqual([]);
  // What was replaced is an address of its own again.
  await go(page, '#/two/7');
  await heard(page, ['leave for #/two/7', 'move {"id":"7"} #/two/7 fresh']);
});

test('the frame follows the name of an address rewritten within one screen', async ({ page }) => {
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  // The Library's own source under the name of another tab.
  await page.evaluate(async () => {
    const { parse, register, replace } = await window.appModule('router.js');
    register('trash/:also', parse('#/library').route.source);
    replace('#/trash/also');
  });
  await expect(page).toHaveTitle('Trash · Archive');
  await expect(page.locator('.nav a[aria-current]')).toHaveAttribute('data-tab', 'trash');
});

test('a screen without move() is drawn anew', async ({ page }) => {
  await open(page);
  await go(page, '#/plain');
  await expect(page.getByRole('textbox', { name: 'Plain' })).toBeVisible();
  await go(page, '#/plain/2');
  await heard(page, ['leave for #/plain', 'draw Plain {}', 'draw Plain {"id":"2"}']);
});

test('signed out, no screen is asked', async ({ page }) => {
  await open(page);
  await page.evaluate(async () => { (await window.appModule('shell.js')).setMe(null); });
  await go(page, '#/one/5');
  await expect(page).toHaveURL(/#\/login/);
  expect(await log(page)).toEqual([]);
});
