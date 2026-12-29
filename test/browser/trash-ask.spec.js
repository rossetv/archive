// Claude's question: what the note stands for, who is offered which answer, where the focus goes, and the leaf row.
const { test, expect } = require('./support/fixtures');
const { holdMessage, trashAs, paper, tray } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const asks = (page) => page.getByRole('region', { name: 'Claude asks' });
const note = (page) => asks(page).locator('.td-note');
const names = (page) => tray(page).locator('[data-role="name"]');
const yes = (page) => page.getByRole('button', { name: 'Yes, let go' });
const no = (page) => page.getByRole('button', { name: 'No, put back' });
// Claude's two papers among the drawn eleven.
const CAR = 90003;
const MOBILE = 90004;

// The Trash with the first n papers of the list waiting for an answer and no other.
async function asked(page, n, state = '') {
  const made = await trashAs(page, state, { count: Math.max(11, n) });
  made.papers().forEach((d, i) => Object.assign(d, { by_claude: i < n, goes_at: i < n ? undefined : new Date(Date.now() + 86_400_000 * 10).toISOString() }));
  return made;
}

async function open(page) {
  await page.goto('/#/trash');
  await expect(tray(page).or(asks(page)).first()).toBeVisible();
}

// The ids a press of the answer sends.
function sentTo(page, path) {
  const ids = [];
  page.on('request', (r) => { if (r.method() === 'POST' && r.url().endsWith(path)) ids.push(...r.postDataJSON().ids); });
  return ids;
}

for (const [n, title] of [[1, 'Can this one go?'], [2, 'Can these 2 go?'], [3, 'Can these 3 go?'], [12, 'Can these 12 go?']]) {
  test(`with ${n} waiting the note asks about them all and yes sends their ids`, async ({ page }) => {
    const made = await asked(page, n);
    const ids = made.papers().slice(0, n).map((d) => d.id);
    const sent = sentTo(page, '/api/trash/agree');
    let passkeys = 0;
    page.on('request', (r) => { if (r.url().includes('/api/stepup/begin')) passkeys++; });
    await open(page);
    await expect(note(page)).toHaveAttribute('aria-label', title);
    const more = note(page).getByRole('button', { name: `and ${n - 1} more` });
    await expect(more).toHaveCount(n > 2 ? 1 : 0);
    await expect(asks(page).locator('.td-p')).toHaveCount(Math.min(n, 2));
    await yes(page).click();
    await expect(asks(page)).toHaveCount(0);
    expect(sent.sort()).toEqual(ids.sort());
    expect(passkeys).toBe(0);
  });
}

test('"and N more" lays Claude’s papers out, and the question stands aside', async ({ page }) => {
  await asked(page, 3);
  await open(page);
  await page.getByRole('button', { name: 'and 2 more' }).click();
  await expect(page).toHaveURL(/#\/trash\?day=claude$/);
  await expect(asks(page)).toHaveCount(0);
});

test('a search that hides one of two asks about the other and sends one id', async ({ page }) => {
  await trashAs(page);
  const sent = sentTo(page, '/api/trash/agree');
  await open(page);
  await page.getByRole('searchbox', { name: 'Search the Trash' }).fill('car insurance quote');
  await expect(note(page)).toHaveAttribute('aria-label', 'Can this one go?');
  await yes(page).click();
  await expect(asks(page)).toHaveCount(0);
  expect(sent).toEqual([CAR]);
});

test('"No, put back" sends each paper the note stands for and moves the focus to the next one', async ({ page, isMobile }) => {
  await trashAs(page);
  const restored = [];
  page.on('request', (r) => { const m = r.url().match(/\/api\/documents\/(\d+)\/restore$/); if (m) restored.push(Number(m[1])); });
  await open(page);
  await no(page).click();
  await expect(asks(page)).toHaveCount(0);
  expect(restored.sort()).toEqual([CAR, MOBILE]);
  // Claude's papers were the last ones, so the last one in sight is next.
  await expect(names(page).and(page.locator(':focus'))).toBeInViewport({ ratio: 0.9 });
  // Where the tray is whole, that is the very last paper.
  if (!isMobile) await expect(names(page).last()).toBeFocused();
});

// Sweeps the tray to `left` pixels, and returns how to ask where it stands.
async function sweep(page, left) {
  const run = page.locator('.td-run');
  await run.evaluate((el, x) => { el.scrollLeft = x; }, left);
  return () => run.evaluate((el) => el.scrollLeft);
}

test('"No, put back" leaves a swept tray where it stands, and the focus on a paper in sight', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await trashAs(page, '', { count: 20 });
  await open(page);
  const stands = await sweep(page, 300);
  await no(page).click();
  await expect(asks(page)).toHaveCount(0);
  const focused = names(page).and(page.locator(':focus'));
  await expect(focused).toHaveCount(1);
  await expect(focused).toBeInViewport({ ratio: 0.9 });
  expect(await stands()).toBe(300);
});

test('putting a picked paper back that was swept out of sight leaves the tray where it stands', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await trashAs(page, '', { count: 20 });
  await open(page);
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await tray(page).getByRole('checkbox').first().click();
  const stands = await sweep(page, 700);
  await page.getByRole('button', { name: 'Put 1 back' }).click();
  await expect(tray(page).locator('.td-p')).toHaveCount(15);
  await expect(names(page).and(page.locator(':focus'))).toHaveCount(1);
  expect(await stands()).toBe(700);
});

test('a put back that is refused leaves the focus on the answer', async ({ page, expectError }) => {
  await trashAs(page, 'put-fails');
  for (const id of [CAR, MOBILE]) expectError(500, `/api/documents/${id}/restore`);
  await open(page);
  await no(page).click();
  await expect(page.locator('.toast.bad')).toBeVisible();
  await expect(no(page)).toBeFocused();
});

test('the focus goes to the first paper that stepped in, and after Undo to the first back under the question', async ({ page }) => {
  await trashAs(page);
  await open(page);
  await yes(page).click();
  await holdMessage(page);
  await expect(paper(page, CAR).locator('[data-role="name"]')).toBeFocused();
  await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
  await expect(asks(page).locator(`.td-p[data-id="${CAR}"] [data-role="name"]`)).toBeFocused();
});

test('while picking, Claude’s papers have a tick that presses and takes the keyboard, and no Put back', async ({ page }) => {
  await trashAs(page);
  await open(page);
  const tick = (id) => asks(page).locator(`.td-p[data-id="${id}"]`).getByRole('checkbox');
  await expect(asks(page).getByRole('checkbox')).toHaveCount(0);
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await expect(tick(CAR)).toHaveAccessibleName(/^Select /);
  await expect(tick(CAR)).toHaveAttribute('aria-checked', 'false');
  // The paper itself, pressed through its own tick.
  await tick(MOBILE).click();
  await expect(tick(MOBILE)).toHaveAttribute('aria-checked', 'true');
  await tick(CAR).focus();
  await page.keyboard.press('Space');
  await expect(tick(CAR)).toHaveAttribute('aria-checked', 'true');
  await expect(tick(CAR)).toBeFocused();
  await expect(asks(page).getByRole('button', { name: /^Put back/ })).toHaveCount(0);
});

test('both answers wait while one is on its way',async ({ page }) => {
  await trashAs(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/trash/agree', async (route) => {
    await held;
    await route.fallback();
  });
  await open(page);
  await yes(page).click();
  await expect(yes(page)).toHaveAttribute('aria-busy', 'true');
  await expect(no(page)).toHaveAttribute('aria-busy', 'true');
  await expect(yes(page).locator('.spinner')).toBeVisible();
  await expect(no(page).locator('.spinner')).toHaveCount(0);
  release();
  await expect(asks(page)).toHaveCount(0);
});

const LINES = {
  restore: 'Someone who may throw papers away can say yes.',
  trash: 'Someone who may put papers back can say no.',
  neither: 'Someone who may put papers back or throw them away has to answer.',
};
// What a person may do, the answers offered and the line under them.
for (const [perms, answers, line] of [
  [['restore', 'trash'], ['No, put back', 'Yes, let go'], null],
  [['restore'], ['No, put back'], LINES.restore],
  [['trash'], ['Yes, let go'], LINES.trash],
  [['empty_trash'], [], LINES.neither],
]) {
  test(`someone with ${perms} is offered ${answers.join(' and ') || 'no answer'}`, async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('h1').first()).toBeVisible();
    await page.evaluate(async (may) => {
      const { question } = await import('/js/trash/ask.js');
      const row = { id: 1, title: 'Old quote', moved_by: 'Sam', moved_by_id: 2, moved_at: new Date().toISOString() };
      const box = document.createElement('div');
      box.id = 'held';
    // Above the page's own layers.
    Object.assign(box.style, { position: 'relative', zIndex: 999 });
      box.append(question([row], { by: true, from: { ctx: { can: (p) => may.includes(p) }, papers: [row] } }));
      document.body.append(box);
    }, perms);
    const group = page.locator('#held').getByRole('group', { name: 'Can this one go?' });
    await expect(group.getByRole('button')).toHaveText(answers);
    await expect(group.locator('.td-else')).toHaveText(line ? [line] : []);
    await expect(group).toContainText(/Claude, for Sam, today at \d\d:\d\d\. It stays until somebody decides\./);
  });
}

test('on a document’s own page "No, put back" goes to what it is handed, and both answers wait for it', async ({ page }) => {
  await page.goto('/#/library');
  await expect(page.locator('h1').first()).toBeVisible();
  await page.evaluate(async () => {
    const { question } = await import('/js/trash/ask.js');
    const row = { id: 7, title: 'Old quote', moved_at: new Date().toISOString() };
    window.asked = [];
    const putBack = (ids) => new Promise((resolve) => { window.asked.push(ids); window.done = resolve; });
    const box = document.createElement('div');
    box.id = 'held';
    // Above the page's own layers.
    Object.assign(box.style, { position: 'relative', zIndex: 999 });
    box.append(question([row], { by: true, from: { ctx: { can: () => true }, papers: [row], putBack } }));
    document.body.append(box);
  });
  const held = page.locator('#held');
  // Who moved it is not told of a removed user.
  await expect(held).toContainText(/Claude, today at \d\d:\d\d\./);
  await expect(held).not.toContainText('for ');
  await held.getByRole('button', { name: 'No, put back' }).click();
  await expect(held.getByRole('button', { name: 'Yes, let go' })).toHaveAttribute('aria-busy', 'true');
  await held.getByRole('button', { name: 'No, put back' }).click({ force: true });
  expect(await page.evaluate(() => window.asked)).toEqual([[7]]);
  await page.evaluate(() => window.done());
  await expect(held.getByRole('button', { name: 'Yes, let go' })).not.toHaveAttribute('aria-busy');
});

const ROWS = [
  ['a person', { moved_by: 'Alex', moved_by_id: 1 }, ['trash'], ['Alex threw it away'], 0],
  ['a removed user', { moved_by: 'a removed user' }, ['trash'], ['A removed user threw it away'], 0],
  ['Claude, agreed to', { moved_by: 'Sam', moved_by_id: 2, by_claude: true, agreed_at: '2026-12-26T12:00:00Z', agreed_by: 'Alex' }, ['trash'], ['Claude moved it, for Sam. Alex said yes on 26 Dec.'], 1],
  ['Claude for a removed user, agreed to by another', { moved_by: 'a removed user', by_claude: true, agreed_at: '2026-12-26T12:00:00Z' }, ['trash'], ['Claude moved it. Somebody said yes on 26 Dec.'], 1],
  ['Claude, agreed to, read by one who may not throw away', { moved_by: 'Sam', moved_by_id: 2, by_claude: true, agreed_at: '2026-12-26T12:00:00Z' }, ['restore'], ['Claude moved it, for Sam.'], 0],
];
for (const [who, d, perms, lines, again] of ROWS) {
  test(`the leaf row of a paper thrown away by ${who}`, async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('h1').first()).toBeVisible();
    await page.evaluate(async ([row, may]) => {
      const { goes } = await import('/js/trash/ask.js');
      const box = document.createElement('div');
      box.id = 'held';
    // Above the page's own layers.
    Object.assign(box.style, { position: 'relative', zIndex: 999 });
      const at = (days) => new Date(Date.now() + days * 86_400_000).toISOString();
      box.append(goes({ id: 1, title: 'Old quote', moved_at: at(-6), goes_at: at(24), ...row }, { from: { ctx: { can: (p) => may.includes(p) }, papers: [] } }));
      document.body.append(box);
    }, [d, perms]);
    const held = page.locator('#held');
    await expect(held).toContainText('Goes in 24 days');
    for (const line of lines) await expect(held).toContainText(line);
    await expect(held.getByRole('button', { name: 'Ask again whether this paper can go' })).toHaveCount(again);
  });
}
