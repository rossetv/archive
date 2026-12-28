// The drawn tray, calendar leaf and labelled folder, put on a page by themselves.
const { test, expect } = require('./support/fixtures');

test('the tray stays dark in the light theme, its front where each size puts it', async ({ page }) => {
  await page.goto('/#/library');
  const drawn = () => page.evaluate(async () => {
    const { tray } = await import('/js/art.js');
    document.documentElement.dataset.theme = 'light';
    return ['', 'long'].map((size) => {
      const el = tray([], { size, say: { title: 'Nothing here' } });
      document.body.append(el);
      const top = el.querySelector('.art-lip').getBoundingClientRect().top - el.getBoundingClientRect().top;
      const words = getComputedStyle(el.querySelector('h2')).color;
      el.remove();
      return { top, words };
    });
  });
  const words = 'rgba(255, 255, 255, 0.92)';
  await page.setViewportSize({ width: 1440, height: 900 });
  expect(await drawn()).toEqual([{ top: 264, words }, { top: 300, words }]);
  await page.setViewportSize({ width: 390, height: 844 });
  expect(await drawn()).toEqual([{ top: 248, words }, { top: 226, words }]);
});

test('a leaf says its day, and a folder stands its first page in front', async ({ page }) => {
  await page.goto('/#/library');
  const got = await page.evaluate(async () => {
    const { leaf, bigFolder } = await import('/js/art.js');
    const { h } = await import('/js/dom.js');
    const folder = bigFolder({ id: 2, name: 'Car' }, { count: '17 papers', pages: [1, 2, 3, 4].map((n) => h('i', null, n)) });
    return {
      large: [...leaf('2027-09-01').children].map((el) => el.textContent),
      small: [...leaf('2027-09-01', { size: 'small' }).children].map((el) => el.textContent),
      pages: [...folder.querySelectorAll('.art-page')].map((el) => el.textContent),
    };
  });
  // The last drawn lies on top.
  expect(got).toEqual({ large: ['September', '1', 'Wednesday'], small: ['Sep', '1'], pages: ['3', '2', '1'] });
});

test('a long name takes two lines of the front at most, and the count stays where it was', async ({ page }) => {
  await page.goto('/#/library');
  const got = await page.evaluate(async () => {
    const { bigFolder } = await import('/js/art.js');
    return ['Car', 'Insurance and warranties of the house and of the garden'].map((name) => {
      const el = bigFolder({ id: 2, name }, { count: '17 papers' });
      document.body.append(el);
      const box = (tag) => el.querySelector(`.art-cover ${tag}`).getBoundingClientRect();
      const measured = { lines: box('b').height / 22, count: box('small').bottom - el.getBoundingClientRect().top };
      el.remove();
      return measured;
    });
  });
  expect(got.map((m) => m.lines)).toEqual([1, 2]);
  expect(got[1].count).toBeCloseTo(got[0].count, 0);
});

test('the small sizes of a face, a folder, the letterbox and a note are the ones asked for', async ({ page }) => {
  await page.goto('/#/library');
  const got = await page.evaluate(async () => {
    const { face, folder, letterbox, note } = await import('/js/art.js');
    const measure = (el) => {
      document.body.append(el);
      const size = [el.offsetWidth, el.offsetHeight];
      el.remove();
      return size;
    };
    const box = letterbox(null, { size: 'small' });
    document.body.append(box);
    const plate = box.querySelector('.art-plate').offsetHeight;
    box.remove();
    const small = note({ text: 'For now, instruction 2 wins.' }, { size: 'small' });
    document.body.append(small);
    const writing = getComputedStyle(small.querySelector('p')).fontSize;
    small.remove();
    return {
      faces: ['xxs', 'xs', 'sm'].map((size) => measure(face({ id: 1, name: 'Alex' }, size))),
      folders: ['xs', 'sm', 'mark'].map((size) => measure(folder({ id: 2 }, size))),
      letterbox: [measure(letterbox(null, { size: 'small' })), plate, measure(letterbox(null))],
      writing,
    };
  });
  expect(got).toEqual({
    faces: [[22, 22], [24, 24], [32, 32]],
    folders: [[34, 25], [44, 32], [11, 8]],
    letterbox: [[184, 172], 54, [380, 246]],
    writing: '18px',
  });
});
