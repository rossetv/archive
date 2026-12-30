// Enter gives the suggested answer about two scans from where the keyboard is put as they come up, and from nowhere else.
const { test, expect } = require('./support/fixtures');
const { bar } = require('./support/pile');
const { ready } = require('./support/helpers');
const { answers, asks, button, open, scan, toast, writes } = require('./support/copies');

test.use({ standinFlags: ['-copies'] });
test.describe.configure({ mode: 'parallel' });
test.skip(({ isMobile }) => isMobile, 'a phone has no keys');

// Presses the middle of a control with the mouse, also where it is off.
async function pressAt(page, ...names) {
  for (const name of names) {
    const box = await button(page, name).boundingBox();
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  }
}

async function middle(page) {
  const box = await scan(page, 'new').locator('.rv-view').boundingBox();
  return [box.x + box.width / 2, box.y + box.height / 2];
}

const zoomed = (page, text) => expect(page.locator('.rv-zoom > span')).toHaveText(text);

const WAYS = {
  'a click on "Larger"': async (page) => {
    await pressAt(page, 'Larger');
    await zoomed(page, '150%');
  },
  'a click on "Smaller" once more than it goes': async (page) => {
    await pressAt(page, 'Larger', 'Smaller', 'Smaller');
    await zoomed(page, 'Whole page');
  },
  'a click on "Next page" once more than it goes': async (page) => {
    await pressAt(page, 'Next page', 'Next page', 'Next page');
    await expect(page.locator('.rv-turn span')).toHaveText('Page 3 of 3');
  },
  'a press on a page': async (page) => {
    await page.mouse.click(...await middle(page));
    await zoomed(page, '300%');
  },
  'a drag of the pages': async (page) => {
    const [x, y] = await middle(page);
    await page.mouse.move(x, y);
    await page.mouse.down();
    await page.mouse.move(x - 60, y - 40, { steps: 3 });
    await page.mouse.up();
  },
  'a press on the question': (page) => bar(page).getByRole('heading').click(),
  'a press on a page and an arrow key': async (page) => {
    await page.mouse.click(...await middle(page));
    await page.keyboard.press('ArrowDown');
  },
};

for (const [way, act] of Object.entries(WAYS)) {
  test(`after ${way}, Enter answers nothing`, async ({ page }) => {
    await page.goto('/#/activity');
    const id = await open(page, 'lessons');
    const sent = writes(page);
    await act(page);
    await page.keyboard.press('Enter');
    // Skip does nothing while an answer is on its way, and by then the Enter has been taken.
    await button(bar(page), 'Skip').click();
    await expect(page).not.toHaveURL(new RegExp(`/${id}$`));
    expect(sent).toEqual([]);
  });
}

test.describe('answering', () => {
  test.use({ ownStandin: true });

  test('Enter answers a pair as it is opened and the one that comes up after it, but none that an Undo brings back', async ({ page }) => {
    await page.goto('/#/activity');
    await asks(page);
    await ready(page);
    const sent = writes(page);
    await button(page, 'See both larger').click();
    await expect(page.locator('.dk-grown .rv-pair')).toBeVisible();
    await ready(page);
    for (const n of [1, 2]) {
      await expect(answers(page).first()).toBeFocused();
      await page.keyboard.press('Enter');
      // The message of the answer before may still be showing, so it is not what tells that this one was sent.
      await expect.poll(() => sent.length).toBe(n);
      await expect(toast(page)).toContainText('kept');
      // The next question is there only once the answer has been taken.
      await expect(bar(page)).not.toHaveAttribute('aria-busy', 'true');
      await asks(page);
      await ready(page);
    }
    await toast(page).getByRole('button', { name: 'Undo' }).click();
    await expect(bar(page)).toContainText('Taken back');
    await ready(page);
    const before = sent.length;
    await page.keyboard.press('Enter');
    await button(bar(page), 'Skip').click();
    await expect(bar(page)).not.toContainText('Taken back');
    expect(sent).toHaveLength(before);
  });
});
