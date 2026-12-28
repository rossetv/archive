// "Everything lately": what happened, by day.
let box = null;

export const part = {
  label: 'Lately',
  draw(body) { box = body; },
  move() {},
  refresh() {},
  closed() { box = null; },
  // What scrolls in it: the place in it is kept and found again.
  scroller: () => box,
  from: (params, within) => within.querySelector('.dk-came'),
};
