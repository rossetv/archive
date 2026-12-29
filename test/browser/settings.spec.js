// The board of Settings, how a tile grows into its panel and back, and how what is changed there is saved. The areas
// here are made up, so that these tests tell of the frame alone; each real one has a spec of its own.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, openPage, settled } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const IMPORTS = `
  import { h } from '../dom.js';
  import * as parts from './parts.js';
  import * as reads from './reads.js';
  import { confirmDialog } from './ui.js';
  import { held, post, saveNow, serverForm } from './save.js';
`;
const TITLES = { email: 'Email', users: 'People', account: 'You', claude: 'Claude', collections: 'Collections', signin: 'Sign-in', ai: 'AI', log: 'Log', overview: 'How things stand' };
const plain = (area) => `
  export const tile = { open: 'Open ${TITLES[area]}', draw: () => [parts.tileHead('${TITLES[area]}'), parts.quiet('Drawn')] };
  export const panel = { title: '${TITLES[area]}', width: 700, height: 500, fill: async (p) => { p.body.append(h('div', { class: 'sb-one' }, 'Inside')); } };`;

const AREAS = {
  // A switch, a page with a form, a question, a menu and a way to another panel.
  email: `
    export const tile = {
      open: 'Open Email',
      draw: (data, { open }) => [parts.tileHead('Email'), parts.button('Set up the mailbox', () => open('confirmations'))],
    };
    export const panel = { title: 'Email', width: 1080, height: 730, fill: async (p, arg) => {
      const mail = await reads.mail();
      window.readAnew = reads.mail;
      const forged = parts.toggle('Turn away forged senders', mail.require_authenticated_sender,
        (on) => saveNow(p, 'mail', (copy) => { copy.require_authenticated_sender = on; }, { undo: () => forged.set(!on) }));
      const mailbox = () => p.turn('Email', () => {
        const folder = h('input', { class: 'field', value: mail.read_folder });
        return [parts.labelled('Folder', folder), serverForm(p, 'mail', {
          fields: (copy) => { copy.read_folder = folder.value; return folder.value ? {} : { missing: 'Name a folder.', at: folder }; },
          test: async () => ({ ok: !/^Re/.test(folder.value), message: folder.value === 'Refused' ? 'there is no such folder' : 'mail.example.com said no' }),
          ask: () => (folder.value === 'Elsewhere' ? { title: 'Read another folder?', text: 'What waits in this one stays there.', yes: 'Read it', no: 'Stay here' } : undefined),
          anyway: () => true, done: 'Connected, and saved.' })];
      });
      p.body.append(h('div', { class: 'two' }, h('div', { class: 'thing' }, 'The letterbox'), h('div', { class: 'side' },
        parts.switchRow('Turn away forged senders', '', forged),
        parts.button('Change', mailbox),
        parts.menu('Every', [['5', '5 minutes'], ['10', '10 minutes'], ['30', '30 minutes']], mail.interval_minutes,
          (value) => saveNow(p, 'mail', (copy) => { copy.interval_minutes = Number(value); })),
        parts.button('Save the instructions', () => saveNow(p, 'rules', () => {})),
        parts.button('More', (e) => p.ctx.menu(e.currentTarget, [{ label: 'One', fn() {} }])),
        parts.button('Drop', () => confirmDialog(p.ctx, { title: 'Drop it?', desc: 'It is gone then.', label: 'Drop' }, () => {})),
        parts.sure(p, 'Forget', { title: 'Forget it?', desc: 'It is gone then.' }, () => { document.title = 'Forgotten'; }),
        parts.sure(p, 'Tell all', { title: 'Tell it all?', desc: 'There is a lot to say about this. '.repeat(80) }, () => {}),
        h('p', null, h('a', { href: '#/settings/log' }, 'See the log')))));
      if (arg === 'confirmations') await mailbox();
    } };`,
  users: `
    ${plain('users').replace(/export const panel[\s\S]*/, '')}
    export const panel = { title: 'People', width: 1080, height: 730, fill: async (p, arg = '2') => {
      const one = (await reads.users()).users.find((x) => String(x.id) === arg);
      p.body.append(h('div', { class: 'sb-one' },
        p.words(parts.nameField('Name', one.name), 'user/' + one.id, (copy, text) => { copy.name = text; }, (answer) => { window.followed = [...(window.followed || []), answer.name]; }),
        parts.button('Choose Robin', async () => {
          const robin = (await reads.users()).users.find((x) => x.id === 3);
          p.body.replaceChildren(h('div', { class: 'sb-one' }, p.words(parts.nameField('Name', robin.name), 'user/3', (copy, text) => { copy.name = text; })));
          p.at('#/settings/users/3');
        })));
    } };`,
  collections: `
    ${plain('collections').replace(/export const panel[\s\S]*/, '')}
    export const panel = { title: 'Collections', fill: async (p) => {
      const [{ collections }] = await Promise.all([reads.collections(), reads.collectionRules()]);
      const first = collections[0];
      p.body.append(h('div', { class: 'sb-one' },
        p.words(parts.nameField('Name', first.name), 'collections', (copy, text) => { copy.collections.find((x) => x.id === first.id).name = text; }),
        parts.button('Add a rule', () => saveNow(p, 'collection-rules', (copy) => { copy.rules.push({ kind: 'ai', value: 'Bicycles', collection: { id: first.id } }); }))));
    } };`,
};

test.beforeEach(async ({ page }) => {
  await page.route(/\/js\/settings\/(email|users|account|claude|collections|signin|ai|log|overview)\.js$/, (route) => {
    const area = new URL(route.request().url()).pathname.match(/(\w+)\.js$/)[1];
    return route.fulfill({ contentType: 'text/javascript', body: IMPORTS + (AREAS[area] || plain(area)) });
  });
});

const isPhone = (page) => page.viewportSize().width < 700;
const tile = (page, name) => page.getByRole('button', { name: `Open ${name}`, exact: true });
const panel = (page, name) => page.getByRole('dialog', { name, exact: true });
const question = (page) => page.getByRole('group', { name: 'Leave without saving?' });
const press = (scope, name) => scope.getByRole('button', { name, exact: true }).click();
const at = (page, address) => expect.poll(() => page.evaluate(() => location.hash)).toBe(address);
const steps = (page) => page.evaluate(() => history.length);
const onBoard = async (page) => {
  await at(page, '#/settings');
  await expect(page.locator('.spanel')).toHaveCount(0);
};
const board = async (page) => {
  await page.goto('/#/settings');
  await expect(tile(page, 'Email')).toBeVisible();
  await expect(page.locator('.health-line, .small, .recovering').first()).toBeAttached();
};
async function openTile(page, name) {
  // Until all are drawn, one that grows can move the others between the aim and the press.
  await expect(page.locator('.tile.waiting')).toHaveCount(0);
  // Clear of the buttons that a small tile may have in its middle.
  await tile(page, name).click({ position: { x: 14, y: 14 } });
  await expect(panel(page, name)).toBeVisible();
  await settled(page);
}
// The mailbox's page, with something typed that is not saved.
async function halfTyped(page) {
  await press(page, 'Change');
  await page.getByLabel('Folder').fill('Half typed');
}
const stillTyped = async (page, address = '#/settings/email') => {
  await expect(question(page)).toHaveCount(0);
  await expect(page.getByLabel('Folder')).toHaveValue('Half typed');
  await at(page, address);
  // A phone's question stands on a step of its own, and the browser can drop a Back pressed before that is taken back.
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);
};
const saves = (page, path) => {
  const sent = [];
  page.on('request', (r) => { if (['PUT', 'PATCH'].includes(r.method()) && new URL(r.url()).pathname === path) sent.push(r.postDataJSON()); });
  return sent;
};

test.describe('the board and its panels', () => {
  test('a tile opens its panel as one step in history, and the board is the same one after closing', async ({ page }) => {
    await board(page);
    await page.locator('.board').evaluate((el) => { el.kept = true; for (const t of el.children) t.kept = true; });
    const before = await steps(page);
    await openTile(page, 'Email');
    await at(page, '#/settings/email');
    expect(await steps(page)).toBe(before + 1);
    await expect(page.getByRole('heading', { name: 'Email', level: 2 }).last()).toBeFocused();

    await press(page, 'Close');
    await onBoard(page);
    await expect(tile(page, 'Email')).toBeFocused();
    expect(await page.locator('.board').evaluate((el) => el.kept && [...el.children].every((t) => t.kept))).toBe(true);
    // Closing took the step back, so it is still ahead.
    await page.goForward();
    await expect(panel(page, 'Email')).toBeVisible();
  });

  test('Esc, a press beside it and Back each close it to the board', async ({ page }) => {
    await board(page);
    const ways = [() => page.keyboard.press('Escape'), () => page.goBack()];
    // On a phone the panel fills the screen.
    if (!isPhone(page)) ways.push(() => page.locator('.sb-scrim').click({ position: { x: 5, y: 300 } }));
    for (const close of ways) {
      await openTile(page, 'Log');
      await close();
      await onBoard(page);
      await expect(tile(page, 'Log')).toBeFocused();
    }
  });

  test('a double click on the cross closes the panel and stays in Settings', async ({ page }) => {
    await page.goto('/#/library');
    await page.evaluate(() => { location.hash = '#/settings'; });
    await expect(tile(page, 'Log')).toBeVisible();
    await openTile(page, 'Log');
    await page.getByRole('button', { name: 'Close', exact: true }).dblclick();
    await onBoard(page);
    await settled(page);
    await onBoard(page);
  });

  test('the second press of a double click does not reach what the first has put there', async ({ page }) => {
    test.skip(isPhone(page), 'A finger’s second press comes with the first’s place, and a phone’s panel leaves nothing beside it.');
    const second = async (x, y) => {
      await page.mouse.move(x, y);
      await page.mouse.down({ clickCount: 2 });
      await page.mouse.up({ clickCount: 2 });
    };
    await board(page);
    await settled(page);
    const email = await tile(page, 'Email').boundingBox();
    await page.mouse.click(email.x + 5, email.y + 60);
    await expect(panel(page, 'Email')).toBeVisible();
    await second(email.x + 5, email.y + 60);
    await at(page, '#/settings/email');
    await expect(panel(page, 'Email')).toBeVisible();
    await settled(page);
    await expect(panel(page, 'Email')).toBeVisible();

    const cross = await page.getByRole('button', { name: 'Close', exact: true }).boundingBox();
    const [x, y] = [cross.x + cross.width / 2, cross.y + cross.height / 2];
    await page.mouse.click(x, y);
    await onBoard(page);
    // One of the tiles is there now, or this would prove nothing.
    expect(await page.evaluate(([a, b]) => Boolean(document.elementFromPoint(a, b).closest('.tile')), [x, y])).toBe(true);
    await second(x, y);
    await onBoard(page);
  });

  test('Forward opens it again, and Back from another panel put in its place leads to the board', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await page.goBack();
    await onBoard(page);
    await page.goForward();
    await expect(panel(page, 'Email')).toBeVisible();

    await page.getByRole('link', { name: 'See the log' }).click();
    await expect(panel(page, 'Log')).toBeVisible();
    await expect(page.locator('.spanel')).toHaveCount(1);
    await at(page, '#/settings/log');
    await page.goBack();
    await onBoard(page);

    // The same for one that an address puts there.
    await openTile(page, 'Email');
    await page.evaluate(() => { location.hash = '#/settings/claude'; });
    await expect(panel(page, 'Claude')).toBeVisible();
    await page.goBack();
    await onBoard(page);
  });

  test('opened by its address it closes to the board, and Back does not open it again', async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.getByRole('main')).toBeVisible();
    await page.evaluate(() => { location.hash = '#/settings/email'; });
    await expect(panel(page, 'Email')).toBeVisible();
    await settled(page);
    await page.keyboard.press('Escape');
    await onBoard(page);
    await expect(tile(page, 'Email')).toBeFocused();
    await page.goBack();
    await at(page, '#/library');
  });

  test('choosing something else inside a panel, and turning a page, add no step', async ({ page }) => {
    await board(page);
    await openTile(page, 'People');
    const before = await steps(page);
    await press(page, 'Choose Robin');
    await at(page, '#/settings/users/3');
    expect(await steps(page)).toBe(before);
    await page.goBack();
    await onBoard(page);
  });

  test('a button on a tile opens the panel at what it names, and the way back leads to the area', async ({ page }) => {
    await board(page);
    await press(page, 'Set up the mailbox');
    await expect(page.getByLabel('Folder')).toBeVisible();
    await at(page, '#/settings/confirmations');
    await press(panel(page, 'Email'), 'Email');
    await expect(page.getByLabel('Folder')).toHaveCount(0);
    await at(page, '#/settings/email');
  });

  test('Tab stays inside the open panel', async ({ page, browserName }) => {
    // WebKit on a Mac passes over links and buttons without Option.
    const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
    await board(page);
    await openTile(page, 'Email');
    const inside = await page.locator('.spanel').getByRole('button').or(page.locator('.spanel').getByRole('switch')).or(page.locator('.spanel').getByRole('link')).count();
    for (let i = 0; i <= inside; i++) {
      await page.keyboard.press(tab);
      await expect(page.locator('.spanel :focus')).toHaveCount(1);
    }
    await page.getByRole('heading', { name: 'Email', level: 2 }).last().focus();
    await page.keyboard.press('Shift+Tab');
    await expect(page.locator('.spanel :focus')).toHaveCount(1);
  });

  test('Tab and Shift+Tab stay inside a panel that ends in something folded or hidden', async ({ page, browserName }) => {
    const alt = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+' : '';
    await page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
      contentType: 'text/javascript',
      body: `${IMPORTS}${plain('log').replace(/export const panel[\s\S]*/, '')}
        export const panel = { title: 'Log', fill: async (p) => {
          p.body.append(h('div', { class: 'sb-one' }, h('details', null, h('summary', null, 'The rest'), parts.button('Folded', () => {})),
            h('div', { style: 'visibility: hidden' }, parts.button('Hidden', () => {}))));
        } };`,
    }));
    await board(page);
    await openTile(page, 'Log');
    const first = panel(page, 'Log').getByRole('button', { name: 'Close' });
    const last = page.locator('.spanel summary');
    await last.focus();
    await page.keyboard.press(`${alt}Tab`);
    await expect(first).toBeFocused();
    await page.keyboard.press(`${alt}Shift+Tab`);
    await expect(last).toBeFocused();
  });

  test('Esc closes an open menu alone', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'More');
    await expect(page.getByRole('menuitem', { name: 'One' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('menuitem', { name: 'One' })).toHaveCount(0);
    await expect(panel(page, 'Email')).toBeVisible();
    await at(page, '#/settings/email');
  });

  test('a question stands in the panel, with the safe answer ready', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'Forget');
    const asked = page.getByRole('group', { name: 'Forget it?' });
    await expect(asked.getByRole('button', { name: 'Cancel' })).toBeFocused();
    await expect(page.locator('.overlay')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(asked).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Forget' })).toBeFocused();
    await expect(panel(page, 'Email')).toBeVisible();

    // A button that does not take the keyboard itself, which Safari gives no button that is pressed.
    await press(page, 'Drop');
    await press(page.getByRole('group', { name: 'Drop it?' }), 'Cancel');
    await expect(page.getByRole('button', { name: 'Drop', exact: true })).toBeFocused();

    await press(page, 'Forget');
    await press(asked, 'Forget');
    await expect(asked).toHaveCount(0);
    expect(await page.title()).toBe('Forgotten');
  });

  test('a question taller than the window shows its title first, and its buttons stand under its words', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'Tell all');
    const asked = page.getByRole('group', { name: 'Tell it all?' });
    await expect(asked.getByRole('button', { name: 'Cancel' })).toBeFocused();
    await expect(asked.getByRole('heading', { name: 'Tell it all?' })).toBeInViewport({ ratio: 0.99 });
    const under = await asked.evaluate((el) => el.querySelector('.panel-foot').getBoundingClientRect().top >= el.querySelector('.desc').getBoundingClientRect().bottom);
    expect(under).toBe(true);
    await press(asked, 'Cancel');
    await expect(asked).toHaveCount(0);
  });

  test('with reduced motion nothing moves', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await board(page);
    await page.evaluate(() => {
      const animate = Element.prototype.animate;
      window.moved = [];
      Element.prototype.animate = function spied(frames, options) {
        window.moved.push(...[].concat(frames).flatMap(Object.keys));
        return animate.call(this, frames, options);
      };
    });
    await openTile(page, 'Email');
    await press(page, 'Change');
    await expect(page.locator('.side.turned:visible')).toHaveCSS('animation-name', 'none');
    await page.keyboard.press('Escape');
    await onBoard(page);
    expect([...new Set(await page.evaluate(() => window.moved))]).toEqual(['opacity']);
  });

  test('the theme is chosen on its tile', async ({ page }) => {
    await board(page);
    await page.getByRole('group', { name: 'Theme' }).getByRole('button', { name: 'Light' }).click();
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
    await expect(page.locator('[data-tile="theme"]')).toContainText('Light');
    await expect(page.getByRole('button', { name: 'Open Theme' })).toHaveCount(0);
  });

  test('nothing is wider than the window at any width, and the full board does not scroll', async ({ page }) => {
    await board(page);
    for (const width of isPhone(page) ? [390] : [700, 1024, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      await noSidewaysScroll(page);
      await openTile(page, 'Email');
      await noSidewaysScroll(page);
      await page.keyboard.press('Escape');
      await onBoard(page);
    }
    if (!isPhone(page)) expect(await page.evaluate(() => document.documentElement.scrollHeight <= innerHeight)).toBe(true);
  });
});

test.describe('a press while the board is still being drawn', () => {
  test('a tile pressed as one above it grows still opens', async ({ page }) => {
    let come;
    const held = new Promise((resolve) => { come = resolve; });
    await page.route(/\/js\/settings\/collections\.js$/, async (route) => {
      await held;
      await route.fulfill({
        contentType: 'text/javascript',
        body: `${IMPORTS}${plain('collections').replace("parts.quiet('Drawn')", "h('div', { style: 'height: 400px' }, 'Drawn late')")}`,
      });
    });
    // The module held back would hold back the page's load event too.
    await page.goto('/#/settings', { waitUntil: 'domcontentloaded' });
    for (const area of ['filing', 'log']) await expect(page.locator(`.tile.t-${area}:not(.waiting)`)).toBeVisible();
    const log = tile(page, 'Log');
    await log.scrollIntoViewIfNeeded();
    const box = await log.boundingBox();
    await page.mouse.move(box.x + 14, box.y + 4);
    await page.mouse.down();
    const answered = page.waitForResponse(/\/collections\.js$/);
    come();
    await (await answered).finished();
    // Long enough for the tile to be drawn, were it not waiting for the press.
    await page.waitForTimeout(200);
    await page.mouse.up();
    await expect(panel(page, 'Log')).toBeVisible();
    await expect(page.locator('.tile.t-collections')).toContainText('Drawn late');
  });
});

test.describe('a dialog over the panel', () => {
  // One that nobody asked for waits for what is open, here the account's menu, and comes up as that closes.
  const come = (page) => page.evaluate(async () => {
    const { sheet } = await window.appModule('sheet.js');
    sheet(document.createElement('p'), { label: 'Report', queue: true });
  });
  async function dialogOver(page, lead) {
    await page.getByRole('button', { name: /^Account:/ }).click();
    await come(page);
    await lead();
    await expect(page.locator('.spanel:not(.unseen)')).toBeVisible();
    await settled(page);
  }
  const report = (page) => page.getByRole('dialog', { name: 'Report' });

  test('has the keyboard while it is up, and the panel has it after', async ({ page }) => {
    await board(page);
    await dialogOver(page, () => page.getByRole('menuitem', { name: 'You', exact: true }).click());
    await expect(report(page)).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(report(page)).toHaveCount(0);
    await expect(panel(page, 'You').getByRole('heading', { name: 'You' })).toBeFocused();
  });

  const wayBack = (page) => panel(page, 'Email').getByRole('button', { name: 'Email', exact: true });

  test('keeps it over a panel that opens at a page, whose way back has it after', async ({ page }) => {
    // The panel reads the mailbox before it turns, so the dialog is up first.
    let read;
    const held = new Promise((resolve) => { read = resolve; });
    await page.route('**/api/settings/mail', async (route) => { await held; await route.fallback(); });
    await board(page);
    await page.getByRole('button', { name: /^Account:/ }).click();
    await come(page);
    await page.evaluate(() => { location.hash = '#/settings/confirmations'; });
    await expect(report(page)).toBeFocused();
    read();
    await expect(page.getByLabel('Folder')).toBeAttached();
    await expect(report(page)).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(wayBack(page)).toBeFocused();
  });

  test('gives it to the way back of a page that was there before the dialog', async ({ page }) => {
    await page.clock.install();
    await board(page);
    await page.getByRole('button', { name: /^Account:/ }).click();
    await come(page);
    // With the page's clock held, the panel is filled before it is shown and before the dialog comes.
    await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000));
    await page.evaluate(() => { location.hash = '#/settings/confirmations'; });
    await expect(page.locator('.spanel:not(.unseen)')).toBeVisible();
    await expect(report(page)).toHaveCount(0);
    await page.clock.resume();
    await expect(report(page)).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(wayBack(page)).toBeFocused();
  });

  test('keeps it when a form’s test ends in a question, whose safe answer has it after', async ({ page }) => {
    await page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
      contentType: 'text/javascript',
      body: `${IMPORTS}${plain('log').replace(/export const panel[\s\S]*/, '')}
        export const panel = { title: 'Log', fill: async (p) => {
          await reads.mail();
          p.body.append(h('div', { class: 'two' }, h('div', { class: 'side' }, serverForm(p, 'mail', {
            fields: () => ({}), test: () => new Promise((resolve) => { window.tested = () => resolve({ ok: true }); }),
            ask: () => ({ title: 'Move?', text: 'It moves.', yes: 'Move', no: 'Stay here' }) }))));
        } };`,
    }));
    await board(page);
    await openTile(page, 'Log');
    await press(page, 'Test and save');
    await expect.poll(() => page.evaluate(() => Boolean(window.tested))).toBe(true);
    await come(page);
    await page.evaluate(() => window.tested());
    await expect(page.getByRole('group', { name: 'Move?' })).toBeAttached();
    await expect(report(page)).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('button', { name: 'Stay here' })).toBeFocused();
  });

  test('leaves it in the panel though what had it there has been drawn anew', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await page.getByRole('button', { name: 'More', exact: true }).focus();
    await come(page);
    await expect(report(page)).toBeFocused();
    await page.locator('.spanel .side').evaluate((el) => { el.replaceChildren(el.cloneNode(true)); });
    await page.keyboard.press('Escape');
    await expect(report(page)).toHaveCount(0);
    await expect(panel(page, 'Email').getByRole('heading', { name: 'Email' })).toBeFocused();
  });
});

test.describe('leaving with something typed', () => {
  test('every way out asks in the panel, and what was typed stays after "Keep editing"', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await halfTyped(page);
    const ways = {
      cross: () => press(page, 'Close'),
      Esc: () => page.keyboard.press('Escape'),
      'the way back': () => press(panel(page, 'Email'), 'Email'),
      Back: () => page.evaluate(() => { history.back(); }),
      'another screen': () => page.evaluate(() => { location.hash = '#/trash'; }),
      'another panel': () => page.evaluate(() => { location.hash = '#/settings/log'; }),
    };
    if (!isPhone(page)) ways['beside it'] = () => page.locator('.sb-scrim').click({ position: { x: 5, y: 300 } });
    for (const [name, leave] of Object.entries(ways)) {
      await test.step(name, async () => {
        await leave();
        await expect(question(page).getByRole('button', { name: 'Keep editing' })).toBeFocused();
        await expect(page.locator('.overlay')).toHaveCount(0);
        await at(page, '#/settings/email');
        await press(question(page), 'Keep editing');
        await stillTyped(page);
      });
    }
    await press(page, 'Close');
    await press(question(page), 'Leave');
    await onBoard(page);
  });

  test('asked again while the question stands, "Keep editing" goes back to what was pressed last', async ({ page }) => {
    await page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
      contentType: 'text/javascript',
      body: `${IMPORTS}${plain('log').replace(/export const panel[\s\S]*/, '')}
        export const panel = { title: 'Log', fill: async (p) => {
          const ask = () => {
            const box = p.ctx.sheet(h('div', { class: 'panel-foot' }, parts.button('Keep editing', () => box.close())), { label: 'Leave without saving?', foot: true });
          };
          p.body.append(h('div', { class: 'sb-one' }, parts.button('Groups', ask), parts.button('Invite', ask)));
        } };`,
    }));
    await board(page);
    await openTile(page, 'Log');
    await press(page, 'Groups');
    await press(page, 'Invite');
    await press(question(page), 'Keep editing');
    await expect(page.getByRole('button', { name: 'Invite', exact: true })).toBeFocused();
  });

  test('Back asks and leaves the address the panel’s; Back again keeps editing on a phone; Leave reaches the board', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await halfTyped(page);
    await page.evaluate(() => { history.back(); });
    await expect(question(page)).toBeVisible();
    await at(page, '#/settings/email');
    if (isPhone(page)) {
      // The step that a phone's sheet stands on.
      await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(true);
      await page.evaluate(() => { history.back(); });
      await stillTyped(page);
      await page.evaluate(() => { history.back(); });
    }
    await press(question(page), 'Leave');
    await onBoard(page);
    await page.goForward();
    await expect(panel(page, 'Email')).toBeVisible();
    await expect(page.getByLabel('Folder')).toHaveCount(0);
  });

  test('something typed is told to a reload and to a session that ends, and what is put back or saved is not', async ({ page }) => {
    const warned = () => page.evaluate(() => ['beforeunload', 'archive:unsaved'].map((type) => !dispatchEvent(new Event(type, { cancelable: true }))));
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'Change');
    const folder = page.getByLabel('Folder');
    const was = await folder.inputValue();
    expect(await warned()).toEqual([false, false]);
    await folder.fill('Half typed');
    expect(await warned()).toEqual([true, true]);
    await folder.fill(was);
    expect(await warned()).toEqual([false, false]);
    await page.keyboard.press('Escape');
    await onBoard(page);
  });
});

test.describe('a question a form asks once it is tested', () => {
  const asked = (page) => page.getByRole('group', { name: 'Read another folder?' });
  async function ask(page) {
    await press(page, 'Test and save');
    await expect(asked(page).getByRole('button', { name: 'Stay here' })).toBeFocused();
  }
  async function askedOf(page) {
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'Change');
    await page.getByLabel('Folder').fill('Elsewhere');
    await ask(page);
  }
  async function stayed(page) {
    await expect(asked(page)).toHaveCount(0);
    await expect(question(page)).toHaveCount(0);
    await expect(page.getByLabel('Folder')).toHaveValue('Elsewhere');
    await expect(page.getByRole('button', { name: 'Test and save' })).toBeFocused();
  }

  test('Esc gives the safe answer and keeps what was typed; the next Esc asks about leaving', async ({ page }) => {
    const sent = saves(page, '/api/settings/mail');
    await askedOf(page);
    await page.keyboard.press('Escape');
    await stayed(page);
    await page.keyboard.press('Escape');
    await expect(question(page)).toBeVisible();
    await press(question(page), 'Keep editing');
    await ask(page);
    await press(asked(page), 'Stay here');
    await stayed(page);
    expect(sent).toEqual([]);
  });

  test('Back on a phone gives the safe answer and keeps what was typed', async ({ page }) => {
    test.skip(!isPhone(page), 'elsewhere Back leaves the panel');
    const sent = saves(page, '/api/settings/mail');
    await askedOf(page);
    await page.evaluate(() => { history.back(); });
    await stayed(page);
    await at(page, '#/settings/email');
    expect(sent).toEqual([]);
  });

  test('Esc after the yes says that it is still being saved, and it is saved once', async ({ page }) => {
    const sent = saves(page, '/api/settings/mail');
    let go;
    const held = new Promise((resolve) => { go = resolve; });
    await page.route('**/api/settings/mail', async (route) => {
      if (route.request().method() === 'PUT') await held;
      await route.continue();
    });
    await askedOf(page);
    await press(asked(page), 'Read it');
    await expect(asked(page)).toHaveCount(0);
    await expect.poll(() => sent.length).toBe(1);
    await page.keyboard.press('Escape');
    await expect(question(page)).toContainText('still being saved');
    go();
    await onBoard(page);
    expect(sent.map((x) => x.read_folder)).toEqual(['Elsewhere']);
  });
});

test.describe('saving', () => {
  test.use({ ownStandin: true });

  const forged = (page) => page.getByRole('switch', { name: 'Turn away forged senders' });
  const isOn = async (page) => (await forged(page).getAttribute('aria-checked')) === 'true';
  // The same mark says "Saving…" while a slow save is on its way, and what follows would be ahead of it.
  const savedMark = (page) => page.locator('.saved-mark.on:not(.busy)');
  // Somebody else saves meanwhile, so that the version the page has read is an old one.
  async function changedElsewhere(page, standin, last) {
    const { version, interval_minutes: every } = await (await page.request.get('/api/settings/mail')).json();
    const saved = await page.request.put('/api/settings/mail', { headers: { 'X-Archive': '1', Origin: standin.url }, data: { ...last, version, interval_minutes: every + 1 } });
    expect(saved.ok(), await saved.text()).toBe(true);
  }

  test('a switch saves by itself, alone, and says so', async ({ page }) => {
    const sent = saves(page, '/api/settings/mail');
    await board(page);
    await openTile(page, 'Email');
    const was = await isOn(page);
    await forged(page).click();
    await expect(savedMark(page)).toHaveText('Saved');
    await expect(page.getByRole('status').getByText('Saved', { exact: true })).toBeAttached();
    expect(sent.map((x) => x.require_authenticated_sender)).toEqual([!was]);
    expect(sent[0].version).toBeTruthy();
    // Nothing is left to ask about.
    await page.keyboard.press('Escape');
    await onBoard(page);
  });

  test('presses in a row are saved one after another, each from what the one before left', async ({ page }) => {
    const sent = saves(page, '/api/settings/mail');
    await board(page);
    await openTile(page, 'Email');
    const was = await isOn(page);
    for (let i = 0; i < 3; i++) await forged(page).click();
    await expect.poll(() => sent.length).toBe(3);
    await expect(page.locator('.spanel .notice')).toHaveCount(0);
    expect(new Set(sent.map((x) => x.version)).size).toBeGreaterThan(1);
    await expect.poll(async () => (await (await page.request.get('/api/settings/mail')).json()).require_authenticated_sender).toBe(!was);
  });

  test('a refused save puts the switch back and says why beside it', async ({ page, expectError }) => {
    expectError(422, '/api/settings/mail');
    await page.route('**/api/settings/mail', (route) => (route.request().method() === 'PUT' ? route.fulfill({ status: 422, json: { error: 'not today' } }) : route.fallback()));
    await board(page);
    await openTile(page, 'Email');
    const was = await isOn(page);
    await forged(page).click();
    await expect(page.getByRole('alert')).toHaveText(/not today/i);
    expect(await isOn(page)).toBe(was);
    await expect(page.locator('.saved-mark.on')).toHaveCount(0);
  });

  // Lets a save through, or gives it the next of these answers.
  async function answers(page, path, ...list) {
    await page.route(`**${path}`, (route) => {
      if (route.request().method() === 'GET' || !list.length) return route.fallback();
      const next = list.shift();
      return next === 'lost' ? route.abort() : route.fulfill(next);
    });
  }
  const REFUSED = { status: 422, json: { error: 'not today' } };

  test('the reason for a refusal goes once the same control has been saved', async ({ page, expectError }) => {
    expectError(422, '/api/settings/mail');
    await answers(page, '/api/settings/mail', REFUSED);
    await board(page);
    await openTile(page, 'Email');
    await forged(page).click();
    await expect(page.getByRole('alert')).toHaveText(/not today/i);
    await forged(page).click();
    await expect(savedMark(page)).toBeVisible();
    await expect(page.locator('.warn-line')).toHaveCount(0);
  });

  test('a list to choose from has its refusal beside it, not beside what was pressed before', async ({ page, expectError }) => {
    expectError(422, '/api/settings/mail');
    await answers(page, '/api/settings/mail', REFUSED);
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'More');
    await page.keyboard.press('Escape');
    const every = page.getByRole('combobox', { name: 'Every' });
    await every.selectOption((await every.inputValue()) === '5' ? '30' : '5');
    await expect(page.getByRole('alert')).toHaveText(/not today/i);
    expect(await page.getByRole('alert').evaluate((el) => el.previousElementSibling.getAttribute('aria-label'))).toBe('Every');
  });

  test('"No answer came back" goes when a later save of the same thing works, and not of another', async ({ page, expectError }) => {
    expectError(0, '/api/settings/mail');
    await answers(page, '/api/settings/mail', 'lost');
    await board(page);
    await openTile(page, 'Email');
    await forged(page).click();
    await expect(page.getByRole('alert')).toContainText('No answer came back');
    await press(page, 'Save the instructions');
    await expect(savedMark(page)).toBeVisible();
    await expect(page.getByRole('alert')).toContainText('No answer came back');
    await forged(page).click();
    await expect(page.locator('.spanel .notice')).toHaveCount(0);
  });

  test('Reload shows what the address names, not what the panel was opened with', async ({ page, expectError }) => {
    expectError(409, '/api/users/3');
    await answers(page, '/api/users/3', { status: 409, json: { error: 'changed', stale: true } });
    await board(page);
    await openTile(page, 'People');
    const name = page.getByRole('textbox', { name: 'Name' });
    await press(page, 'Choose Robin');
    await at(page, '#/settings/users/3');
    await expect(name).toHaveValue(/^Robin/);
    await name.fill('Robin Example');
    await name.press('Enter');
    await expect(page.getByRole('alert')).toContainText('Someone else changed this');
    await press(page, 'Reload');
    await expect(name).toHaveValue(/^Robin(?! Example)/);
    await at(page, '#/settings/users/3');
  });

  test('a form left while it is being saved has its refusal told, and is not said to be still there', async ({ page, expectError }) => {
    for (const [answer, status, words] of [[REFUSED, 422, /^Not saved: Email\. Not today/i], ['lost', 0, /^No answer: Email\./]]) {
      await test.step(String(status), async () => {
        expectError(status, '/api/settings/mail');
        let go;
        const held = new Promise((resolve) => { go = resolve; });
        await page.route('**/api/settings/mail', async (route) => {
          if (route.request().method() !== 'PUT') return route.fallback();
          await held;
          return answer === 'lost' ? route.abort() : route.fulfill(answer);
        });
        await board(page);
        await openTile(page, 'Email');
        await halfTyped(page);
        await press(page, 'Test and save');
        await expect(page.getByText('Saving…').first()).toBeVisible();
        await press(panel(page, 'Email'), 'Email');
        await press(question(page), 'Leave');
        await expect(page.getByLabel('Folder')).toHaveCount(0);
        go();
        await expect(page.getByRole('status').getByText(words)).toBeAttached();
        await expect(page.locator('.spanel .notice')).toHaveCount(0);
        await page.unroute('**/api/settings/mail');
        await page.reload();
        await page.goto('/#/library');
      });
    }
  });

  test('somebody else’s change is not written over: it is told, and Reload shows theirs', async ({ page, standin, expectError }) => {
    expectError(409, '/api/settings/mail');
    const sent = saves(page, '/api/settings/mail');
    await board(page);
    await openTile(page, 'Email');
    await forged(page).click();
    await expect(savedMark(page)).toBeVisible();
    await changedElsewhere(page, standin, sent[0]);
    const theirs = await isOn(page);

    await forged(page).click();
    await expect(page.getByRole('alert')).toContainText('Someone else changed this');
    await expect(page.locator('.saved-mark.on')).toHaveCount(0);
    await press(page, 'Reload');
    await expect(page.locator('.spanel .notice')).toHaveCount(0);
    await expect.poll(() => isOn(page)).toBe(theirs);
    await forged(page).click();
    await expect(savedMark(page)).toBeVisible();
  });

  // A page with a form, on which a switch of its own can be pressed.
  const formOn = (page, from) => page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
    contentType: 'text/javascript',
    body: `${IMPORTS}${plain('log').replace(/export const panel[\s\S]*/, '')}
      export const panel = { title: 'Log', fill: async (p) => {
        const read = await reads.mail();
        window.readAnew = reads.mail;
        p.body.append(h('div', { class: 'two' }, h('div', { class: 'side' }, parts.button('Change', () => p.turn('Log', () => {
          const folder = h('input', { class: 'field', value: ${from}.read_folder });
          return [parts.labelled('Folder', folder),
            parts.button('Every 45 minutes', () => saveNow(p, 'mail', (copy) => { copy.interval_minutes = 45; })),
            serverForm(p, 'mail', { fields: (copy) => { copy.read_folder = folder.value; } })];
        })))));
      } };`,
  }));

  test('a form goes by what its page was drawn from, though a tile has read somebody else’s change since', async ({ page, standin, expectError }) => {
    expectError(409, '/api/settings/mail');
    const sent = saves(page, '/api/settings/mail');
    await formOn(page, 'read');
    await board(page);
    await openTile(page, 'Log');
    await press(page, 'Change');
    await page.getByLabel('Folder').fill('Mine');
    // One's own save beside it is no reason to refuse the form.
    await press(page, 'Every 45 minutes');
    await expect(savedMark(page)).toBeVisible();
    await press(page, 'Test and save');
    await expect(page.getByRole('button', { name: 'Change' })).toBeVisible();
    expect(sent.map((x) => x.read_folder).at(-1)).toBe('Mine');

    await press(page, 'Change');
    await page.getByLabel('Folder').fill('Mine again');
    await changedElsewhere(page, standin, { ...sent.at(-1), read_folder: 'Theirs' });
    await page.evaluate(() => window.readAnew());
    await press(page, 'Test and save');
    await expect(page.getByRole('alert')).toContainText('Someone else changed this');
    await expect(page.getByLabel('Folder')).toHaveValue('Mine again');
    expect((await (await page.request.get('/api/settings/mail')).json()).read_folder).toBe('Theirs');
  });

  test('a page drawn from what is held now is saved, though the panel was filled before somebody else’s change', async ({ page, standin }) => {
    const sent = saves(page, '/api/settings/mail');
    await formOn(page, "held('mail')");
    await board(page);
    await openTile(page, 'Log');
    await press(page, 'Change');
    await press(page, 'Every 45 minutes');
    await expect(savedMark(page)).toBeVisible();
    await press(page, 'Log');
    await changedElsewhere(page, standin, { ...sent.at(-1), read_folder: 'Theirs' });
    await page.evaluate(() => window.readAnew());
    await press(page, 'Change');
    await expect(page.getByLabel('Folder')).toHaveValue('Theirs');
    await page.getByLabel('Folder').fill('Mine');
    await press(page, 'Test and save');
    await expect(page.getByRole('button', { name: 'Change' })).toBeVisible();
    expect(sent.at(-1).read_folder).toBe('Mine');
  });

  test('a reply cut off half way is told as a server that can’t be reached', async ({ page }) => {
    await board(page);
    const told = await page.evaluate(async () => {
      const { api } = await window.appModule('api.js');
      const real = window.fetch;
      window.fetch = async () => new Response(new ReadableStream({ start: (c) => c.error(new DOMException('Fetch is aborted', 'AbortError')) }),
        { headers: { 'Content-Type': 'application/json' } });
      try { await api.put('/api/settings/mail', {}); return ''; } catch (e) { return `${e.message} ${e.unanswered}`; } finally { window.fetch = real; }
    });
    expect(told).toBe('Can’t reach the archive. Check your connection and try again. true');
  });

  test('a request that gets no answer does not hold up the saves after it for ever', async ({ page, expectError }) => {
    expectError(0, '/api/settings/mail');
    await page.clock.install();
    // The browser's own limit on a request does not go by the page's clock.
    await page.addInitScript(() => {
      AbortSignal.timeout = (ms) => { const it = new AbortController(); setTimeout(() => it.abort(), ms); return it.signal; };
    });
    let silent = true;
    await page.route('**/api/settings/mail', (route) => (silent ? undefined : route.fallback()));
    await page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
      contentType: 'text/javascript',
      body: `${IMPORTS}${plain('log').replace(/export const panel[\s\S]*/, '')}
        export const panel = { title: 'Log', fill: async (p) => { p.body.append(h('div', { class: 'sb-one' },
          parts.button('Add an instruction', () => { post('rules', () => new Promise(() => {})); }),
          parts.button('Every 45 minutes', () => saveNow(p, 'mail', (copy) => { copy.interval_minutes = 45; })))); } };`,
    }));
    const sent = saves(page, '/api/settings/mail');
    await board(page);
    await openTile(page, 'Log');
    // What it is made from is read first, and that read gets no answer.
    const asked = page.waitForRequest('**/api/settings/mail');
    await press(page, 'Every 45 minutes');
    await asked;
    await page.clock.fastForward(61_000);
    await expect(page.locator('.warn-line')).toBeVisible();
    expect(sent).toEqual([]);

    silent = false;
    await press(page, 'Add an instruction');
    await press(page, 'Every 45 minutes');
    // Longer than anything that is meant to take long.
    await page.clock.fastForward(181_000);
    await expect.poll(() => sent.length).toBe(1);
  });

  test('a field said to be missing is not marked any more once it is filled in and tried', async ({ page }) => {
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'Change');
    const folder = page.getByLabel('Folder');
    await folder.fill('');
    await press(page, 'Test and save');
    await expect(folder).toHaveAttribute('aria-invalid', 'true');
    await folder.fill('Refused');
    await press(page, 'Test and save');
    await expect(page.getByRole('alert')).toContainText('There is no such folder');
    await expect(folder).not.toHaveAttribute('aria-invalid', 'true');
  });

  test('a save without an answer is not said to be saved, and trying again does not make it twice', async ({ page, expectError }) => {
    expectError(0, '/api/settings/mail');
    expectError(409, '/api/settings/mail');
    let lose = true;
    await page.route('**/api/settings/mail', async (route) => {
      if (route.request().method() !== 'PUT' || !lose) return route.fallback();
      lose = false;
      await route.fetch();
      return route.abort();
    });
    await board(page);
    await openTile(page, 'Email');
    const was = await isOn(page);
    await forged(page).click();
    await expect(page.getByRole('alert')).toContainText('No answer came back');
    await expect(page.locator('.saved-mark.on')).toHaveCount(0);
    // It had landed after all.
    await press(page, 'Try again');
    await expect(page.getByRole('alert')).toContainText('Someone else changed this');
    await press(page, 'Reload');
    await expect.poll(() => isOn(page)).toBe(!was);
  });

  test('a save that fails once the panel is closed is told all the same', async ({ page, expectError }) => {
    expectError(422, '/api/settings/mail');
    let answer;
    const held = new Promise((resolve) => { answer = resolve; });
    await page.route('**/api/settings/mail', async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      await held;
      return route.fulfill({ status: 422, json: { error: 'not today' } });
    });
    await board(page);
    await openTile(page, 'Email');
    await forged(page).click();
    await page.keyboard.press('Escape');
    await onBoard(page);
    answer();
    await expect(page.getByRole('status').getByText(/^Not saved: Email\. Not today/i)).toBeAttached();
  });

  test('a switch pressed beside a half-typed form sends none of the form', async ({ page }) => {
    const sent = saves(page, '/api/settings/mail');
    await board(page);
    await openTile(page, 'Email');
    await halfTyped(page);
    // The form's page hides the switch; the press is the frame's to handle wherever the switch stands.
    await page.locator('.spanel [role="switch"]').evaluate((el) => el.click());
    await expect.poll(() => sent.length).toBe(1);
    expect(JSON.stringify(sent[0])).not.toContain('Half typed');
    await expect(page.getByLabel('Folder')).toHaveValue('Half typed');
  });

  test('words are saved on the way out, and a refused name keeps the panel open with it', async ({ page, expectError }) => {
    await board(page);
    await openTile(page, 'People');
    const name = page.getByRole('textbox', { name: 'Name' });
    await name.fill('Sam Example');
    await press(page, 'Close');
    await onBoard(page);
    const { users } = await (await page.request.get('/api/users')).json();
    expect(users.find((x) => x.id === 2).name).toBe('Sam Example');
    // What else shows the name is told, once, with the answer.
    const told = () => page.evaluate(() => window.followed);
    expect(await told()).toEqual(['Sam Example']);

    expectError(400, '/api/users/2');
    await openTile(page, 'People');
    await name.fill(' ');
    await press(page, 'Close');
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(name).toBeFocused();
    expect(await told()).toEqual(['Sam Example']);
    await at(page, '#/settings/users');
    // Told once: the next way out asks.
    await press(page, 'Close');
    await expect(question(page)).toBeVisible();
    await press(question(page), 'Leave');
    await onBoard(page);
  });

  test('a collection renamed and then a rule added are both saved, though they share a version', async ({ page }) => {
    await board(page);
    await openTile(page, 'Collections');
    await page.getByRole('textbox', { name: 'Name' }).fill('Renamed');
    await press(page, 'Add a rule');
    const all = async () => {
      const [a, b] = await Promise.all(['/api/collections', '/api/collection-rules'].map(async (path) => (await page.request.get(path)).json()));
      return [a.collections.some((x) => x.name === 'Renamed'), b.rules.some((x) => x.value === 'Bicycles')];
    };
    await expect.poll(all).toEqual([true, true]);
    await expect(page.locator('.spanel .notice')).toHaveCount(0);
  });

  test('a form that fails its test saves nothing until "Save anyway"; one that passes is saved and turns back', async ({ page }) => {
    const sent = saves(page, '/api/settings/mail');
    await board(page);
    await openTile(page, 'Email');
    await press(page, 'Change');
    const folder = page.getByLabel('Folder');
    await folder.fill('');
    await press(page, 'Test and save');
    await expect(page.getByRole('alert')).toHaveText('Name a folder.');
    await expect(folder).toBeFocused();

    // What begins with a name keeps it as it is; any other reason begins as a sentence does.
    await folder.fill('Relayed');
    await press(page, 'Test and save');
    await expect(page.getByRole('alert')).toHaveText('mail.example.com said no. Nothing is saved.');
    await folder.fill('Refused');
    await press(page, 'Test and save');
    await expect(page.getByRole('alert')).toHaveText('There is no such folder. Nothing is saved.');
    await expect(folder).toHaveValue('Refused');
    expect(sent).toEqual([]);

    await press(page, 'Save anyway');
    // Not that it is connected, which the test has just denied.
    await expect(page.locator('.result')).toHaveText('Saved.');
    await expect(page.getByRole('button', { name: 'Change' })).toBeFocused();
    expect(sent.map((x) => x.read_folder)).toEqual(['Refused']);
    await page.keyboard.press('Escape');
    await onBoard(page);
  });
});

test.describe('complete at once', () => {
  // The page's own requests are held here by name, and answered when the test says so.
  const hold = (page, ...names) => page.evaluate((all) => {
    window.held = Object.fromEntries(all.map((name) => { let free; const answer = new Promise((resolve) => { free = resolve; }); return [name, Object.assign(answer, { free })]; }));
  }, names);
  const free = (page, name, value) => page.evaluate(([n, v]) => { window.held[n].free(v); }, [name, value]);
  const area = (page, name, body) => page.route(new RegExp(`/js/settings/${name}\\.js$`), (route) => route.fulfill({ contentType: 'text/javascript', body: IMPORTS + body }));
  const told = (page, name) => page.locator(`[data-tile="${name}"]`);
  // Everything the board is made of has been read by then, so that only what a test holds is slow.
  const again = async (page) => {
    await page.evaluate(() => { location.hash = '#/settings'; });
    await expect(page.locator('.board')).toBeVisible();
  };
  const away = async (page) => {
    await board(page);
    await expect(page.locator('.tile.waiting')).toHaveCount(0);
    await page.evaluate(() => { location.hash = '#/trash'; });
    await expect(page.locator('.board')).toHaveCount(0);
  };
  const slowLog = (page) => area(page, 'log', `
    export const tile = { open: 'Open Log', load: () => window.held?.log ?? 'First', draw: (data) => [parts.tileHead('Log'), parts.quiet(data)] };
    export const panel = { title: 'Log', fill: async (p) => { p.body.append(h('div', { class: 'sb-one' }, parts.button('Save', () => p.changed('log')))); } };`);
  const places = (page) => page.locator('.tile').evaluateAll((all) => all.map((el) => { const r = el.getBoundingClientRect(); return [r.x, r.y, r.width, r.height].map(Math.round); }));

  test('the quick tiles are drawn together, whenever each has its answer', async ({ page }) => {
    const names = ['users', 'claude', 'collections', 'signin', 'ai'];
    for (const [i, name] of names.entries()) {
      await area(page, name, `export const tile = { open: 'Open', load: () => new Promise((resolve) => { setTimeout(resolve, ${i * 40}); }), draw: () => [parts.tileHead('${TITLES[name]}'), parts.quiet('Drawn')] };`);
    }
    await away(page);
    await page.evaluate((all) => {
      window.seen = new Set();
      const look = () => {
        if (document.querySelector('.board')) window.seen.add(all.filter((name) => document.querySelector(`[data-tile="${name}"]`).textContent.includes('Drawn')).length);
        requestAnimationFrame(look);
      };
      look();
    }, names);
    await again(page);
    await expect.poll(() => page.evaluate(() => window.seen.has(5))).toBe(true);
    expect(await page.evaluate(() => [...window.seen].filter((n) => n > 0))).toEqual([5]);
  });

  test('a slow tile holds up no other, stands with its name, and nothing moves when it comes', async ({ page }) => {
    await slowLog(page);
    await away(page);
    await hold(page, 'log');
    await again(page);
    await expect(told(page, 'claude')).toContainText('Drawn');
    await expect(told(page, 'log')).toHaveText('Log');
    const before = await places(page);
    await free(page, 'log', 'Late');
    await expect(told(page, 'log')).toContainText('Late');
    expect(await places(page)).toEqual(before);
  });

  test('on a phone a tile waits in the height it had last time, whoever else has signed in since', async ({ page }) => {
    test.skip(!isPhone(page), 'On a wider window the rows have the same height whatever is in them.');
    await area(page, 'users', `
      export const tile = { open: 'Open People', load: () => window.held?.users ?? 'First',
        draw: (data) => [parts.tileHead('People'), ...Array.from({ length: 14 }, () => parts.quiet(data))] };`);
    await away(page);
    await hold(page, 'users');
    await again(page);
    await expect(told(page, 'collections')).toContainText('Drawn');
    await expect(told(page, 'users')).toHaveText('People');
    const before = await places(page);
    await free(page, 'users', 'Late');
    await expect(told(page, 'users')).toContainText('Late');
    expect(await places(page)).toEqual(before);

    await page.evaluate(() => { location.hash = '#/trash'; });
    await expect(page.locator('.board')).toHaveCount(0);
    // Nothing of what the tiles say is kept, and somebody else's heights are not used.
    const keptAs = await page.evaluate(() => localStorage.getItem('archive-tiles'));
    expect(keptAs).toMatch(/^[\w{}[\]":,]+$/);
    expect(keptAs).not.toMatch(/People|Late|First/);
    await page.evaluate(() => {
      const all = JSON.parse(localStorage.getItem('archive-tiles'));
      localStorage.setItem('archive-tiles', JSON.stringify({ ...all, who: all.who + 1 }));
    });
    await hold(page, 'users');
    await again(page);
    await expect(told(page, 'collections')).toContainText('Drawn');
    expect((await told(page, 'users').boundingBox()).height).toBeLessThan(before[1][3]);
  });

  test('after a save a tile keeps what it showed until the new answer is there', async ({ page }) => {
    await slowLog(page);
    await board(page);
    await expect(told(page, 'log')).toContainText('First');
    await openTile(page, 'Log');
    await hold(page, 'log');
    await press(page, 'Save');
    await press(page, 'Close');
    await onBoard(page);
    await expect(told(page, 'log')).toHaveText('LogFirst');
    await free(page, 'log', 'Second');
    await expect(told(page, 'log')).toHaveText('LogSecond');
  });

  test('neither the line at the top nor a tile says that all is well before that is known', async ({ page }) => {
    await area(page, 'ai', `
      export const tile = { open: 'Open AI', draw: (data, { state }) => [parts.tileHead('AI'), parts.quiet(state.problem ? 'Stopped' : 'Working')] };`);
    await away(page);
    let answer;
    const held = new Promise((resolve) => { answer = resolve; });
    await page.route('**/api/health', async (route) => {
      await held;
      await route.fulfill({ json: { parts: [{ key: 'ai', title: 'AI', state: 'bad', summary: '' }], todo: [] } });
    });
    await again(page);
    // Of this one the health report says nothing, so it does not wait.
    await expect(told(page, 'account')).toContainText('Drawn');
    await expect(told(page, 'ai')).toHaveText('AI');
    await expect(page.locator('.health-line')).toBeHidden();
    answer();
    await expect(told(page, 'ai')).toContainText('Stopped');
    await expect(page.locator('.health-line')).toHaveText('The AI has stopped');
  });

  test('a panel shows its inside once all of it is there, and a spinner only when that takes long', async ({ page }) => {
    await area(page, 'log', `${plain('log').replace(/export const panel[\s\S]*/, '')}
      export const panel = { title: 'Log', fill: async (p) => { p.body.append(h('p', null, 'One half')); await window.held?.fill; p.body.append(h('p', null, 'The other')); } };`);
    await board(page);
    const inside = page.locator('.spanel .body');
    await hold(page, 'fill');
    await tile(page, 'Log').click({ position: { x: 14, y: 14 } });
    await expect(panel(page, 'Log')).toBeVisible();
    // It waits before it shows itself.
    expect(await page.locator('.filling .spinner').evaluate((el) => { const { animationName, animationDelay } = getComputedStyle(el); return parseFloat(animationDelay.split(', ')[animationName.split(', ').indexOf('fade-in')]); })).toBeGreaterThan(0);
    await expect(inside).toHaveText('One half');
    await expect(inside).toHaveCSS('opacity', '0');
    await free(page, 'fill');
    await expect(inside).toHaveText('One halfThe other');
    await expect(inside).toHaveCSS('opacity', '1');
    await expect(page.locator('.filling')).toHaveCount(0);
  });

  test('a panel sent on to something else while it fills shows that alone', async ({ page }) => {
    await area(page, 'log', `${plain('log').replace(/export const panel[\s\S]*/, '')}
      export const panel = { title: 'Log', fill: async (p, arg) => { await window.held[arg]; p.extra.append(arg); p.body.append(h('p', null, arg)); } };`);
    await board(page);
    for (const order of [['first', 'second'], ['second', 'first']]) {
      await hold(page, 'first', 'second');
      await page.evaluate(() => { location.hash = '#/settings/log/first'; });
      await expect(panel(page, 'Log')).toBeVisible();
      await page.evaluate(() => { location.hash = '#/settings/log/second'; });
      await at(page, '#/settings/log/second');
      for (const name of order) await free(page, name);
      await expect(page.locator('.spanel .filling')).toHaveCount(0);
      await expect(page.locator('.spanel .body')).toHaveText('second');
      await expect(page.locator('.spanel .head-extra')).toHaveText('second');
      await page.keyboard.press('Escape');
      await onBoard(page);
    }
  });
});

test.describe('something does not load', () => {
  test('a tile says so and still opens; a panel says why, and Try again fills it', async ({ page, expectError }) => {
    expectError(500, '/api/settings/mail');
    let broken = true;
    await page.route('**/api/settings/mail', (route) => (broken ? route.fulfill({ status: 500, json: { error: 'the disk is full' } }) : route.fallback()));
    await page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
      contentType: 'text/javascript',
      body: `${IMPORTS}${plain('log')}`.replace('draw:', "load: async () => { throw new Error('No'); }, draw:"),
    }));
    await board(page);
    await expect(page.locator('[data-tile="log"]')).toContainText('Didn’t load');
    await expect(page.locator('[data-tile="claude"]')).toContainText('Drawn');
    await openTile(page, 'Log');
    await expect(page.getByText('Inside')).toBeVisible();
    await page.keyboard.press('Escape');
    await onBoard(page);

    await openTile(page, 'Email');
    await expect(page.getByRole('alert')).toContainText(/the disk is full/i);
    broken = false;
    await press(page, 'Try again');
    await expect(page.getByRole('switch', { name: 'Turn away forged senders' })).toBeVisible();
  });
});

test('a turned page that does not load says why, and Try again draws it', async ({ page, expectError }) => {
  expectError(500, '/api/settings/ai');
  let broken = true;
  await page.route('**/api/settings/ai', (route) => (broken ? route.fulfill({ status: 500, json: { error: 'the disk is full' } }) : route.fallback()));
  await page.route(/\/js\/settings\/log\.js$/, (route) => route.fulfill({
    contentType: 'text/javascript',
    body: `${IMPORTS}${plain('log').replace(/export const panel[\s\S]*/, '')}
      export const panel = { title: 'Log', fill: async (p) => { p.body.append(h('div', { class: 'two' }, h('div', { class: 'side' },
        parts.button('Turn', () => p.turn('Log', async (el) => { el.append(h('p', null, 'Half of it')); await reads.ai(); return h('p', null, 'All of it'); }))))); } };`,
  }));
  await board(page);
  await openTile(page, 'Log');
  await press(page, 'Turn');
  await expect(page.getByRole('alert')).toContainText('The disk is full');
  await expect(page.getByText('Half of it')).toHaveCount(0);
  broken = false;
  await press(page, 'Try again');
  await expect(page.getByText('All of it')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await press(panel(page, 'Log'), 'Log');
  await expect(page.getByRole('button', { name: 'Turn' })).toBeVisible();
});

test.describe('the line at the top', () => {
  const health = (page, parts, todo) => page.route('**/api/health', (route) => route.fulfill({ json: { parts, todo } }));
  const line = (page) => page.locator('.health-line');
  const bad = (key, title) => ({ key, title, state: 'bad', summary: '' });

  test('counts places, not parts, and a problem comes before what is left to do', async ({ page }) => {
    await health(page, [bad('email', 'Email'), bad('confirmations', 'Email')], [{ title: 'Add a key', link: '#/settings/ai' }]);
    await board(page);
    await expect(line(page)).toHaveText('Email needs you');
    await page.unroute('**/api/health');
    await health(page, [bad('ai', 'AI'), bad('files', 'Opening files')], []);
    await page.evaluate(() => dispatchEvent(new Event('archive:me')));
    await expect(line(page)).toHaveText('2 things need you');
    await line(page).click();
    await expect(panel(page, 'How things stand')).toBeVisible();
    await at(page, '#/settings/overview');
    await page.keyboard.press('Escape');
    await onBoard(page);
    await expect(line(page)).toBeFocused();
  });

  test('says what is left to set up, and the bar’s own warning is not shown beside it', async ({ page }) => {
    await health(page, [], [{ title: 'Add a key', link: '#/settings/ai' }]);
    await page.route('**/api/me', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), warnings: [{ key: 'ai', title: 'The AI has stopped', link: '#/settings/ai' }] } });
    });
    await page.goto('/#/trash');
    await expect(page.locator('.top .health')).toBeVisible();
    await openPage(page, 'Settings');
    await expect(line(page)).toHaveText('1 thing left to set up');
    await expect(page.locator('.top .health')).toHaveCount(0);
  });
});

test.describe('who sees which tiles', () => {
  const tiles = (page) => page.locator('article[data-tile]').evaluateAll((all) => all.map((el) => el.dataset.tile).sort());
  const ALL = ['account', 'ai', 'claude', 'collections', 'email', 'filing', 'log', 'signin', 'theme', 'users'];
  // A session's limits are the server's to give; here they stand in what it says of the person.
  const as = (page, change) => page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: change(await response.json()) });
  });
  const without = (perm) => (me) => ({ ...me, perms: me.perms.filter((x) => x !== perm) });

  test('an admin has all ten, and without managing people all but People', async ({ page }) => {
    await board(page);
    expect(await tiles(page)).toEqual(ALL);
    await as(page, without('manage_users'));
    await page.reload();
    await expect(tile(page, 'Email')).toBeVisible();
    expect(await tiles(page)).toEqual(ALL.filter((x) => x !== 'users'));
  });

  test('someone who manages people only has theirs, and an area not theirs leads to the board', async ({ page }) => {
    await as(page, without('manage_settings'));
    await page.goto('/#/settings/ai');
    await expect(tile(page, 'People')).toBeVisible();
    await onBoard(page);
    expect(await tiles(page)).toEqual(['account', 'claude', 'theme', 'users']);
    await expect(page.locator('.health-line')).toHaveCount(0);
  });

  test.describe('who may only view', () => {
    test.use({ user: 'robin' });
    test('has You, Theme and Claude', async ({ page }) => {
      await page.goto('/#/settings/users');
      await expect(tile(page, 'You')).toBeVisible();
      await onBoard(page);
      expect(await tiles(page)).toEqual(['account', 'claude', 'theme']);
    });
  });

  for (const [how, limits, shown] of [['recovery link', { recovery: true }, ['account', 'signin', 'theme']], ['passkey link', { recovery: true, link_session: true }, ['account', 'theme']]]) {
    test(`by a ${how} an admin has ${shown.length} tiles and a note on what comes next`, async ({ page }) => {
      await as(page, (me) => ({ ...me, ...limits }));
      await page.goto('/#/settings');
      await expect(page.getByText('This link only opens your own settings.')).toBeVisible();
      expect(await tiles(page)).toEqual(shown);
    });
  }
});

test('Filing is put together from four modules, and one that has nothing yet leaves its part empty', async ({ page }) => {
  await page.route(/\/js\/settings\/(ask|attributes)\.js$/, (route) => route.fulfill({ contentType: 'text/javascript', body: 'export {};' }));
  await page.route(/\/js\/settings\/rules\.js$/, (route) => route.fulfill({ contentType: 'text/javascript', body: 'export const sheet = async (el, p, { arg }) => { el.append(`The sheet at ${arg}`); };' }));
  await page.goto('/#/settings/rules/7');
  await expect(panel(page, 'Filing')).toContainText('The sheet at 7');
  await expect(page.locator('.spanel .empty')).toHaveCount(0);
});
