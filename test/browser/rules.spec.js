const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });

const PATH = '/#/settings/rules';

async function open(page) {
  await page.goto(PATH);
  await expect(page.getByRole('heading', { level: 1, name: 'Classification rules' })).toBeVisible();
}

const rulesOf = async (page) => (await page.request.get('/api/rules')).json();
const texts = async (page) => (await rulesOf(page)).rules.map((r) => r.text);
const nameOf = (text) => text.split(':')[0];

// Every default is named, so the names on screen are the order on screen.
const shown = (page) => page.locator('.rules-list .rule-say b');
const bar = (page) => page.getByRole('region', { name: 'Unsaved changes' });
const edit = (page, n) => page.getByRole('button', { name: new RegExp(`^Edit instruction ${n}: `) });
const field = (page, n) => page.getByRole('textbox', { name: `Instruction ${n}`, exact: true });
const arrow = (page, n, way) => page.getByRole('button', { name: `Move instruction ${n} ${way}` });
const putBack = (page) => page.getByRole('button', { name: 'Put back a default' });
const box = (page) => page.getByRole('textbox', { name: 'What should the AI do with your documents?' });

// Stored at once, at the top of the list.
async function addAsWritten(page, text) {
  await box(page).fill(text);
  await page.getByRole('button', { name: 'Add as written' }).click();
  await expect(page.locator('.rules-list .rule').first()).toHaveAttribute('data-row', text);
}

// A phone shows a rule's buttons only once it is open.
async function remove(page, n) {
  await edit(page, n).click();
  await page.getByRole('button', { name: `Delete instruction ${n}` }).click();
}

async function save(page) {
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await expect(bar(page)).toHaveCount(0);
}

// The box stands above the list, which a low window leaves below its foot.
const toList = (page) => page.locator('.rules-list').evaluate((el) => el.scrollIntoView({ block: 'start', behavior: 'instant' }));
const scrolledTo = (page) => page.evaluate(() => scrollY);

const middle = async (locator) => {
  const box = await locator.boundingBox();
  return { x: box.x + box.width / 2, y: box.y + box.height / 2, top: box.y, bottom: box.y + box.height };
};

// Presses the handle of the row at from and holds the pointer where that row lies over the one at to.
async function dragTo(page, from, to) {
  const rows = page.locator('.rules-list .rule');
  const grip = await middle(rows.nth(from).locator('.grip'));
  const source = await middle(rows.nth(from));
  const target = await middle(rows.nth(to));
  await page.mouse.move(grip.x, grip.y);
  await page.mouse.down();
  await page.mouse.move(grip.x, grip.y + (to > from ? target.bottom - source.bottom : target.top - source.top), { steps: 5 });
}

async function drag(page, from, to) {
  await dragTo(page, from, to);
  await page.mouse.up();
}

const moved = (list, from, to) => {
  const next = [...list];
  next.splice(to, 0, ...next.splice(from, 1));
  return next;
};

test.describe('a saved change', () => {
  test.use({ ownStandin: true });

  test('defaults edited and deleted stay so after a reload, and only the missing originals are put back', async ({ page }) => {
    await open(page);
    const { defaults } = await rulesOf(page);
    const names = defaults.map(nameOf);
    const edited = `${defaults[1]} Also for the made-up garden club.`;
    await edit(page, 2).click();
    await field(page, 2).fill(edited);
    await field(page, 2).press('Enter');
    await remove(page, 3);
    await remove(page, 1);
    await save(page);
    await page.reload();
    const left = [edited, ...defaults.slice(3)];
    await expect(shown(page)).toHaveText(left.map(nameOf));
    expect(await texts(page)).toEqual(left);

    await putBack(page).click();
    await expect(page.getByRole('menuitem')).toHaveText([names[0], names[1], names[2], 'All 3']);
    await page.getByRole('menuitem', { name: names[2] }).click();
    await expect(shown(page)).toHaveText([...left.map(nameOf), names[2]]);
    await putBack(page).click();
    await page.getByRole('menuitem', { name: 'All 2' }).click();
    await expect(putBack(page)).toHaveCount(0);
    await save(page);
    expect(await texts(page)).toEqual([...left, defaults[2], defaults[0], defaults[1]]);
  });

  test('a rule dragged by its handle stays where it was dropped, and Escape puts it back', async ({ page }) => {
    // Tall enough for every row, so that no drop comes near an edge that scrolls.
    await page.setViewportSize({ width: page.viewportSize().width, height: 1600 });
    await open(page);
    let order = (await rulesOf(page)).defaults.map(nameOf);
    await dragTo(page, 0, 3);
    await page.keyboard.press('Escape');
    await page.mouse.up();
    await expect(shown(page)).toHaveText(order);
    await expect(bar(page)).toHaveCount(0);

    for (const [from, to] of [[0, 1], [3, 2], [0, 3]]) {
      await drag(page, from, to);
      order = moved(order, from, to);
      await expect(shown(page)).toHaveText(order);
    }
    await save(page);
    await page.reload();
    await expect(shown(page)).toHaveText(order);
  });

  test('a list emptied says so after a reload, and takes every default back at once', async ({ page }) => {
    await open(page);
    const { defaults } = await rulesOf(page);
    for (let i = 0; i < defaults.length; i += 1) await remove(page, 1);
    const none = page.getByText('None yet. The AI files documents by its own judgement.');
    await expect(none).toBeVisible();
    await save(page);
    await page.reload();
    await expect(none).toBeVisible();
    expect(await texts(page)).toEqual([]);
    await putBack(page).click();
    await page.getByRole('menuitem', { name: `All ${defaults.length}` }).click();
    await expect(shown(page)).toHaveText(defaults.map(nameOf));
    await expect(putBack(page)).toHaveCount(0);
  });
});

// A tablet is wide enough for a laptop's rows, and is touched all the same.
for (const { device, size, off } of [{ device: 'phone', off: 0 }, { device: 'tablet', size: { width: 820, height: 700 }, off: 16 }]) {
  test(`on a ${device}, a rule dragged by a finger moves while the page stays still`, async ({ page }, testInfo) => {
    test.skip(testInfo.project.name !== 'chromium-phone', 'only Chromium can be sent touches, and only a phone has a finger');
    if (size) await page.setViewportSize(size);
    await open(page);
    const names = (await rulesOf(page)).defaults.map(nameOf);
    // Room to scroll, or a page that followed the finger could not show it.
    expect(await page.evaluate(() => document.documentElement.scrollHeight - innerHeight)).toBeGreaterThan(100);
    const rows = page.locator('.rules-list .rule');
    await toList(page);
    const start = await scrolledTo(page);
    const handle = await middle(rows.nth(3).locator('.grip'));
    const grip = { x: handle.x + off, y: handle.y + off };
    const words = await rows.nth(3).locator('.rule-say').boundingBox();
    expect(await page.evaluate(([x, y]) => document.elementFromPoint(x, y).closest('.rule-say') !== null, [words.x + 1, words.y + 1])).toBe(true);
    const by = (await middle(rows.nth(1))).top - (await middle(rows.nth(3))).top;
    const cdp = await page.context().newCDPSession(page);
    const touch = (type, y) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: y === undefined ? [] : [{ x: grip.x, y, id: 1 }] });
    // Upwards, which is the way a finger scrolls a page that is at its top.
    await touch('touchStart', grip.y);
    for (let i = 1; i <= 8; i += 1) await touch('touchMove', grip.y + (by * i) / 8);
    await touch('touchEnd');
    await expect(shown(page)).toHaveText(moved(names, 3, 1));
    expect(await scrolledTo(page)).toBe(start);
  });
}

test('a rule held at the bottom edge scrolls the page and lands below what was in view', async ({ page }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  // More instructions than fit.
  await page.route('**/api/rules', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    const more = [1, 2, 3, 4].map((i) => ({ id: `made-up-${i}`, text: `Made-up ${i}: an invented rule.` }));
    await route.fulfill({ response: res, json: { ...body, rules: [...body.rules, ...more] } });
  });
  await open(page);
  await expect(shown(page)).toHaveCount((await rulesOf(page)).defaults.length + 4);
  const names = await shown(page).allTextContents();
  await toList(page);
  await expect(shown(page).last()).not.toBeInViewport();
  const grip = await middle(page.locator('.rules-list .grip').first());
  await page.mouse.move(grip.x, grip.y);
  await page.mouse.down();
  await page.mouse.move(grip.x, 495, { steps: 5 });
  await expect.poll(() => page.evaluate(() => Math.ceil(scrollY + innerHeight) >= document.documentElement.scrollHeight)).toBe(true);
  await page.mouse.up();
  await expect(shown(page)).toHaveText(moved(names, 0, names.length - 1));
});

// Lets the page draw this many frames, which is when a drag scrolls.
const frames = (page, n) => page.evaluate((count) => new Promise((done) => {
  let left = count;
  const next = () => (left-- ? requestAnimationFrame(next) : done());
  next();
}), n);

for (const { edge, way } of [{ edge: 'bottom', way: 1 }, { edge: 'top', way: -1 }]) {
  test(`a rule picked up near the ${edge} edge scrolls the page only once it is moved that way`, async ({ page }) => {
    await page.route('**/api/rules', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      const rules = Array.from({ length: body.max }, (_, i) => ({ id: `made-up-${i}`, text: `Made-up rule ${i + 1}.` }));
      await route.fulfill({ response: res, json: { ...body, rules } });
    });
    await open(page);
    const words = page.locator('.rules-list .two-lines');
    await expect(words).toHaveCount(40);
    const order = await words.allTextContents();
    const handle = page.locator('.rules-list .grip').nth(20);
    // Puts its handle well inside the edge's zone, clear of the app's bar and a phone's nav.
    const y = way > 0 ? page.viewportSize().height - 90 : 90;
    await handle.evaluate((el, at) => {
      const box = el.getBoundingClientRect();
      scrollBy({ top: box.y + box.height / 2 - at, behavior: 'instant' });
    }, y);
    const grip = await middle(handle);
    const start = await page.evaluate(() => scrollY);

    await page.mouse.move(grip.x, grip.y);
    await page.mouse.down();
    await page.mouse.move(grip.x, grip.y - way * 6);
    await frames(page, 20);
    expect(await page.evaluate(() => scrollY)).toBe(start);
    await page.mouse.up();
    await expect(words).toHaveText(order);

    await page.mouse.move(grip.x, grip.y);
    await page.mouse.down();
    await page.mouse.move(grip.x, grip.y + way * 6);
    await expect.poll(() => page.evaluate((from) => scrollY - from, start).then((by) => by * way)).toBeGreaterThan(50);
    await page.keyboard.press('Escape');
    await page.mouse.up();
  });
}

test('a rule held at an edge scrolls the page as fast on a slow screen as on a quick one', async ({ page }) => {
  await page.setViewportSize({ width: page.viewportSize().width, height: 500 });
  await open(page);
  await toList(page);
  const from = await scrolledTo(page);
  const grip = await middle(page.locator('.rules-list .grip').first());
  // Frames are drawn only when asked for, each as long after the last as the test says.
  await page.evaluate(() => {
    let waiting = new Map();
    let id = 0;
    let now = performance.now();
    window.requestAnimationFrame = (f) => { waiting.set(++id, f); return id; };
    window.cancelAnimationFrame = (n) => waiting.delete(n);
    window.draw = (count, ms) => {
      for (let i = 0; i < count; i += 1) {
        const due = waiting;
        waiting = new Map();
        now += ms;
        due.forEach((f) => f(now));
      }
    };
  });
  const scrolled = async (count, ms) => {
    // A press straight after the page has been scrolled back can be lost on a busy machine.
    await expect(async () => {
      await page.mouse.up();
      await page.mouse.move(grip.x, grip.y);
      await page.mouse.down();
      await page.mouse.move(grip.x, 470, { steps: 3 });
      await expect(page.locator('.sorting .dragged')).toHaveCount(1, { timeout: 200 });
    }).toPass();
    const by = await page.evaluate(([n, each]) => {
      window.draw(2, each);
      const start = scrollY;
      window.draw(n, each);
      return scrollY - start;
    }, [count, ms]);
    await page.keyboard.press('Escape');
    await page.mouse.up();
    await page.evaluate((top) => scrollTo({ top, behavior: 'instant' }), from);
    return by;
  };
  const slow = await scrolled(6, 50);
  const quick = await scrolled(36, 300 / 36);
  expect(slow).toBeGreaterThan(100);
  expect(Math.abs(slow - quick)).toBeLessThanOrEqual(2);
});

test('a rule lifted with a mouse hides the rows beneath it', async ({ page }) => {
  await open(page);
  await dragTo(page, 0, 3);
  // A colour with no alpha.
  await expect(page.locator('.rules-list .rule').first()).toHaveCSS('background-color', /^rgb\(\d+, \d+, \d+\)$/);
  await page.keyboard.press('Escape');
  await page.mouse.up();
});

test('the arrows move a rule by keyboard, and the keyboard goes with it', async ({ page }, testInfo) => {
  await open(page);
  const { defaults } = await rulesOf(page);
  const last = defaults.length;
  await edit(page, last).click();
  await expect(arrow(page, last, 'down')).toBeDisabled();
  await edit(page, 1).click();
  await expect(arrow(page, 1, 'up')).toBeDisabled();

  const up = await arrow(page, 1, 'up').boundingBox();
  const down = await arrow(page, 1, 'down').boundingBox();
  if (testInfo.project.name.endsWith('phone')) {
    const words = await field(page, 1).boundingBox();
    expect(down.y).toBe(up.y);
    expect(down.x).toBeGreaterThanOrEqual(up.x + up.width);
    expect(up.y).toBeGreaterThanOrEqual(words.y + words.height);
  } else {
    expect(down.x).toBe(up.x);
    expect(down.y).toBeGreaterThanOrEqual(up.y + up.height);
  }

  await arrow(page, 1, 'down').press('Enter');
  await expect(arrow(page, 2, 'down')).toBeFocused();
  await expect(field(page, 2)).toHaveValue(defaults[0]);
  // At the end of the list the arrow that was pressed is off, so the other takes the keyboard.
  await edit(page, last - 1).click();
  await arrow(page, last - 1, 'down').press('Enter');
  await expect(arrow(page, last, 'up')).toBeFocused();
});

test('each arrow is the one a click in its middle reaches', async ({ page }) => {
  await open(page);
  const { defaults } = await rulesOf(page);
  await toList(page);
  await edit(page, 2).click();
  const start = await scrolledTo(page);
  await arrow(page, 2, 'down').click();
  await expect(field(page, 3)).toHaveValue(defaults[1]);
  await arrow(page, 3, 'up').click();
  await expect(field(page, 2)).toHaveValue(defaults[1]);
  // Arrows that were already clear do not move the page.
  expect(await scrolledTo(page)).toBe(start);
});

// The right edge is the one that faces the button beside it.
const clickRightEdge = async (page, n, way) => {
  const box = await arrow(page, n, way).boundingBox();
  await page.mouse.click(box.x + box.width - 1, box.y + box.height / 2);
};

test("a click near an arrow's edge is that arrow's", async ({ page }, testInfo) => {
  test.skip(!testInfo.project.name.endsWith('laptop'), 'a mouse');
  await open(page);
  const { defaults } = await rulesOf(page);
  await edit(page, 2).click();
  await clickRightEdge(page, 2, 'down');
  await expect(field(page, 3)).toHaveValue(defaults[1]);
  await clickRightEdge(page, 3, 'up');
  await expect(field(page, 2)).toHaveValue(defaults[1]);
  await expect(page.locator('.rules-list .rule')).toHaveCount(defaults.length);
});

// Fails unless the control is wholly between the app's bar and the save bar, and is what a tap on it reaches.
async function expectClear(control) {
  await expect.poll(() => control.evaluate((el) => {
    const box = el.getBoundingClientRect();
    const x = box.x + box.width / 2;
    const reaches = (y) => el.contains(document.elementFromPoint(x, y));
    const head = document.querySelector('.top').getBoundingClientRect();
    const save = document.querySelector('.savebar:not(.leaving)');
    return box.top >= head.bottom && box.bottom <= (save ? save.offsetTop : innerHeight)
      && reaches(box.y + 2) && reaches(box.y + box.height / 2) && reaches(box.bottom - 2);
  })).toBe(true);
}

for (const by of ['tap', 'key']) {
  test(`a rule moved by ${by} keeps both its arrows clear of the bars`, async ({ page }, testInfo) => {
    test.skip(by === 'tap' && !testInfo.project.name.endsWith('phone'), 'a finger');
    await page.setViewportSize({ width: 390, height: by === 'tap' ? 664 : 844 });
    await open(page);
    const last = (await rulesOf(page)).defaults.length;
    await edit(page, 1).click();
    let at = 1;
    for (const way of ['down', 'up']) {
      for (let i = 1; i < last; i += 1) {
        if (by === 'tap') await arrow(page, at, way).tap();
        else if (at === 1) await arrow(page, at, way).press('Enter');
        else await page.keyboard.press('Enter');
        at += way === 'down' ? 1 : -1;
        await expectClear(arrow(page, at, 'up'));
        await expectClear(arrow(page, at, 'down'));
      }
    }
  });
}

test('a rule deleted by key leaves the next delete button clear of the save bar', async ({ page }, testInfo) => {
  test.skip(!testInfo.project.name.endsWith('laptop'), 'a phone shows no delete button on a closed row');
  await page.setViewportSize({ width: 1440, height: 500 });
  await open(page);
  const button = page.getByRole('button', { name: 'Delete instruction 3' });
  // Low enough that the bar, not there yet, will appear over it.
  await button.evaluate((el) => {
    scrollBy({ top: el.getBoundingClientRect().bottom - innerHeight + 30, behavior: 'instant' });
    el.focus({ preventScroll: true });
  });
  await page.keyboard.press('Enter');
  await expect(bar(page)).toBeVisible();
  await expectClear(button);
});

test('what can be put back follows the words as they are typed', async ({ page }) => {
  await open(page);
  const { defaults } = await rulesOf(page);
  const names = defaults.map(nameOf);
  await remove(page, 4);
  await edit(page, 3).click();
  await field(page, 3).press('End');
  await page.keyboard.type(' Too.');
  await expect(field(page, 3)).toBeFocused();
  await putBack(page).click();
  await expect(page.getByRole('menuitem')).toHaveText([names[2], names[3], 'All 2']);
  await page.keyboard.press('Escape');

  await field(page, 3).fill(defaults[2]);
  await putBack(page).click();
  await expect(page.getByRole('menuitem')).toHaveText([names[3]]);
});

test('the button to put a default back comes and goes while the rule is open', async ({ page }) => {
  await open(page);
  const { defaults } = await rulesOf(page);
  await edit(page, 3).click();
  const box = field(page, 3);
  await box.evaluate((el) => el.setSelectionRange(2, 2));
  await page.keyboard.type('x');
  await expect(putBack(page)).toBeVisible();
  await expect(box).toBeFocused();
  expect(await box.evaluate((el) => el.selectionStart)).toBe(3);
  await page.keyboard.press('Backspace');
  await expect(box).toHaveValue(defaults[2]);
  await expect(putBack(page)).toHaveCount(0);
  await expect(box).toBeFocused();
});

test('a closed rule shows two lines with its name in bold, and the open one the exact text', async ({ page }) => {
  const rest = 'anything about the made-up allotment goes with the garden papers, unless it names a person. '.repeat(4).trim();
  const long = `Allotment: ${rest}`;
  await page.route('**/api/rules', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    await route.fulfill({ response: res, json: { ...body, rules: [{ id: body.rules[0].id, text: long }] } });
  });
  await open(page);
  const closed = edit(page, 1);
  await expect(closed).toHaveAccessibleName(`Edit instruction 1: Allotment ${rest}`);
  await expect(closed.locator('b')).toHaveText('Allotment');
  await expect(closed.locator('b')).toHaveCSS('font-weight', '600');
  const lines = await closed.locator('.two-lines').evaluate((el) => ({
    shown: Math.round(el.clientHeight / parseFloat(getComputedStyle(el).lineHeight)),
    cut: el.scrollHeight > el.clientHeight,
  }));
  expect(lines).toEqual({ shown: 2, cut: true });
  await closed.click();
  await expect(field(page, 1)).toHaveValue(long);
});

test('putting a default back does not go past the most there can be', async ({ page }) => {
  await page.route('**/api/rules', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    const rules = Array.from({ length: body.max - 1 }, (_, i) => ({ id: `made-up-${i}`, text: `Made-up rule ${i + 1}.` }));
    await route.fulfill({ response: res, json: { ...body, rules } });
  });
  await open(page);
  const { max, defaults } = await rulesOf(page);
  await putBack(page).click();
  // There is room for one, so all of them are not on offer.
  await expect(page.getByRole('menuitem')).toHaveText(defaults.map(nameOf));
  await page.getByRole('menuitem', { name: nameOf(defaults[0]) }).click();
  await expect(page.locator('.rules-list .rule-say')).toHaveCount(max);
  await expect(putBack(page)).toBeDisabled();
});

test('undoing a merge leaves the removed instruction under the one it was merged with, whatever moved since', async ({ page }) => {
  const [a, b, c] = (await texts(page)).slice(0, 3);
  const pair = { id: '1-2', texts: [a, b], quotes: [a, b], reason: 'They disagree.', note: '', rewrite: ['', ''], merged: 'Merged: made-up words.', same: false, kept: false, question: '', answers: [], said: '' };
  await page.route('**/api/rule-advice?*', (route) => route.fulfill({ json: { ready: true, advice: [], pairs: [pair] } }));
  await open(page);
  await page.getByRole('button', { name: 'Clashes with instruction 2' }).click();
  await page.getByRole('button', { name: 'Merge into one instruction' }).click();
  // The one that stood below the removed one now goes above the merged one.
  await edit(page, 2).click();
  await arrow(page, 2, 'up').click();
  await page.getByRole('button', { name: 'Undo' }).click();
  for (const [i, text] of [c, a, b].entries()) await expect(page.locator('.rules-list .rule').nth(i)).toHaveAttribute('data-row', text);
});

test('undoing a merge puts the removed instruction above what stood below it, though the one above it moved down', async ({ page }) => {
  const [a, b, c, d] = (await texts(page)).slice(0, 4);
  const pair = { id: '1-3', texts: [a, c], quotes: [a, c], reason: 'They disagree.', note: '', rewrite: ['', ''], merged: 'Merged: made-up words.', same: false, kept: false, question: '', answers: [], said: '' };
  await page.route('**/api/rule-advice?*', (route) => route.fulfill({ json: { ready: true, advice: [], pairs: [pair] } }));
  await open(page);
  await page.getByRole('button', { name: 'Clashes with instruction 3' }).click();
  await page.getByRole('button', { name: 'Merge into one instruction' }).click();
  await edit(page, 2).click();
  await arrow(page, 2, 'down').click();
  await page.getByRole('button', { name: 'Undo' }).click();
  for (const [i, text] of [a, c, d, b].entries()) await expect(page.locator('.rules-list .rule').nth(i)).toHaveAttribute('data-row', text);
});

test.describe("the AI's advice", () => {
  test.use({ ownStandin: true });

  const REMIND = 'Bills: Remind me before a bill is due.';
  const rows = (page) => page.locator('.rules-list .rule');
  const line = (row, words) => row.getByRole('button', { name: words });
  const ai = (standin, mode) => standin.control('/ai', { mode });

  // The checks the page has asked for.
  function checksOf(page) {
    const texts = [];
    page.on('request', (r) => { if (r.url().endsWith('/api/rule-advice/check')) texts.push(r.postDataJSON().text); });
    return texts;
  }

  const rowOf = (page, text) => page.locator(`.rules-list .rule[data-row="${text}"]`);

  // Adds text as an instruction of its own, at the top of the list, and gives its row.
  async function add(page, text) {
    await addAsWritten(page, text);
    return rows(page).first();
  }

  test("a rule that can't work is marked and opened after its save, and the suggestion taken needs no new check", async ({ page }) => {
    const checks = checksOf(page);
    await open(page);
    const row = await add(page, REMIND);
    await expect(line(row, 'Can’t work')).toHaveAttribute('aria-expanded', 'true');
    await expect(row).toHaveClass(/has-bad/);
    await expect(row.getByText('Archive can’t send reminders.', { exact: false })).toBeVisible();

    await row.getByRole('button', { name: 'Use this instruction' }).click();
    await expect(row.locator('.rule-say')).toContainText('write it in the note');
    await expect(row).not.toHaveClass(/has-bad/);
    await expect(line(row, 'Can’t work')).toHaveCount(0);
    await expect(row.locator('.rule-say')).toBeFocused();
    await save(page);
    await expect(row.getByText('This instruction looks good')).toBeVisible();
    expect(checks).toEqual([REMIND]);
  });

  test('a rule kept as it is loses its colour, also after a reload, and can still be opened', async ({ page }) => {
    await open(page);
    let row = await add(page, 'Identifier: Add the policy number as an identifier.');
    await expect(row).toHaveClass(/has-warn/);
    await row.getByRole('button', { name: 'Keep mine' }).click();
    await expect(line(row, 'You kept this instruction as it is')).toBeFocused();
    await expect(row).not.toHaveClass(/has-warn/);

    await page.reload();
    row = rows(page).first();
    await line(row, 'You kept this instruction as it is').click();
    await expect(line(row, 'Could be better')).toHaveAttribute('aria-expanded', 'true');
    await expect(row.getByRole('button', { name: 'Use this instruction' })).toBeVisible();
    await expect(row.getByRole('button', { name: 'Keep mine' })).toHaveCount(0);
  });

  test('with the AI not answering the rule is saved and not judged, and only Try again asks again', async ({ page, standin }) => {
    const checks = checksOf(page);
    await open(page);
    await ai(standin, 'error500');
    let row = await add(page, REMIND);
    await expect(row.getByText('Saved, but not checked: the AI didn’t answer.')).toBeVisible();
    await expect(row).not.toHaveClass(/has-/);

    await ai(standin, 'ok');
    const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
    await page.reload();
    await read;
    row = rows(page).first();
    await expect(row.getByRole('button', { name: 'Try again' })).toBeVisible();
    expect(checks).toEqual([REMIND]);
    await row.getByRole('button', { name: 'Try again' }).click();
    await expect(line(row, 'Can’t work')).toBeVisible();
  });

  test('a check that fails after the page was left is not sent again on the way back', async ({ page, standin }) => {
    const checks = checksOf(page);
    await open(page);
    await ai(standin, 'hang');
    const row = await add(page, REMIND);
    await expect(row.getByText('Checking this instruction…')).toBeVisible();
    await page.evaluate(() => { location.hash = '#/settings'; });
    await expect(page.getByRole('heading', { level: 1, name: 'Classification rules' })).toHaveCount(0);
    const answered = page.waitForResponse((r) => r.url().endsWith('/api/rule-advice/check'));
    await ai(standin, 'error500');
    await (await answered).finished();

    const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
    await page.evaluate((to) => { location.hash = to; }, PATH.slice(1));
    await read;
    await expect(rows(page).first().getByText('Saved, but not checked: the AI didn’t answer.')).toBeVisible();
    expect(checks).toEqual([REMIND]);
    await ai(standin, 'ok');
    await rows(page).first().getByRole('button', { name: 'Try again' }).click();
    await expect(line(rows(page).first(), 'Can’t work')).toBeVisible();
    expect(checks).toEqual([REMIND, REMIND]);
  });

  test('with a refused key the rule says so and nothing is asked until Try again, which recovers', async ({ page, standin }) => {
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    await ai(standin, 'badkey');
    expect((await page.request.post('/api/settings/ai/test', { headers, data: { provider: 'openai' } })).ok()).toBe(true);
    const { version, rules } = await rulesOf(page);
    const OTHER = 'Identifier: Add the policy number as an identifier.';
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, { text: OTHER }] } })).ok()).toBe(true);
    const checks = checksOf(page);
    await open(page);
    let row = await add(page, REMIND);
    const refused = 'Saved, but not checked: the AI key can’t be used. Replace it in Settings, AI providers.';
    await expect(row.getByText(refused)).toBeVisible();
    await expect(row.getByRole('link', { name: 'Settings, AI providers' })).toHaveAttribute('href', '#/settings/ai');

    const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
    await page.reload();
    await read;
    row = rows(page).first();
    // The list names the fault too.
    await expect(row.getByText(refused)).toBeVisible();
    await expect(row.getByRole('button', { name: 'Try again' })).toBeVisible();
    await expect(page.getByText('no AI is set up')).toHaveCount(0);
    expect(checks).toEqual([]);

    await ai(standin, 'ok');
    await row.getByRole('button', { name: 'Try again' }).click();
    await expect(line(row, 'Can’t work')).toBeVisible();
    await expect(line(rowOf(page, OTHER), 'Could be better')).toBeVisible();
    expect(checks).toEqual([REMIND, OTHER]);
  });

  test('a clash goes once one of its rules is put right, without a reload', async ({ page, standin }) => {
    const CLASH = 'Titles: Write titles in capitals.';
    const { version, rules } = await rulesOf(page);
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, { text: CLASH }, { text: 'Never use capitals in a title.' }] } })).ok()).toBe(true);
    await open(page);
    const row = rows(page).nth(rules.length);
    await expect(line(row, /Clashes with instruction/)).toBeVisible();

    const n = rules.length + 2;
    await edit(page, n).click();
    await field(page, n).fill('Titles: Start each title with a capital.');
    await field(page, n).press('Enter');
    await save(page);
    await expect(line(row, /Clashes with instruction/)).toHaveCount(0);
    await expect(row).not.toHaveClass(/has-clash/);
  });

  test('Keep mine pressed while a warning is being rechecked stands when the answer lands', async ({ page, standin }) => {
    const WARNED = 'Identifier: Add the policy number as an identifier.';
    const { version, rules } = await rulesOf(page);
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, { text: WARNED }] } })).ok()).toBe(true);
    // Checked once, so that the page holds a warning, which is then due again.
    await open(page);
    await expect(line(rows(page).nth(rules.length), 'Could be better')).toBeVisible();
    await page.route('**/api/rule-advice?*', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      const advice = body.advice.map((a) => (a.text === WARNED ? { ...a, due: true } : a));
      await route.fulfill({ response: res, json: { ...body, advice } });
    });
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/rule-advice/check', async (route) => {
      await held;
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), reason: 'A newer reason.' } });
    });
    const asked = page.waitForRequest((r) => r.url().endsWith('/api/rule-advice/check'));
    await page.reload();
    await asked;
    const row = rows(page).nth(rules.length);
    await line(row, 'Could be better').click();
    await row.getByRole('button', { name: 'Keep mine' }).click();
    await expect(line(row, 'You kept this instruction as it is')).toBeVisible();

    const answered = page.waitForResponse((r) => r.url().endsWith('/api/rule-advice/check'));
    release();
    await (await answered).finished();
    // Opening it shows the new reason, so the answer has been taken in.
    await line(row, 'You kept this instruction as it is').click();
    await expect(row.getByText('A newer reason.').last()).toBeVisible();
    await expect(row).not.toHaveClass(/has-warn/);
    await expect(row.getByRole('button', { name: 'Keep mine' })).toHaveCount(0);
    await expect(page.getByRole('status').filter({ hasText: 'Could be better' })).toHaveCount(0);
  });

  test('a rule never checked is checked on opening the page, and moving it asks nothing', async ({ page, standin }) => {
    const { version, rules } = await rulesOf(page);
    const put = await page.request.put('/api/rules', { headers: { 'X-Archive': '1', Origin: new URL(standin.url).origin }, data: { version, rules: [...rules, { text: REMIND }] } });
    expect(put.ok()).toBe(true);
    const checks = checksOf(page);
    await open(page);
    const n = rules.length + 1;
    // Nobody saved it here, so it stays closed.
    await expect(line(rows(page).last(), 'Can’t work')).toHaveAttribute('aria-expanded', 'false');

    await edit(page, n).click();
    await arrow(page, n, 'up').click();
    await field(page, n - 1).press('Enter');
    const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
    await save(page);
    await read;
    await expect(line(rows(page).nth(n - 2), 'Can’t work')).toBeVisible();
    expect(checks).toEqual([REMIND]);
  });

  test('an old verdict whose redoing failed stays in view and can be tried again', async ({ page }) => {
    const [text] = await texts(page);
    await page.route('**/api/rule-advice?*', (route) => route.fulfill({
      json: { ready: true, advice: [{ text, verdict: 'broken', reason: 'An old reason.', failed: true }], pairs: [] },
    }));
    const checks = checksOf(page);
    await open(page);
    const row = rows(page).first();
    await line(row, 'Can’t work').click();
    await expect(row.getByText('An old reason.')).toBeVisible();
    expect(checks).toEqual([]);
    await row.getByRole('button', { name: 'Try again' }).click();
    await expect(row.getByText('This instruction looks good')).toBeVisible();
    await expect(row).not.toHaveClass(/has-bad/);
    expect(checks).toEqual([text]);
  });

  test('an answer that arrives after the rule was edited shows only when its words are back', async ({ page, standin }) => {
    await open(page);
    await ai(standin, 'hang');
    const row = await add(page, REMIND);
    await expect(row.getByText('Checking this instruction…')).toBeVisible();
    const n = 1;
    await edit(page, n).click();
    await field(page, n).fill('Bills: Put the due date in the note.');
    const answered = page.waitForResponse((r) => r.url().endsWith('/api/rule-advice/check'));
    await ai(standin, 'ok');
    await (await answered).finished();
    // The verdict is announced once it is in.
    await expect(page.getByRole('status').filter({ hasText: 'Can’t work' })).toHaveCount(1);
    await expect(line(row, 'Can’t work')).toHaveCount(0);
    await expect(row).not.toHaveClass(/has-bad/);

    await field(page, n).fill(REMIND);
    await expect(line(row, 'Can’t work')).toBeVisible();
    await expect(row).toHaveClass(/has-bad/);
  });

  test('Try again by key draws no ring round the line that waits, and the keyboard stays with the rule', async ({ page, standin }) => {
    await open(page);
    await ai(standin, 'error500');
    const row = await add(page, REMIND);
    // The first check has to have failed before the AI is made to hang.
    await expect(row.getByRole('button', { name: 'Try again' })).toBeVisible();
    await ai(standin, 'hang');
    await row.getByRole('button', { name: 'Try again' }).press('Enter');
    await expect(row.getByText('Checking this instruction…')).toBeVisible();
    const waiting = row.locator('.body > [tabindex="-1"]').first();
    await expect(waiting).toBeFocused();
    await expect(waiting).toHaveCSS('outline-style', 'none');
  });

  test('a finished line that holds the keyboard after Try again shows it', async ({ page, standin }) => {
    await open(page);
    await ai(standin, 'error500');
    const row = await add(page, 'Garden: Tag garden club papers.');
    await expect(row.getByRole('button', { name: 'Try again' })).toBeVisible();
    await ai(standin, 'ok');
    await row.getByRole('button', { name: 'Try again' }).press('Enter');
    await expect(row.getByText('This instruction looks good')).toBeVisible();
    const finished = row.locator('.body > [tabindex="-1"]').first();
    await expect(finished).toBeFocused();
    await expect(finished).not.toHaveCSS('outline-style', 'none');
  });

  test('Try again on a rule still waiting its turn sends its check only once', async ({ page }) => {
    const older = (await texts(page)).slice(0, 3);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    // The three older rules are being checked, and the one saved failed before its turn came.
    await page.route('**/api/rule-advice?*', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      const advice = body.advice.map((a) => {
        if (a.text === REMIND) return { text: REMIND, verdict: '', failed: true };
        return older.includes(a.text) ? { text: a.text, verdict: '', due: true } : a;
      });
      await route.fulfill({ response: res, json: { ...body, advice } });
    });
    await page.route('**/api/rule-advice/check', async (route) => {
      const { text } = route.request().postDataJSON();
      if (text !== REMIND) await held;
      await route.fulfill({ json: { text, verdict: 'works' } });
    });
    const checks = checksOf(page);
    await open(page);
    const row = await add(page, REMIND);
    await row.getByRole('button', { name: 'Try again' }).click();
    await expect(row.getByText('This instruction looks good')).toBeVisible();
    release();
    await expect(page.locator('.adv-line .spinner')).toHaveCount(0);
    expect(checks.filter((t) => t === REMIND)).toHaveLength(1);
  });

  test('a rule with no verdict says Not checked yet, and one just saved waits for its turn', async ({ page, standin }) => {
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    const { version, rules } = await rulesOf(page);
    const more = ['one', 'two', 'three', 'four', 'five'].map((n) => ({ text: `Garden: Tag garden club papers as ${n}.` }));
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, ...more] } })).ok()).toBe(true);
    await ai(standin, 'hang');
    await open(page);
    const at = (i) => rows(page).nth(rules.length + i);
    for (const i of [0, 1, 2]) await expect(at(i).getByText('Checking this instruction…')).toBeVisible();
    for (const i of [3, 4]) await expect(at(i).getByText('Not checked yet')).toBeVisible();
    // A shipped rule comes with its verdict.
    await expect(rows(page).first().locator('.adv-line')).toHaveCount(0);
    // Three checks still run, so this one is queued.
    const added = await add(page, REMIND);
    await expect(added.getByText('Checking this instruction…')).toBeVisible();
    await ai(standin, 'ok');
    await expect(line(added, 'Can’t work')).toBeVisible();
  });

  test('a check that never reached the AI is asked once more when the AI answers again, and no more', async ({ page }) => {
    const three = (await texts(page)).slice(0, 3);
    await page.route('**/api/rule-advice?*', (route) => route.fulfill({
      json: { ready: false, not_working: true, advice: three.map((text) => ({ text, verdict: '', due: true })), pairs: [] },
    }));
    await page.route('**/api/rule-advice/check', (route) => {
      const { text } = route.request().postDataJSON();
      route.fulfill({ json: text === three[0] ? { text, verdict: '', due: true, failed: true } : { text, verdict: 'works' } });
    });
    const checks = checksOf(page);
    await open(page);
    const retry = (i) => rows(page).nth(i).getByRole('button', { name: 'Try again' });
    await retry(0).click();
    await expect(retry(0)).toBeVisible();
    // Its answer brings the others that are due, this one among them.
    await retry(1).click();
    await expect.poll(() => checks.filter((t) => t === three[0]).length).toBe(2);
    await expect(retry(0)).toBeVisible();
    expect(checks.filter((t) => t === three[0])).toHaveLength(2);
    expect(checks).toHaveLength(4);
  });

  test('a rule whose check stays busy says so and offers Try again', async ({ page, expectError }) => {
    await page.clock.install();
    let tries = 0;
    await page.route('**/api/rule-advice/check', (route) => {
      tries += 1;
      return tries > 4 ? route.continue() : route.fulfill({ status: 429, json: { busy: true } });
    });
    for (let i = 0; i < 4; i += 1) expectError(429, '/api/rule-advice/check');
    await open(page);
    const row = await add(page, REMIND);
    const busy = row.getByText('Saved, but not checked: Archive is busy.');
    // Each try waits before the next.
    await expect.poll(async () => { await page.clock.runFor(2000); return busy.count(); }).toBe(1);
    expect(tries).toBe(4);
    await row.getByRole('button', { name: 'Try again' }).click();
    await expect(line(row, 'Can’t work')).toBeVisible();
  });

  test('a rule that worked stays quiet when its recheck fails', async ({ page }) => {
    const [before, due] = await texts(page);
    await page.route('**/api/rule-advice?*', (route) => route.fulfill({
      json: { ready: true, advice: [{ text: before, verdict: 'works', failed: true }, { text: due, verdict: 'works', due: true }], pairs: [] },
    }));
    await page.route('**/api/rule-advice/check', (route) => route.fulfill({ json: { text: due, verdict: 'works', due: true, failed: true } }));
    const answered = page.waitForResponse((r) => r.url().endsWith('/api/rule-advice/check'));
    await open(page);
    await (await answered).finished();
    await expect(page.locator('.adv-line')).toHaveCount(0);
    await expect(page.getByRole('status').filter({ hasText: 'not checked' })).toHaveCount(0);
  });

  test('a stale warning offers Try again while the AI refuses, and says why not when none is set', async ({ page }) => {
    const four = (await texts(page)).slice(0, 4);
    const stale = { text: four[3], verdict: 'improve', reason: 'An old reason.', due: true };
    let list;
    await page.route('**/api/rule-advice?*', (route) => route.fulfill({ json: list }));
    await page.route('**/api/rule-advice/check', (route) => {
      const { text } = route.request().postDataJSON();
      route.fulfill({ json: { text, verdict: '', due: true, failed: true, fault: 'key' } });
    });
    const row = rows(page).nth(3);
    const retry = row.getByRole('button', { name: 'Try again' });
    const reopen = async (answer) => {
      list = { ...answer, pairs: [] };
      await page.goto('about:blank');
      await open(page);
      await line(row, 'Could be better').click();
    };
    await reopen({ ready: false, not_working: true, advice: [stale] });
    await expect(retry).toBeVisible();
    // Refused during this visit, with this rule still waiting its turn.
    await reopen({ ready: true, advice: [...four.slice(0, 3).map((text) => ({ text, verdict: '', due: true })), stale] });
    await expect(retry).toBeVisible();
    await reopen({ ready: false, not_working: false, advice: [stale] });
    await expect(row.getByText('Not checked again: no AI is set up.')).toBeVisible();
    await expect(row.getByRole('link', { name: 'Settings, AI providers' })).toHaveAttribute('href', '#/settings/ai');
    await expect(retry).toHaveCount(0);
  });

  test('with no AI set up, only a rule just saved says it was not checked', async ({ page, standin }) => {
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    const { version, rules } = await rulesOf(page);
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, { text: 'Garden: Tag garden club papers.' }] } })).ok()).toBe(true);
    await page.route('**/api/rule-advice?*', async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), ready: false } });
    });
    await open(page);
    const older = rowOf(page, 'Garden: Tag garden club papers.');
    await expect(older.getByText('Not checked yet')).toBeVisible();
    const added = await add(page, REMIND);
    await expect(added.getByText('Saved, but not checked: no AI is set up.', { exact: false })).toBeVisible();
    await expect(older.getByText('Not checked yet')).toBeVisible();

    await page.reload();
    await expect(rows(page).first().getByText('Not checked yet')).toBeVisible();
    await expect(page.getByText('no AI is set up')).toHaveCount(0);
  });

  test('a default put back with no AI set up is not said to look good before it is compared', async ({ page, standin }) => {
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    const { version, rules } = await rulesOf(page);
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules.slice(1), { text: 'Garden: Tag garden club papers.' }] } })).ok()).toBe(true);
    await page.route('**/api/rule-advice?*', async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), ready: false } });
    });
    await open(page);
    await putBack(page).click();
    await page.getByRole('menuitem', { name: nameOf(rules[0].text) }).click();
    await save(page);
    const back = rowOf(page, rules[0].text);
    await expect(back.locator('.adv-line')).toHaveText('Not checked yet');
  });

  test('a second save during a check keeps both rules just saved',async ({ page, standin }) => {
    await open(page);
    await ai(standin, 'hang');
    await add(page, 'Garden: Tag garden club papers.');
    const first = rowOf(page, 'Garden: Tag garden club papers.');
    await expect(first.getByText('Checking this instruction…')).toBeVisible();
    await add(page, 'Boat: Tag boat papers.');
    const second = rowOf(page, 'Boat: Tag boat papers.');
    await ai(standin, 'ok');
    for (const row of [first, second]) await expect(row.getByText('This instruction looks good')).toBeVisible();
  });

  test('a verdict that lands late opens nothing over advice already open', async ({ page, standin }) => {
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    const { version, rules } = await rulesOf(page);
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, { text: 'Identifier: Add the policy number as an identifier.' }] } })).ok()).toBe(true);
    await open(page);
    const warned = line(rowOf(page, 'Identifier: Add the policy number as an identifier.'), 'Could be better');
    await expect(warned).toBeVisible();
    await ai(standin, 'hang');
    const row = await add(page, REMIND);
    await warned.click();
    await ai(standin, 'ok');
    await expect(line(row, 'Can’t work')).toHaveAttribute('aria-expanded', 'false');
    await expect(warned).toHaveAttribute('aria-expanded', 'true');
  });

  test('opening a page announces nothing, and a rule just saved is announced by its number', async ({ page, standin }) => {
    await page.addInitScript(() => {
      window.said = [];
      new MutationObserver((changes) => changes.forEach((c) => {
        if (c.target.getAttribute?.('role') === 'status') c.addedNodes.forEach((n) => window.said.push(n.textContent));
      })).observe(document, { childList: true, subtree: true });
    });
    const said = () => page.evaluate(() => window.said.join('\n'));
    const headers = { 'X-Archive': '1', Origin: new URL(standin.url).origin };
    const { version, rules } = await rulesOf(page);
    expect((await page.request.put('/api/rules', { headers, data: { version, rules: [...rules, { text: 'Identifier: Add the policy number as an identifier.' }] } })).ok()).toBe(true);
    await open(page);
    await expect(line(rows(page).last(), 'Could be better')).toBeVisible();
    expect(await said()).toBe('');

    await add(page, REMIND);
    await expect.poll(said).toContain('Instruction 1: Can’t work.');
    expect(await said()).toContain('Checking instruction 1…');
  });

  test('an account out of credit is named, with where to test it again', async ({ page }) => {
    await page.route('**/api/rule-advice/check', (route) => route.fulfill({
      json: { text: REMIND, verdict: '', due: true, failed: true, fault: 'billing' },
    }));
    await open(page);
    const row = await add(page, REMIND);
    await expect(row.getByText('Saved, but not checked: the AI account is out of credit. Add credit, then press Test in Settings, AI providers.')).toBeVisible();
    await expect(row.getByRole('link', { name: 'Settings, AI providers' })).toHaveAttribute('href', '#/settings/ai');
  });
});

for (const address of ['attributes', 'taxonomy']) {
  test(`the old address ${address} opens the page at its attributes`, async ({ page }) => {
    await page.goto(`/#/settings/${address}`);
    await expect(page.getByRole('heading', { level: 1, name: 'Classification rules' })).toBeVisible();
    await expect(page.locator('.rules-list .rule').first()).toBeAttached();
    await expect(page.locator('#attributes .sgroup-h')).toBeInViewport();
    await expect(page).toHaveURL(/#\/settings\/attributes$/);
  });
}

test('the two entries of the settings list only move the view, and typed words stay', async ({ page }, testInfo) => {
  test.skip(!testInfo.project.name.endsWith('laptop'), 'a phone shows no list beside the page');
  await open(page);
  await edit(page, 1).click();
  await field(page, 1).fill('Words not saved yet.');
  const list = page.getByRole('navigation', { name: 'Settings' });
  await list.getByRole('link', { name: 'Attributes' }).click();
  await expect(list.getByRole('link', { name: 'Attributes' })).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#attributes .sgroup-h')).toBeInViewport();
  await expect(page).toHaveURL(/#\/settings\/attributes$/);
  await list.getByRole('link', { name: 'Classification rules' }).click();
  await expect(page).toHaveURL(/#\/settings\/rules$/);
  await expect(field(page, 1)).toHaveValue('Words not saved yet.');
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test.describe('on a household of its own', () => {
  test.use({ ownStandin: true });

  const offerFiled = (page) => page.getByRole('button', { name: /filed ones? too$/ });

  test('an attribute switched on leaves words typed and not saved as they are', async ({ page }) => {
    await open(page);
    await edit(page, 1).click();
    await field(page, 1).fill('Words not saved yet.');
    const toggle = page.getByRole('switch', { name: 'Use Account' });
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-checked', 'true');
    await expect(page.getByRole('status').filter({ hasText: 'Account is on for new documents' })).toBeVisible();
    await expect(field(page, 1)).toHaveValue('Words not saved yet.');
    await expect(bar(page)).toBeVisible();
    // A page drawn anew would ask about the words first.
    await expect(page.getByRole('dialog')).toHaveCount(0);
  });

  test('an instruction added at once leaves an edit, a move and a deletion unsaved, and the next save keeps all', async ({ page }) => {
    await open(page);
    const { defaults } = await rulesOf(page);
    await edit(page, 1).click();
    await field(page, 1).fill('Changed: and not saved.');
    await arrow(page, 1, 'down').click();
    await remove(page, 3);
    const unsaved = [defaults[1], 'Changed: and not saved.', ...defaults.slice(3)];
    await addAsWritten(page, 'Added: at once.');
    expect(await texts(page)).toEqual(['Added: at once.', ...defaults]);
    await expect(shown(page)).toHaveText(['Added', ...unsaved.map(nameOf)]);
    await save(page);
    expect(await texts(page)).toEqual(['Added: at once.', ...unsaved]);
  });

  test('one offer for the filed documents follows a save with new words, none a save of a move, and nothing is asked before the press', async ({ page }) => {
    const estimates = [];
    page.on('request', (r) => { if (r.url().endsWith('/api/reprocess/estimate')) estimates.push(r.postDataJSON().subjects); });
    await open(page);
    await edit(page, 1).click();
    await arrow(page, 1, 'down').click();
    await save(page);
    await expect(offerFiled(page)).toHaveCount(0);

    for (const n of [1, 3]) {
      await edit(page, n).click();
      await field(page, n).fill(`Made up ${n}: new words.`);
      await field(page, n).press('Enter');
    }
    await save(page);
    await expect(offerFiled(page)).toHaveCount(1);
    expect(estimates).toEqual([]);
    await offerFiled(page).click();
    await expect(page.getByRole('dialog')).toBeVisible();
    await expect.poll(() => estimates).toEqual([[{ rules: ['Made up 1: new words.', 'Made up 3: new words.'] }]]);
  });

  test('a suggestion with words edited in it stands through a save of the list, and is then added', async ({ page }) => {
    await open(page);
    await box(page).fill('Always write in British English');
    await box(page).press('Enter');
    const card = page.getByRole('region', { name: 'What the AI suggests' });
    const words = card.getByRole('textbox', { name: 'Instruction', exact: true });
    await words.fill('Words edited in the card.');
    await edit(page, 1).click();
    await field(page, 1).fill('Changed: and saved.');
    await save(page);
    await expect(shown(page).first()).toHaveText('Changed');
    await expect(words).toHaveValue('Words edited in the card.');
    await card.getByRole('button', { name: 'Add', exact: true }).click();
    await expect.poll(async () => (await texts(page)).slice(0, 2)).toEqual(['Words edited in the card.', 'Changed: and saved.']);
  });

  test('an open instruction with saved words offers the filed ones, and not once it is edited', async ({ page }) => {
    await open(page);
    const [first] = await texts(page);
    await edit(page, 1).click();
    const check = page.getByRole('button', { name: 'Check the filed ones too' });
    await expect(check).toBeVisible();
    await field(page, 1).fill(`${first} And more.`);
    await expect(check).toBeHidden();
    await field(page, 1).fill(first);
    await check.click();
    await expect(page.getByRole('dialog', { name: /already filed\?$/ })).toBeVisible();
  });
});
