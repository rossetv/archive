// The board with all ten real areas on it, over the made-up household Settings is looked at with. The frame is tested
// with made-up areas, and each area has a spec of its own.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, settled, tabKey } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });
test.use({ standinFlags: ['-board'] });

const ALL = ['email', 'users', 'account', 'theme', 'filing', 'claude', 'collections', 'signin', 'ai', 'log'];
const WITH_PANEL = ALL.filter((area) => area !== 'theme');

const dialog = (page) => page.locator('.spanel');
const tile = (page, area) => page.locator(`.tile.t-${area}`);
const door = (page, area) => tile(page, area).locator(':scope > .open');

// Every tile has been drawn, and nothing is still on its way in.
async function drawn(page) {
  await expect(page.locator('.board .tile')).not.toHaveCount(0);
  await expect(page.locator('.board .tile.waiting')).toHaveCount(0);
  await settled(page);
}
async function board(page) {
  await page.goto('/#/settings');
  await drawn(page);
}
// A panel shows nothing of its body until it is filled.
async function filled(page) {
  await expect(dialog(page)).toHaveCount(1);
  await expect.poll(() => dialog(page).locator('.spage, .sb-body').first().evaluate((el) => el.childElementCount)).toBeGreaterThan(0);
  await settled(page);
}
async function openAt(page, address) {
  await page.goto(address);
  await filled(page);
}

const json = async (page, standin, path) => (await page.request.get(path, { headers: { Cookie: `__Host-archive=${standin.info.alex.session}` } })).json();

/* ---------- addresses ---------- */

async function addresses(page, standin) {
  const [{ users }, { collections }, { rules }] = await Promise.all([
    json(page, standin, '/api/users'), json(page, standin, '/api/collections'), json(page, standin, '/api/rules')]);
  const sam = users.find((u) => u.name.startsWith('Sam'));
  const car = collections.find((c) => c.name === 'Car');
  const value = (label) => (panel) => panel.getByRole('textbox', { name: label });
  const has = (text) => (panel) => panel.getByText(text, { exact: true }).first();
  const role = (kind, name) => (panel) => panel.getByRole(kind, { name });
  return [
    ['overview', '.p-overview'], ['account', '.p-account', has('How you get in')], ['users', '.p-users'],
    ['collections', '.p-collections'], ['ai', '.p-ai'], ['email', '.p-email'], ['claude', '.p-claude'],
    ['signin', '.p-signin'], ['log', '.p-log'], ['rules', '.p-filing'], ['attributes', '.p-filing'], ['taxonomy', '.p-filing'],
    ['confirmations', '.p-email'],
    [`rules/${rules[0].id}`, '.p-filing', (panel) => panel.locator('li.open').getByRole('button', { name: 'Delete', exact: true })],
    ['attributes/amount', '.p-filing', value('Name of the detail'), 'Amount'],
    ['collections/1', '.p-collections', has('What goes where')],
    [`collections/in-${car.id}`, '.p-collections', (panel) => panel.getByRole('button', { name: /^Car,/, pressed: true })],
    [`users/${sam.id}`, '.p-users', value('Name'), sam.name],
    ['users/invite', '.p-users', role('textbox', 'Their email')],
    ['users/groups', '.p-users', role('textbox', 'Group name')],
  ];
}

const MAY = {
  alex: () => true,
  sam: (address) => !address.startsWith('users'),
  robin: (address) => ['account', 'claude'].includes(address),
};

for (const user of ['alex', 'sam', 'robin']) {
  test.describe(`saved links of ${user}`, () => {
    test.use({ user });

    test('every address opens its place, and one that may not be opened leads to the board', async ({ page, standin }) => {
      test.slow();
      for (const [address, panel, inside, holds] of await addresses(page, standin)) {
        await test.step(address, async () => {
          await page.goto('about:blank');
          await page.goto(`/#/settings/${address}`);
          if (!MAY[user](address)) {
            await expect(page.locator('.board'), address).toBeVisible();
            await expect(page, address).toHaveURL(/#\/settings$/);
            await expect(dialog(page), address).toHaveCount(0);
            return;
          }
          await expect(page.locator(panel), address).toBeVisible();
          if (!inside) return;
          if (holds) await expect(inside(page.locator(panel)), address).toHaveValue(holds);
          else await expect(inside(page.locator(panel)), address).toBeVisible();
        });
      }
    });
  });
}

/* ---------- who sees what ---------- */

test.describe('who may not see Medical', () => {
  test.use({ user: 'sam' });

  test('neither the board nor a panel tells of the Medical letter, its folder or what is in it', async ({ page, standin }) => {
    // The letter is there for someone who may see it, so that its absence here means something.
    const { letter } = await json(page, standin, '/api/settings/letter');
    expect(letter.title).toBe('Your test results');

    await board(page);
    const whole = page.locator('.board-wrap');
    await expect(tile(page, 'email')).toContainText('Electricity bill Dec 2026');
    await expect(whole).not.toContainText(/test results|Medical|Allotment|Example Clinic/);
    await expect(tile(page, 'collections').getByRole('button', { name: /documents$/ })).toHaveCount(3);
    for (const address of ['email', 'filing', 'collections']) {
      await openAt(page, `/#/settings/${address === 'filing' ? 'rules' : address}`);
      await expect(dialog(page), address).not.toContainText(/test results|Example Clinic|Allotment/);
    }
  });
});

test.describe('who may only view', () => {
  test.use({ user: 'robin' });

  test('has You, Claude and Theme, and no line about how things stand', async ({ page }) => {
    await board(page);
    await expect(page.locator('.board .tile')).toHaveCount(3);
    for (const area of ['account', 'claude', 'theme']) await expect(tile(page, area)).toBeVisible();
    await expect(page.locator('.health-line')).toHaveCount(0);
  });
});

test.describe('by a link that only mends a way in', () => {
  test.use({ user: null, ownStandin: true });
  const NOTE = 'This link only opens your own settings.';
  const only = async (page, areas) => {
    await drawn(page);
    await expect(page.locator('.board .tile')).toHaveCount(areas.length);
    for (const area of areas) await expect(tile(page, area)).toBeVisible();
    await expect(page.locator('.recovering-note')).toContainText(NOTE);
  };

  test('a recovery link gives You, Sign-in and Theme with the note', async ({ page, standin, expectError }) => {
    expectError(401, '/api/me');
    await page.goto((await standin.control('/link', { kind: 'recovery' })).url);
    await expect(page.locator('.p-account')).toBeVisible();
    await page.keyboard.press('Escape');
    await only(page, ['account', 'signin', 'theme']);
  });

  // A link session is made by the browser's passkey check, so the page is only told it is one.
  test('a passkey link gives You and Theme with the note', async ({ page, standin }) => {
    await page.route('**/api/me', async (route) => route.fulfill({ json: { ...(await (await route.fetch()).json()), recovery: true, link_session: true } }));
    await page.context().addCookies([{ name: '__Host-archive', value: standin.info.alex.session, url: standin.url, secure: true, httpOnly: true, sameSite: 'Lax' }]);
    await page.goto('/#/settings');
    await only(page, ['account', 'theme']);
  });
});

/* ---------- keyboard ---------- */

test('every tile opens, is moved through and closes by the keyboard, and the board is left as it was', async ({ page }) => {
  test.slow();
  await board(page);
  // A tile drawn anew replaces what is inside it.
  await page.locator('.board .tile > .inner').evaluateAll((all) => all.forEach((el) => { el.kept = true; }));
  const doors = [...WITH_PANEL.map((area) => [area, door(page, area)]), ['overview', page.locator('.health-line')]];
  for (const [area, opener] of doors) {
    await test.step(area, async () => {
      await opener.focus();
      await page.keyboard.press('Enter');
      await filled(page);
      const stops = await dialog(page).locator('button:visible, input:visible, select:visible, textarea:visible, summary:visible, a[href]:visible').count();
      // Once round, and past where it began.
      for (let i = 0; i < stops + 2; i++) {
        await page.keyboard.press(tabKey(page));
        expect(await dialog(page).evaluate((el) => el.contains(document.activeElement)), `${area}, Tab ${i + 1}`).toBe(true);
      }
      await page.keyboard.press('Escape');
      await expect(dialog(page), area).toHaveCount(0);
      await expect(opener, area).toBeFocused();
    });
  }
  const anew = await page.locator('.board .tile').evaluateAll((all) => all.filter((el) => !el.querySelector(':scope > .inner').kept).map((el) => el.dataset.tile));
  expect(anew).toEqual([]);
});

/* ---------- phone and light ---------- */

test('in light, nothing is wider than the window, and on a phone each panel fills it', async ({ page }) => {
  test.slow();
  await page.addInitScript(() => localStorage.setItem('archive-theme', 'light'));
  await board(page);
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
  await noSidewaysScroll(page);
  const { width, height } = page.viewportSize();
  for (const area of [...WITH_PANEL.map((a) => (a === 'filing' ? 'rules' : a)), 'overview']) {
    await test.step(area, async () => {
      await openAt(page, `/#/settings/${area}`);
      // What a strip scrolls sideways is within reach; anything else past the edge is cut off.
      const beyond = await dialog(page).evaluate((panel) => [...panel.querySelectorAll('*')].filter((el) => {
        const r = el.getBoundingClientRect();
        if (!r.width || (r.right <= innerWidth + 1 && r.left >= -1)) return false;
        for (let at = el.parentElement; at && at !== panel; at = at.parentElement) {
          if (/auto|scroll/.test(getComputedStyle(at).overflowX) || getComputedStyle(at).textOverflow === 'ellipsis') return false;
        }
        return getComputedStyle(el).visibility !== 'hidden' && !el.closest('.vh, [hidden]');
      }).map((el) => `${el.tagName}.${el.className}`));
      expect(beyond, area).toEqual([]);
      await noSidewaysScroll(page);
      if (width < 700) {
        const box = await dialog(page).boundingBox();
        expect([Math.round(box.x), Math.round(box.width), Math.round(box.y + box.height)], area).toEqual([0, width, height]);
      }
    });
  }
});

test('an open panel is placed anew when the window jumps between a phone’s width and a wide one', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s window does not change its width');
  await board(page);
  await openAt(page, '/#/settings/log');
  for (const [width, fills] of [[390, true], [1440, false], [390, true]]) {
    await page.setViewportSize({ width, height: 900 });
    await expect.poll(async () => Math.round((await dialog(page).boundingBox()).width) === width, `${width} wide`).toBe(fills);
  }
});

/* ---------- questions ---------- */

const isPhone = (page) => page.viewportSize().width < 700;
const asked = (page, name) => dialog(page).getByRole('group', { name });
const inPanel = (page, name) => dialog(page).getByRole('button', { name, exact: true });
const box = (page, name) => dialog(page).getByRole('textbox', { name });

// Each area that asks: how to get there with something typed, what is pressed, the question, and what was typed.
const QUESTIONS = [
  ['Email', 'email/mailbox', async (page) => {
    await box(page, 'Its incoming (IMAP) server').fill('imap.example.org');
  }, async (page, expectError) => {
    // Keeping it editing puts the form back as it was, so it is tried anew, and refused, each time.
    expectError(400, '/api/settings/mail/test');
    await inPanel(page, 'Test and save').click();
    await inPanel(page, 'Save anyway').click();
  }, 'Save without the password?', (page) => [box(page, 'Its incoming (IMAP) server'), 'imap.example.org']],
  ['People', 'users', async (page) => {
    await inPanel(page, 'Sam Okafor, Household, School').click();
  }, (page) => inPanel(page, 'Remove').click(), 'Remove Sam Okafor?', null],
  ['You', 'account', async (page) => {
    await inPanel(page, 'Change password').click();
    await dialog(page).getByLabel('New password').fill('a made up passphrase');
  }, (page) => inPanel(page, 'Sign out everywhere else').click(), 'Sign out everywhere else?', (page) => [dialog(page).getByLabel('New password'), 'a made up passphrase']],
  ['Claude', 'claude', async () => {}, (page) => inPanel(page, 'Disconnect Alex Rivera and Sam Okafor').click(), 'Who should Claude stop working for?', null],
  ['Collections', 'collections', async (page) => {
    await inPanel(page, 'Allotment, 0 documents').click();
    await box(page, 'What it is').fill('Seed catalogues');
  }, (page) => inPanel(page, 'Delete').click(), 'Delete Allotment?', (page) => [box(page, 'What it is'), 'Seed catalogues']],
  ['Filing', async (page, standin) => `attributes/${(await json(page, standin, '/api/attributes')).attributes.find((a) => a.name === 'Team').key}`, async (page) => {
    // On a phone the detail's page takes the place of everything that could be typed in without being saved.
    if (!isPhone(page)) await box(page, /^Tell Archive how to file/).fill('Keep receipts by month');
  }, (page) => inPanel(page, 'Delete').click(), 'Delete “Team”?', (page) => (isPhone(page) ? null : [box(page, /^Tell Archive how to file/), 'Keep receipts by month'])],
  ['Sign-in', 'signin/address', async (page) => {
    await box(page, 'Public address').fill('https://new.example.com');
  }, (page) => inPanel(page, 'Try it and move').click(), 'Move to a new address?', (page) => [box(page, 'Public address'), 'https://new.example.com']],
  ['AI', 'ai', async (page) => {
    await inPanel(page, 'Add the Anthropic key').click();
    await dialog(page).locator('input[type="password"]').fill('sk-made-up');
  }, (page) => inPanel(page, 'Remove the OpenAI key').click(), 'Remove the OpenAI key?', (page) => [dialog(page).locator('input[type="password"]'), 'sk-made-up']],
];

for (const [area, address, prepare, press, name, typed] of QUESTIONS) {
  test(`${area} asks inside the panel, and Esc or Enter leaves what was typed and changes nothing`, async ({ page, standin, expectError }) => {
    const changes = [];
    page.on('request', (r) => {
      const { pathname } = new URL(r.url());
      if (['PUT', 'PATCH', 'DELETE'].includes(r.method()) || (r.method() === 'POST' && !/\/test$/.test(pathname))) changes.push(`${r.method()} ${pathname}`);
    });
    await openAt(page, `/#/settings/${typeof address === 'string' ? address : await address(page, standin)}`);
    await prepare(page, expectError);
    for (const key of ['Escape', 'Enter']) {
      await press(page, expectError);
      const question = asked(page, name);
      await expect(question, key).toBeVisible();
      await expect(page.locator('.overlay, dialog[open]'), 'nothing over the panel').toHaveCount(0);
      await expect.poll(() => question.evaluate((el) => el.contains(document.activeElement)), { message: `focus, ${key}` }).toBe(true);
      await page.keyboard.press(key);
      await expect(question, key).toHaveCount(0);
      await expect(dialog(page), key).toHaveCount(1);
      const [field, value] = typed?.(page) ?? [];
      if (field) await expect(field, key).toHaveValue(value);
    }
    expect(changes).toEqual([]);
  });
}

/* ---------- history ---------- */

test('Back with something typed in the mailbox form asks, a second Back keeps it, and Forward opens Email again', async ({ page }) => {
  const phone = isPhone(page);
  const question = asked(page, 'Leave without saving?');
  const folder = box(page, 'Folder to read');
  await page.goto('/#/library');
  await page.evaluate(() => { location.hash = '#/settings'; });
  await drawn(page);
  await door(page, 'email').press('Enter');
  await filled(page);
  await inPanel(page, 'Change').click();
  await folder.fill('Kept');
  await page.evaluate(() => { history.back(); });
  await expect(question).toBeVisible();
  await expect(page).toHaveURL(/#\/settings\/email/);
  if (phone) {
    // The step the question stands on: Back on it means "Keep editing".
    await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(true);
    await page.evaluate(() => { history.back(); });
    await expect(question).toHaveCount(0);
    await expect(folder).toHaveValue('Kept');
    await page.evaluate(() => { history.back(); });
  }
  await question.getByRole('button', { name: 'Leave' }).click();
  await expect(dialog(page)).toHaveCount(0);
  await expect(page).toHaveURL(/#\/settings$/);
  await page.goForward();
  await filled(page);
  await expect(page.locator('.p-email')).toBeVisible();
  await expect(folder).toHaveCount(0);
});

/* ---------- styles stay in Settings ---------- */

// The place and look of everything on show.
const look = (page, root) => page.evaluate((sel) => {
  const WANTED = ['display', 'color', 'backgroundColor', 'backgroundImage', 'fontFamily', 'fontSize', 'fontWeight', 'fontStyle',
    'lineHeight', 'letterSpacing', 'textTransform', 'textAlign', 'margin', 'padding', 'border', 'borderRadius', 'boxShadow', 'opacity', 'transform'];
  const name = (el) => (el === document.body ? 'body' : `${name(el.parentElement)}>${el.localName}${[...el.classList].filter((c) => c !== 'fresh').slice(0, 1).map((c) => `.${c}`).join('')}`);
  return [...document.querySelector(sel).querySelectorAll('*')].flatMap((el) => {
    const r = el.getBoundingClientRect();
    if (!r.width || !r.height || el.closest('.toasts, #savepill, .spanel, .sb-scrim, .vh')) return [];
    const style = getComputedStyle(el);
    return [`${name(el)} ${[r.x, r.y, r.width, r.height].map(Math.round).join(',')} ${WANTED.map((p) => style[p]).join(';')}`];
  });
}, root);

// Its pictures are in, and two looks a moment apart are the same.
async function still(page, root = 'body') {
  // Those out of sight, such as further along a row, are not fetched until they are near, and take no room that could change.
  await expect.poll(() => page.evaluate(() => new Promise((done) => {
    const coming = [...document.images].filter((i) => !i.complete);
    if (!coming.length) { done(true); return; }
    const sight = new IntersectionObserver((all) => {
      sight.disconnect();
      done(!all.some((one) => one.isIntersecting));
    });
    coming.forEach((i) => sight.observe(i));
  }))).toBe(true);
  let last;
  await expect.poll(async () => {
    const before = last;
    // Before each look: on a slow machine something that starts to move only now can stand still from one look to the next.
    await settled(page);
    last = await look(page, root);
    return JSON.stringify(before) === JSON.stringify(last);
  }, { intervals: [300] }).toBe(true);
  return last;
}

const go = (page, hash) => page.evaluate((to) => { location.hash = to; }, hash);

async function library(page) {
  await go(page, '#/library');
  await expect(page.locator('.board-wrap')).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Electricity bill Dec 2026' }).first()).toBeVisible();
  return still(page);
}
async function reading(page, id) {
  await go(page, `#/doc/${id}`);
  await expect(page.getByRole('toolbar', { name: 'Document' })).toBeVisible();
  // The first page has come in full, past the soft picture that stands in for it.
  const first = page.locator('.slot').first();
  await expect(first.locator('.face > img:not(.page-soft)')).toBeVisible();
  await expect(first.locator('.page-wait, .page-soft')).toHaveCount(0);
  return still(page);
}

async function panels(page, areas) {
  for (const area of areas) {
    await go(page, `#/settings/${area}`);
    await filled(page);
    await expect(page.locator('.spanel')).toHaveCount(1);
  }
}

// A page takes its shape from its sizes or its picture, whichever comes first, and the two can round a pixel apart:
// a line whose top and height alone are that pixel off reads as the one before.
const withinAPixel = (now, before) => now.map((line, i) => {
  const box = /^(\S+ -?\d+,)(-?\d+)(,\d+,)(\d+)( .*)$/s;
  const [a, b] = [box.exec(line), box.exec(before[i] ?? '')];
  const same = a && b && [1, 3, 5].every((k) => a[k] === b[k]) && [2, 4].every((k) => Math.abs(a[k] - b[k]) <= 1);
  return same ? before[i] : line;
});

test('neither the Library nor a document looks any different after Settings', async ({ page, standin }) => {
  test.slow();
  const { documents } = await json(page, standin, '/api/documents?limit=1');
  const { id } = documents[0];
  await page.goto('/#/library');
  const before = { library: await library(page), document: await reading(page, id) };
  await go(page, '#/settings');
  await drawn(page);
  await panels(page, ['email', 'users', 'account', 'rules', 'claude', 'collections', 'signin', 'ai', 'log', 'overview']);
  expect(await library(page)).toEqual(before.library);
  expect(withinAPixel(await reading(page, id), before.document)).toEqual(before.document);
});

test('the board and its panels look the same after the rest of Archive as on a fresh load', async ({ page, standin }) => {
  test.slow();
  const { documents } = await json(page, standin, '/api/documents?limit=1');
  const all = async () => {
    await go(page, '#/settings');
    await drawn(page);
    const seen = { board: await still(page, '.board-wrap') };
    for (const area of ['email', 'rules', 'users']) {
      await panels(page, [area]);
      seen[area] = await still(page, '.sb-stage');
      await go(page, '#/settings');
      await expect(page.locator('.spanel')).toHaveCount(0);
    }
    return seen;
  };
  // Both drawings read the same date: past midnight "today 23:59" turns into an older, wider date. It is held at the
  // real now, as the server's times are real ones.
  await page.clock.setFixedTime(Date.now());
  await page.goto('/#/settings');
  const fresh = await all();
  await library(page);
  await reading(page, documents[0].id);
  for (const [hash, heading] of [['#/activity', 'Activity'], ['#/trash', 'Trash']]) {
    await go(page, hash);
    await expect(page.getByRole('heading', { name: heading, level: 1 })).toBeVisible();
    await still(page);
  }
  const after = await all();
  for (const key of Object.keys(fresh)) expect(after[key], key).toEqual(fresh[key]);
});

/* ---------- nothing jumps ---------- */

// Each run of text and each field on show, where it stands.
const shown = (page, root) => page.evaluate((sel) => {
  const at = (r) => `${Math.round(r.x)},${Math.round(r.y)}`;
  const out = [];
  const seen = (el) => el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && !el.closest('.vh');
  for (const base of document.querySelectorAll(sel)) {
    const walk = document.createTreeWalker(base, NodeFilter.SHOW_TEXT);
    for (let node = walk.nextNode(); node; node = walk.nextNode()) {
      const text = node.textContent.trim();
      if (!text || !seen(node.parentElement) || node.parentElement.closest('option, select')) continue;
      const range = document.createRange();
      range.selectNodeContents(node);
      const r = range.getBoundingClientRect();
      if (r.width) out.push(`"${text}" at ${at(r)}`);
    }
    for (const el of base.querySelectorAll('input, textarea, select, [role="switch"]')) {
      if (!seen(el)) continue;
      const value = el.matches('select') ? el.selectedOptions[0]?.textContent : el.value || el.getAttribute('aria-checked') || '';
      out.push(`${el.getAttribute('aria-label') || el.localName}=${JSON.stringify(value)} at ${at(el.getBoundingClientRect())}`);
    }
  }
  return out;
}, root);

// Holds the answer to one read back, and tells when the others have come.
async function holding(page, path) {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const out = new Set();
  let held = false;
  page.on('request', (r) => { if (r.url().includes('/api/') && new URL(r.url()).pathname !== path) out.add(r); });
  page.on('requestfinished', (r) => out.delete(r));
  page.on('requestfailed', (r) => out.delete(r));
  await page.route((url) => url.pathname === path, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    held = true;
    await gate;
    return route.fallback();
  });
  return {
    release,
    async rest() {
      await expect.poll(() => held, { message: `${path} asked for` }).toBe(true);
      await expect.poll(() => out.size, { message: `the reads beside ${path}` }).toBe(0);
    },
  };
}

// What a read that is slow leaves on show is there afterwards, saying the same, in the same place.
async function unmoved(page, root, slow, path) {
  let before;
  let last;
  await expect.poll(async () => {
    before = last;
    // A panel still growing can stand still between two looks where frames are slow to come.
    await settled(page);
    last = await shown(page, root);
    return JSON.stringify(before) === JSON.stringify(last);
  }, { intervals: [500] }).toBe(true);
  slow.release();
  await slow.rest();
  await expect.poll(() => page.locator('.board .tile.waiting').count()).toBe(0);
  await settled(page);
  await expect.poll(async () => {
    const after = await shown(page, root);
    const named = (x) => x.slice(0, x.lastIndexOf(' at '));
    return last.filter((x) => !after.includes(x)).map((x) => `${x}, then ${after.filter((y) => named(y) === named(x)).map((y) => y.slice(y.lastIndexOf(' at ') + 4)).join(' and ') || 'gone'}`);
  }, { message: `after ${path}` }).toEqual([]);
}

// The reads something makes, but for who is signed in, without which there is nothing at all.
function reads(page) {
  const paths = new Set();
  page.on('request', (r) => {
    const { pathname } = new URL(r.url());
    if (r.method() === 'GET' && pathname.startsWith('/api/') && pathname !== '/api/me') paths.add(pathname);
  });
  return paths;
}

test('a slow read holds up no tile but its own, and nothing shown changes or moves when it comes', async ({ page, context }) => {
  test.slow();
  const made = reads(page);
  await board(page);
  expect(made.size).toBeGreaterThan(5);
  for (const path of made) {
    await test.step(path, async () => {
      const one = await context.newPage();
      const slow = await holding(one, path);
      await one.goto('/#/settings');
      await slow.rest();
      // Past the longest a tile waits for how things stand.
      await expect.poll(() => one.locator('.board .tile:not(.waiting)').count()).toBeGreaterThan(5);
      await unmoved(one, '.board-wrap', slow, path);
      await one.unrouteAll({ behavior: 'ignoreErrors' });
      await one.close();
    });
  }
});

for (const area of ['email', 'users', 'account', 'filing', 'claude', 'collections', 'signin', 'ai', 'log']) {
  test(`${area}: a slow read leaves nothing in the panel to change or move when it comes`, async ({ page, context }) => {
    test.slow();
    await board(page);
    const made = reads(page);
    await door(page, area).press('Enter');
    await filled(page);
    // For what is asked once the panel is up.
    await page.waitForTimeout(500);
    for (const path of made) {
      await test.step(path, async () => {
        const one = await context.newPage();
        await board(one);
        const slow = await holding(one, path);
        await door(one, area).press('Enter');
        await slow.rest();
        await settled(one);
        await unmoved(one, '.spanel', slow, path);
        await one.unrouteAll({ behavior: 'ignoreErrors' });
        await one.close();
      });
    }
  });
}

/* ---------- long titles, and a slow link ---------- */

test('what Claude did to documents with long titles stays on its tile, below the name', async ({ page }) => {
  await page.route('**/api/connector', async (route) => {
    const told = await (await route.fetch()).json();
    const what = ['Changed the collection of Vehicle excise duty reminder for the family estate car', 'Changed the tags of Annual home insurance renewal schedule and policy 2026'];
    return route.fulfill({ json: { ...told, activity: what.map((x) => ({ ...told.activity[0], what: x })) } });
  });
  for (const viewport of [page.viewportSize(), { width: 1440, height: 900 }, { width: 1280, height: 800 }]) {
    const size = `${viewport.width}x${viewport.height}`;
    await page.setViewportSize(viewport);
    await board(page);
    await expect(tile(page, 'claude').locator('.art-bubble')).toHaveCount(2);
    const out = await tile(page, 'claude').evaluate((el) => {
      const [top, bottom] = [el.querySelector('header').getBoundingClientRect().bottom, el.getBoundingClientRect().bottom];
      return [...el.querySelectorAll('.art-face.art-claude, .art-bubble, .art-bubble *')].map((x) => [x.textContent, x.getBoundingClientRect()])
        .filter(([, r]) => r.top < top || r.bottom > bottom).map(([text]) => text);
    });
    expect(out, size).toEqual([]);
    // Cut short for the eye alone.
    await expect(tile(page, 'claude'), size).toContainText('Annual home insurance renewal schedule and policy 2026');
  }
});

test('what is on a tile travels into its panel when the reads take 150ms, also when it is pressed twice', async ({ page }) => {
  let gate = null;
  let held = 0;
  await page.route((url) => url.pathname.startsWith('/api/'), async (route) => {
    if (gate && route.request().method() === 'GET') {
      held += 1;
      await gate;
    }
    return route.fallback();
  });
  await page.clock.install();
  await board(page);
  await page.evaluate(() => {
    window.flown = [];
    new MutationObserver((all) => all.forEach((m) => m.addedNodes.forEach((el) => {
      if (el.classList?.contains('flying')) window.flown.push(el.dataset.fly);
    }))).observe(document.body, { subtree: true, childList: true });
  });
  for (const [area, what] of [['email', 'letterbox'], ['users', 'face-1'], ['collections', 'folder-1']]) {
    await test.step(area, async () => {
      let release;
      held = 0;
      gate = new Promise((resolve) => { release = resolve; });
      // From here the page's clock goes only as told, however busy the machine is.
      await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000));
      await door(page, area).press('Enter');
      await expect.poll(() => held).toBeGreaterThan(0);
      await door(page, area).press('Enter');
      await page.clock.runFor(150);
      gate = null;
      release();
      await expect.poll(() => page.evaluate(() => window.flown)).toContain(what);
      await page.clock.resume();
      await filled(page);
      await page.keyboard.press('Escape');
      await expect(dialog(page)).toHaveCount(0);
      await settled(page);
    });
  }
});

test('an instruction added on the tile can be asked of the filed documents, with its cost and nothing started', async ({ page, standin }) => {
  await board(page);
  const filing = tile(page, 'filing');
  const field = filing.getByRole('textbox', { name: 'Tell Archive how to file' });
  await field.fill('Garden: Tag garden club papers.');
  await field.press('Enter');
  const also = filing.getByRole('button', { name: /^Also the \d+ filed\?$/ });
  await filing.getByRole('button', { name: 'Undo' }).focus();
  await page.keyboard.press(tabKey(page));
  await expect(also).toBeFocused();
  await also.press('Enter');
  const question = dialog(page).getByRole('group', { name: /^Check the \d+ documents already filed\?$/ });
  await expect(question.getByRole('status')).toContainText(/about \$|less than|cost isn’t known/i);
  await expect(question.getByRole('button', { name: 'Start' })).toBeEnabled();
  await expect(question).toBeInViewport();
  expect((await json(page, standin, '/api/reprocess')).runs).toEqual([]);
});

test('in a very large window the board grows, and a panel still starts on its tile and fills its own place', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no such window');
  await page.setViewportSize({ width: 2560, height: 1440 });
  await board(page);
  const width = async () => (await page.locator('.board').boundingBox()).width;
  expect(await width()).toBeGreaterThan(1600);

  // Where the panel stands as it begins to grow, read off the screen at the animation's first moment.
  await page.evaluate(() => {
    const { animate } = Element.prototype;
    Element.prototype.animate = function held(...args) {
      const running = animate.apply(this, args);
      if (this.matches('.spanel') && !window.began) {
        running.pause();
        running.currentTime = 0;
        window.began = this.getBoundingClientRect().toJSON();
        // In the same moment: a tile being pressed is a little smaller.
        window.tile = document.querySelector('.tile.t-email').getBoundingClientRect().toJSON();
        running.play();
      }
      return running;
    };
  });
  await door(page, 'email').press('Enter');
  await filled(page);
  const { began, from } = await page.evaluate(() => ({ began: window.began, from: window.tile }));
  for (const side of ['x', 'y', 'width', 'height']) expect(Math.abs(began[side] - from[side]), side).toBeLessThan(2);

  const panel = await dialog(page).boundingBox();
  const inside = await dialog(page).locator(':scope > .content').boundingBox();
  expect(panel.width).toBeGreaterThan(1400);
  for (const side of ['x', 'y', 'width', 'height']) expect(Math.abs(inside[side] - panel[side]), side).toBeLessThan(2);

  await page.keyboard.press('Escape');
  await expect(dialog(page)).toHaveCount(0);
  await page.setViewportSize({ width: 1440, height: 900 });
  expect(await width()).toBe(1240);
});
