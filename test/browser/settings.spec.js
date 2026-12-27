const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, SOON } = require('./support/helpers');
const { addDocument } = require('./support/documents');

test.describe.configure({ mode: 'parallel' });

const PAGES = {
  overview: 'Settings', account: 'Your account', signin: 'Sign-in', users: 'Users and groups',
  collections: 'Collections', ai: 'AI providers', rules: 'Classification rules', email: 'Email inbox', confirmations: 'Confirmation emails',
  attributes: 'Classification rules', 'attributes/sender': 'Sender', 'attributes/tag': 'Tags', claude: 'Claude connector', log: 'Security log',
};

// Only the open instruction is a field.
const closedRule = (page, n) => page.getByRole('button', { name: new RegExp(`^Edit instruction ${n}: `) });
const ruleField = (page, n) => page.getByRole('textbox', { name: `Instruction ${n}`, exact: true });
const editFirst = async (page, text) => {
  await closedRule(page, 1).click();
  await ruleField(page, 1).fill(text);
};
const showsRule = (page, n, text) => expect(page.getByRole('button', { name: `Edit instruction ${n}: ${text}`, exact: true })).toBeVisible();
const onlyTheDefaults = async (page) => {
  await expect(closedRule(page, 5)).toBeVisible();
  await expect(closedRule(page, 6)).toHaveCount(0);
  await expect(ruleField(page, 6)).toHaveCount(0);
};
// A phone's closed row has no arrows and no delete.
const isPhone = (page) => page.viewportSize().width < 700;

// A made-up list that keeps what is saved to it, and nothing on the server.
async function madeUpRules(page, texts) {
  let rules = texts.map((text, i) => ({ id: i + 1, text }));
  await page.route('**/api/rules', (route) => {
    if (route.request().method() === 'PUT') rules = route.request().postDataJSON().rules;
    return route.fulfill({ json: { rules, defaults: [], max: 40, max_length: 1000, version: '1' } });
  });
}

test('every settings page opens for an admin', async ({ page }) => {
  for (const [name, heading] of Object.entries(PAGES)) {
    await test.step(name, async () => {
      await page.goto(`/#/settings/${name}`);
      await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
      await noSidewaysScroll(page);
    });
  }
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('the admin pages are refused', async ({ page }) => {
    await page.goto('/#/settings/users');
    await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
    // Not by role: a narrow window hides the list of pages.
    await expect(page.locator('nav[aria-label="Settings"] a')).toHaveText(['Your account']);
    expect((await page.request.get('/api/users')).status()).toBe(403);
    expect((await page.request.get('/api/settings/signin')).status()).toBe(403);
  });
});

test.describe('saving', () => {
  test.use({ ownStandin: true });

  test('a name with nowhere to break stays inside the window', async ({ page, standin }) => {
    const name = 'x'.repeat(200);
    const { id } = await addDocument(page, standin);
    const patched = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { sender: { name }, add_tags: [{ name }] } });
    expect(patched.ok(), await patched.text()).toBe(true);
    for (const [path, heading] of Object.entries(PAGES)) {
      await test.step(path, async () => {
        await page.goto(`/#/settings/${path}`);
        await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
        if (path === 'attributes/sender' || path === 'attributes/tag') await expect(page.getByRole('cell', { name, exact: true })).toBeVisible();
        await noSidewaysScroll(page);
      });
    }
  });

  test('a rule added to the list is still there after a reload', async ({ page }) => {
    await page.goto('/#/settings/rules');
    await editFirst(page, 'File anything about the boiler under Home');
    await page.getByRole('button', { name: 'Save' }).click();
    await expect(page.getByRole('region', { name: 'Unsaved changes' })).toHaveCount(0);
    await page.reload();
    await showsRule(page, 1, 'File anything about the boiler under Home');
  });
});

const tags = [{ id: 1, name: 'Boiler', count: 0 }, { id: 2, name: 'Car', count: 0 }, { id: 3, name: 'Dentist', count: 0 }];

// The senders list, made up: renaming and deleting change it and nothing on the server.
async function madeUpSenders(page) {
  let values = tags.map((t) => ({ ...t }));
  await page.route('**/api/taxonomy/sender**', async (route) => {
    const { pathname } = new URL(route.request().url());
    const [, id, op] = /sender\/(\d+)(?:\/(\w+))?$/.exec(pathname) || [];
    if (op === 'impact') return route.fulfill({ json: { documents: 0, samples: [] } });
    if (op === 'rename') values.find((v) => v.id === Number(id)).name = route.request().postDataJSON().name;
    else if (route.request().method() === 'DELETE') values = values.filter((v) => v.id !== Number(id));
    else return route.fulfill({ json: { values: [...values].sort((a, b) => a.name.localeCompare(b.name)) } });
    return route.fulfill({ json: {} });
  });
}

const actions = (page, name) => page.getByRole('button', { name: `Actions for ${name}` });

async function fromActions(page, name, item) {
  await actions(page, name).focus();
  await page.keyboard.press('Enter');
  await page.getByRole('menuitem', { name: item }).click();
}

test('renaming starts with the old name selected', async ({ page }) => {
  await madeUpSenders(page);
  await page.goto('/#/settings/attributes/sender');
  await fromActions(page, 'Boiler', 'Rename');
  const name = page.getByRole('textbox', { name: 'New name' });
  await expect(name).toBeFocused();
  await page.keyboard.type('Heater');
  await expect(name).toHaveValue('Heater');
});

test('after a dialog is saved the keyboard is back on that row, or the next where the row has gone', async ({ page }) => {
  await madeUpSenders(page);
  await page.goto('/#/settings/attributes/sender');
  await fromActions(page, 'Boiler', 'Rename');
  await page.getByRole('textbox', { name: 'New name' }).fill('Water heater');
  await page.keyboard.press('Enter');
  await expect(actions(page, 'Water heater')).toBeFocused();
  await fromActions(page, 'Dentist', 'Delete');
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
  await expect(actions(page, 'Water heater')).toBeFocused();
});

test('a tab, a moved rule and a removed one keep the keyboard, and the removal is said', async ({ page }) => {
  await page.goto('/#/settings/users');
  const tab = page.getByRole('tab', { name: 'Groups' });
  await tab.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'New group' })).toBeVisible();
  await expect(tab).toBeFocused();

  await madeUpRules(page, ['First', 'Second', 'Third']);
  await page.goto('/#/settings/rules');
  await closedRule(page, 3).click();
  await page.getByRole('button', { name: 'Move instruction 3 up' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Move instruction 2 up' })).toBeFocused();
  await page.keyboard.press('Enter');
  // At the top there is no further up, so the other arrow of the same rule.
  await expect(page.getByRole('button', { name: 'Move instruction 1 down' })).toBeFocused();
  await expect(ruleField(page, 1)).toHaveValue('Third');
  await page.getByRole('button', { name: 'Delete instruction 1' }).focus();
  await page.keyboard.press('Enter');
  await expect(isPhone(page) ? closedRule(page, 1) : page.getByRole('button', { name: 'Delete instruction 1' })).toBeFocused();
  await expect(page.getByRole('status').filter({ hasText: 'Instruction 1 deleted' })).toHaveCount(1);
});

test('closing a dialog whose request is on the way does not leave its outcome untold', async ({ page, expectError }) => {
  expectError(500, '/api/taxonomy/sender/1');
  await madeUpSenders(page);
  let release;
  await page.route('**/api/taxonomy/sender/*', async (route) => {
    if (route.request().method() !== 'DELETE') return route.fallback();
    const answer = await new Promise((resolve) => { release = resolve; });
    return answer ? route.fulfill(answer) : route.fallback();
  });
  await page.goto('/#/settings/attributes/sender');
  const sendAndCancel = async (name) => {
    release = null;
    await fromActions(page, name, 'Delete');
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
    await expect.poll(() => Boolean(release)).toBe(true);
    await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  };
  await sendAndCancel('Boiler');
  release({ status: 500, json: { error: 'no room left' } });
  await expect(page.locator('.toasts .msg').filter({ hasText: 'Not done: Delete “Boiler”. No room left' })).toBeVisible();
  await sendAndCancel('Car');
  release();
  // Said once, by the page itself.
  await expect(page.locator('.toasts .msg').filter({ hasText: 'Deleted' })).toBeVisible();
  await expect(page.locator('.toasts .msg').filter({ hasText: /^Done:/ })).toHaveCount(0, SOON);
});

// The bar as it is in the same turn as the button that dismisses it was pressed.
const leavingBar = (page) => page.getByRole('button', { name: 'Discard' }).evaluate((button) => {
  button.click();
  const bar = document.querySelector('.savebar');
  return bar && { leaving: bar.classList.contains('leaving'), animation: getComputedStyle(bar).animationName, display: getComputedStyle(bar).display };
});

test('the save bar leaves as it came, and at once with reduced motion', async ({ page }) => {
  await page.goto('/#/settings/rules');
  await editFirst(page, 'File boiler papers under Home');
  expect(await leavingBar(page)).toMatchObject({ leaving: true, animation: expect.stringContaining('fade-out') });
  await expect(page.locator('.savebar')).toHaveCount(0);
  await expect(ruleField(page, 1)).toHaveCount(0);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await editFirst(page, 'File boiler papers under Home');
  expect(await leavingBar(page)).toMatchObject({ display: 'none' });
});

test('saving from the bar with the keyboard leaves it on what was being changed', async ({ page }) => {
  await madeUpRules(page, ['First', 'Second', 'Third']);
  await page.goto('/#/settings/rules');
  await closedRule(page, 1).click();
  await page.getByRole('button', { name: 'Move instruction 1 down' }).focus();
  await page.keyboard.press('Enter');
  await page.getByRole('button', { name: 'Save', exact: true }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('region', { name: 'Unsaved changes' })).toHaveCount(0);
  // Drawn anew, the rule is closed: its arrow where a closed row shows one, else the rule itself.
  await showsRule(page, 2, 'First');
  await expect(isPhone(page) ? closedRule(page, 2) : page.getByRole('button', { name: 'Move instruction 2 down' })).toBeFocused();
});

// The way to a settings page: the list beside a laptop's page, or a phone's overview.
const wayTo = (page, name) => page.locator('.snav').getByRole('link', { name })
  .or(page.locator('.overview a').filter({ has: page.getByText(name, { exact: true }) })).filter({ visible: true });
// A tap towards another settings page. A phone shows no list beside a page, so it goes by the way back.
const leaveFor = async (page, name) => {
  const link = wayTo(page, name);
  await (await link.isVisible() ? link : page.locator('.s-back')).click();
};
const elsewhere = (page) => leaveFor(page, 'Collections');
// Once left, the page is there to open: already open on a laptop, one more tap on a phone.
const arrive = async (page, name) => {
  await wayTo(page, name).click();
  await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible();
};
const warnsOnClose = (page) => page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));
// A save of the rules that waits to be answered.
const typeARule = async (page) => {
  await page.goto('/#/settings/rules');
  await editFirst(page, 'File boiler papers under Home');
};

const heldSave = async (page) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/rules', async (route) => (route.request().method() === 'PUT' ? route.fulfill(await held) : route.fallback()));
  await typeARule(page);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  return release;
};

test('a setting put back as it was leaves without a question', async ({ page }) => {
  await page.goto('/#/settings/rules');
  await closedRule(page, 1).click();
  const first = ruleField(page, 1);
  const was = await first.inputValue();
  await first.fill(`${was} Or not.`);
  expect(await warnsOnClose(page)).toBe(true);
  await first.fill(was);
  expect(await warnsOnClose(page)).toBe(false);
  await elsewhere(page);
  await arrive(page, 'Collections');
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('leaving while a save is under way asks, and a failed save keeps what was typed', async ({ page, expectError }) => {
  expectError(500, '/api/rules');
  const release = await heldSave(page);
  expect(await warnsOnClose(page)).toBe(true);
  await elsewhere(page);
  await page.getByRole('dialog').getByRole('button', { name: 'Keep editing' }).click();
  release({ status: 500, json: { error: 'no room left' } });
  await expect(page.getByText('no room left').first()).toBeVisible();
  await expect(ruleField(page, 1)).toHaveValue('File boiler papers under Home');
});

test('a save that succeeds answers the question about leaving', async ({ page }) => {
  const release = await heldSave(page);
  await elsewhere(page);
  await expect(page.getByRole('dialog')).toBeVisible();
  release({ json: {} });
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await arrive(page, 'Collections');
});

test('the save bar never covers the field being typed in', async ({ page }) => {
  await madeUpRules(page, Array.from({ length: 20 }, (_, i) => `Rule number ${i + 1}`));
  await page.setViewportSize({ width: 820, height: 700 });
  await page.goto('/#/settings/rules');
  const clearOfBar = () => expect.poll(() => page.evaluate(() => document.querySelector('.savebar').offsetTop - document.activeElement.getBoundingClientRect().bottom)).toBeGreaterThanOrEqual(0);
  // Where the bar is about to appear.
  await closedRule(page, 12).click();
  await ruleField(page, 12).evaluate((el) => {
    el.scrollIntoView({ block: 'end' });
    el.focus({ preventScroll: true });
  });
  await page.keyboard.type('x');
  await clearOfBar();
  // Opened where the bar now is.
  await closedRule(page, 16).evaluate((el) => {
    el.scrollIntoView({ block: 'end' });
    el.click();
  });
  await expect(ruleField(page, 16)).toBeFocused();
  await clearOfBar();
});

test.describe('removing what a page read', () => {
  test.use({ ownStandin: true });
  const save = async (page) => {
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.getByRole('region', { name: 'Unsaved changes' })).toHaveCount(0);
  };

  test('a filing rule and an email sender deleted on their pages are gone', async ({ page }) => {
    await page.goto('/#/settings/rules');
    await page.getByRole('textbox', { name: 'What should the AI do with your documents?' }).fill('File boiler papers under Home');
    await page.getByRole('button', { name: 'Add as written' }).click();
    await showsRule(page, 1, 'File boiler papers under Home');
    await closedRule(page, 1).click();
    await page.getByRole('button', { name: 'Delete instruction 1' }).click();
    await save(page);
    await page.reload();
    await onlyTheDefaults(page);

    await page.goto('/#/settings/email');
    const senders = page.getByRole('textbox', { name: 'Sender address' });
    await expect(page.getByRole('button', { name: 'Add sender' })).toBeVisible();
    const before = await senders.count();
    await page.getByRole('button', { name: 'Add sender' }).click();
    await senders.last().fill('robin@example.com');
    await save(page);
    await page.getByRole('button', { name: 'Remove robin@example.com' }).click();
    await save(page);
    await page.reload();
    await expect(page.getByRole('button', { name: 'Add sender' })).toBeVisible();
    await expect(senders).toHaveCount(before);
  });
});

test.describe('while a save runs', () => {
  test.use({ ownStandin: true });
  // A save from the keyboard that waits until let through, to the server or to a failure.
  const heldByKeyboard = async (page) => {
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/rules', async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      const answer = await held;
      return answer ? route.fulfill(answer) : route.continue();
    });
    await page.goto('/#/settings/rules');
    await editFirst(page, 'File boiler papers under Home');
    await page.getByRole('button', { name: 'Save', exact: true }).focus();
    await page.keyboard.press('Enter');
    return release;
  };

  test('nothing can be discarded, it says so, and a failure gives the keyboard back', async ({ page, expectError }) => {
    expectError(500, '/api/rules');
    const release = await heldByKeyboard(page);
    await expect(page.getByRole('button', { name: 'Discard' })).toBeDisabled();
    await expect(page.getByRole('button', { name: 'Saving…' })).toBeVisible();
    await expect(page.getByRole('status').filter({ hasText: 'Saving' })).toHaveCount(1);
    release({ status: 500, json: { error: 'no room left' } });
    await expect(ruleField(page, 1)).toBeFocused();
    await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled();
    await expect(page.getByRole('button', { name: 'Discard' })).toBeEnabled();
  });

  test('a page left and come back to shows what was saved', async ({ page }) => {
    const release = await heldByKeyboard(page);
    await elsewhere(page);
    await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
    await arrive(page, 'Classification rules');
    await onlyTheDefaults(page);
    release();
    await showsRule(page, 1, 'File boiler papers under Home');
  });

  test('a page come back to takes no typing until the save lands, and the next save is accepted', async ({ page }) => {
    const release = await heldByKeyboard(page);
    await elsewhere(page);
    await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
    await arrive(page, 'Classification rules');
    await expect(page.getByText('Your earlier changes are still being saved.')).toBeVisible();
    // Forced, as a person taps whether or not the page takes it.
    await closedRule(page, 2).click({ force: true });
    await page.keyboard.type('Too soon');
    release();
    await showsRule(page, 1, 'File boiler papers under Home');
    await expect(page.getByRole('textbox', { name: /^Instruction \d+$/ })).toHaveCount(0);
    await expect(page.getByRole('dialog')).toHaveCount(0);
    // The bar of the page that was left may still be on its way out.
    await expect(page.locator('.savebar')).toHaveCount(0);
    await editFirst(page, 'File car papers under Home');
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.getByRole('region', { name: 'Unsaved changes' })).toHaveCount(0);
    await page.reload();
    await showsRule(page, 1, 'File car papers under Home');
  });
});

test.describe('a save refused after its page was left', () => {
  for (const [how, status, json, said] of [
    ['for a fault', 500, { error: 'no room left' }, 'Not saved: Classification rules. No room left'],
    ['as changed by someone else', 409, { error: 'changed', stale: true }, 'Not saved: Classification rules. Someone else changed it'],
  ]) {
    test(`${how} is told with the page’s name`, async ({ page, expectError }) => {
      expectError(status, '/api/rules');
      const release = await heldSave(page);
      await elsewhere(page);
      await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
      await arrive(page, 'Collections');
      release({ status, json });
      await expect(page.locator('.toasts .msg').filter({ hasText: said })).toBeVisible();
    });
  }
});

test('a late save answers no other page’s question, and that page does not claim to be saving', async ({ page }) => {
  const release = await heldSave(page);
  await elsewhere(page);
  await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
  await arrive(page, 'Email inbox');
  await page.getByRole('textbox', { name: 'Server', exact: true }).fill('mail.example.com');
  await elsewhere(page);
  const question = page.getByRole('dialog');
  await expect(question).toBeVisible();
  release({ json: {} });
  await expect(page.getByText('Saved: Classification rules. Recorded in the security log.').first()).toBeVisible();
  await expect(question).toContainText('is not saved');
  await question.getByRole('button', { name: 'Keep editing' }).click();
  await expect(page.getByRole('textbox', { name: 'Server', exact: true })).toHaveValue('mail.example.com');
});

test.describe('a save that is never answered', () => {
  for (const leaves of [false, true]) {
    test(`is given up after a minute, said to be in doubt and not sent again${leaves ? ', the page come back to being dimmed until then' : ''}`, async ({ page, expectError }) => {
      await page.clock.install();
      // The browser's own time limit does not follow the test's clock.
      await page.addInitScript(() => {
        AbortSignal.timeout = (ms) => {
          const c = new AbortController();
          setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
          return c.signal;
        };
      });
      expectError(0, '/api/rules');
      let sent = 0;
      await page.route('**/api/rules', (route) => {
        if (route.request().method() !== 'PUT') return route.fallback();
        sent++;
      });
      await page.goto('/#/settings/rules');
      await editFirst(page, 'File boiler papers under Home');
      await page.getByRole('button', { name: 'Save', exact: true }).click();
      await expect.poll(() => sent).toBe(1);
      if (leaves) {
        await elsewhere(page);
        await page.getByRole('dialog').getByRole('button', { name: 'Leave' }).click();
        await arrive(page, 'Classification rules');
        await expect(page.locator('.spage')).toHaveCSS('opacity', '0.5');
      }
      await page.clock.runFor(61_000);
      await expect(page.locator(leaves ? '.toasts .msg' : '.savebar .msg')).toContainText('It may or may not have been saved.');
      await expect(page.locator('.spage')).toHaveCSS('opacity', '1');
      if (leaves) {
        // What was typed was left behind: the page is what the server holds, which never had the rule.
        await onlyTheDefaults(page);
        await expect(page.locator('.savebar')).toHaveCount(0);
      } else {
        await expect(ruleField(page, 1)).toHaveValue('File boiler papers under Home');
        await expect(page.locator('.savebar')).toContainText('may or may not have been saved');
        await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled();
      }
      expect(sent).toBe(1);
    });
  }
});

// The server may have made a save whose answer was lost on the way.
for (const { how, status, lose } of [
  { how: 'the connection dropped', status: 0, lose: (route) => route.abort() },
  { how: 'a proxy answered 502', status: 502, lose: (route) => route.fulfill({ status: 502, body: 'Bad Gateway' }) },
  { how: 'a proxy answered 504', status: 504, lose: (route) => route.fulfill({ status: 504, body: 'Gateway Timeout' }) },
]) {
  test(`a save is in doubt when ${how}, and a refusal of the next does not blame someone else`, async ({ page, expectError }) => {
    expectError(status, '/api/rules');
    expectError(409, '/api/rules');
    let sent = 0;
    await page.route('**/api/rules', (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      return ++sent > 1 ? route.fulfill({ status: 409, json: { error: 'changed', stale: true } }) : lose(route);
    });
    await typeARule(page);
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.locator('.savebar .msg')).toContainText('may or may not have been saved');
    await elsewhere(page);
    await expect(page.getByRole('dialog')).toContainText('may not have been saved');
    await page.getByRole('dialog').getByRole('button', { name: 'Keep editing' }).click();
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.locator('.savebar .msg')).toContainText('your own save');
  });
}

for (const { how, offline, answer, said } of [
  { how: 'with no network', offline: true, said: 'Can’t reach the archive' },
  { how: 'that Archive itself turns down with a 503', answer: { status: 503, json: { error: 'busy just now' } }, said: 'Busy just now' },
]) {
  test(`a save ${how} is not said to be in doubt`, async ({ page, context, expectError }) => {
    expectError(answer?.status || 0, '/api/rules');
    if (answer) await page.route('**/api/rules', (route) => (route.request().method() === 'PUT' ? route.fulfill(answer) : route.fallback()));
    await typeARule(page);
    // The document page is fetched ahead, and cut off on its way it would be an error in the console.
    await page.evaluate(() => window.appModule('document.js').then(() => {}));
    await context.setOffline(Boolean(offline));
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.locator('.savebar .msg')).toContainText(said);
    await context.setOffline(false);
  });
}

test('a question about leaving, open as a save is lost, stops saying it is on its way', async ({ page, expectError }) => {
  expectError(0, '/api/rules');
  let lose;
  const held = new Promise((resolve) => { lose = resolve; });
  await page.route('**/api/rules', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    await held;
    return route.abort();
  });
  await typeARule(page);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await elsewhere(page);
  const question = page.getByRole('dialog');
  await expect(question).toContainText('still being saved');
  lose();
  await expect(question).toContainText('may not have been saved');
});

test('a save refused while the question is open leaves the keyboard in the question', async ({ page, expectError }) => {
  expectError(500, '/api/rules');
  const release = await heldSave(page);
  await elsewhere(page);
  const keep = page.getByRole('dialog').getByRole('button', { name: 'Keep editing' });
  await keep.focus();
  const failed = page.waitForResponse((r) => r.status() === 500);
  release({ status: 500, json: { error: 'no room left' } });
  await failed;
  await expect(keep).toBeFocused();
  await expect(page.getByText('no room left')).toHaveCount(0);
  await keep.click();
  await expect(page.getByText('no room left').first()).toBeVisible();
});

test('a save that lands while the leave question is open names the page saved', async ({ page }) => {
  const release = await heldSave(page);
  await elsewhere(page);
  await expect(page.getByRole('dialog')).toBeVisible();
  release({ json: {} });
  await expect(page.getByText('Saved: Classification rules. Recorded in the security log.').first()).toBeVisible();
});

test('adding a sender is not offered to someone who cannot see every collection', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), all_collections: false } });
  });
  await page.goto('/#/settings/email');
  await expect(page.getByRole('button', { name: 'Add sender' })).toBeDisabled();
});

test('a page whose reading is slow says it is loading', async ({ page }) => {
  await page.goto('/#/settings/account');
  await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/security-log*', async (route) => { await held; await route.fallback(); });
  await page.locator('.snav a[data-page=log]').evaluate((a) => a.click());
  await expect(page.locator('.snav a[data-page=log]')).toHaveClass('on');
  await expect(page.getByRole('status').filter({ hasText: 'Loading' })).toBeVisible();
  release();
  await expect(page.getByRole('heading', { level: 1, name: 'Security log' })).toBeVisible();
  await expect(page.locator('.wait')).toHaveCount(0);
});

test('a slow filter puts the rows it leaves out of reach and says it is loading', async ({ page }) => {
  let release;
  let held;
  const hold = async (route) => { await held; await route.fallback(); };
  const slow = async (address, control, old) => {
    held = new Promise((resolve) => { release = resolve; });
    await page.route(address, hold);
    await control.click();
    await expect(old).toHaveAttribute('inert');
    await expect(old).toHaveCSS('opacity', '0');
    await expect(page.getByRole('status').filter({ hasText: 'Loading' })).toBeVisible();
    release();
    await expect(page.locator('.wait')).toHaveCount(0);
    await expect(page.locator('.spage > [inert]')).toHaveCount(0);
  };
  const card = page.locator('.spage > .card');
  await page.goto('/#/settings/log');
  await expect(card).toBeVisible();
  await slow('**/api/security-log?*kind=*', page.locator('.kinds button').nth(1), card);
});

test('a page left while still reading does not stop the next from saying it is loading', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  const hold = async (route) => { await held; await route.fallback(); };
  await page.route('**/api/security-log*', hold);
  await page.route('**/api/settings/ai', hold);
  await page.goto('/#/settings/account');
  await expect(page.getByRole('heading', { level: 1, name: 'Your account' })).toBeVisible();
  await page.locator('.snav a[data-page=log]').evaluate((a) => a.click());
  await expect(page.getByRole('status').filter({ hasText: 'Loading' })).toBeVisible();
  await page.locator('.snav a[data-page=ai]').evaluate((a) => a.click());
  await expect(page.locator('.snav a[data-page=ai]')).toHaveClass('on');
  await expect(page.locator('.leaving-page')).toHaveCount(0);
  await expect(page.getByRole('status').filter({ hasText: 'Loading' })).toBeVisible();
  release();
  await expect(page.getByRole('heading', { level: 1, name: 'AI providers' })).toBeVisible();
});

test('a log filter that fails leaves the chip that the rows belong to', async ({ page, expectError }) => {
  expectError(500, '/api/security-log');
  await page.goto('/#/settings/log');
  const chips = page.locator('.kinds button');
  await expect(page.locator('.log tbody tr').first()).toBeVisible();
  await page.route('**/api/security-log?*kind=*', (route) => route.fulfill({ status: 500, json: { error: 'no luck' } }));
  await chips.nth(1).click();
  await expect(page.locator('.toast.bad')).toBeVisible();
  await expect(chips.first()).toHaveAttribute('aria-pressed', 'true');
  await expect(chips.nth(1)).toHaveAttribute('aria-pressed', 'false');
});

test('a log filter that fails before anything was read offers to try again', async ({ page, expectError }) => {
  expectError(500, '/api/security-log');
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/security-log*', async (route) => {
    if (route.request().url().includes('kind=')) return route.fulfill({ status: 500, json: { error: 'no luck' } });
    await held;
    await route.fallback();
  });
  await page.goto('/#/settings/log');
  await page.locator('.kinds button').nth(1).click();
  const retry = page.getByRole('button', { name: 'Try again' });
  await expect(retry).toBeVisible();
  release();
  await page.unroute('**/api/security-log*');
  await retry.click();
  await expect(retry).toHaveCount(0);
  await expect(page.locator('.log tbody tr').first()).toBeVisible();
});
