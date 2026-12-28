// The theme's tile: all of it is on the tile, so it has no panel. The choice is this browser's own.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { moon } from '../art.js';

const CHOICES = [['dark', 'Dark', moon], ['light', 'Light', () => icon('sun')], ['system', 'Like my device', () => icon('device')]];

export const tile = {
  draw: (data, { ctx }) => {
    const words = h('p', { class: 'sb-quiet' });
    const buttons = CHOICES.map(([value, label, picture]) => h('button', { type: 'button', 'aria-label': label, title: label, onclick: () => ctx.setTheme(value) }, picture()));
    const sky = h('div', { class: 'sky', role: 'group', 'aria-label': 'Theme', 'data-now': true }, h('span', { class: 'knob', 'aria-hidden': 'true' }), buttons);
    const paint = () => {
      const at = CHOICES.findIndex(([value]) => value === ctx.theme());
      words.textContent = CHOICES[at][1];
      sky.style.setProperty('--at', at);
      buttons.forEach((b, i) => b.setAttribute('aria-pressed', String(i === at)));
    };
    // The account menu and another tab change it too.
    const heard = () => { if (sky.isConnected) paint(); else removeEventListener('archive-theme', heard); };
    addEventListener('archive-theme', heard);
    paint();
    return [h('div', { class: 'say' }, h('h2', null, 'Theme'), words), sky];
  },
};
