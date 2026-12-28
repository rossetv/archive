// A paper that came in, opened: its page large, and its details.
export const part = {
  label: 'Paper',
  draw() {},
  move() {},
  refresh() {},
  closed() {},
  from: ({ id }, within) => within.querySelector(`[data-k="doc-${id}"]`),
};
