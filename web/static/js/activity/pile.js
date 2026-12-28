// The pile: the papers that need an answer, one element in two sizes, on the desk and grown over it.
import { A } from './ui.js';

// Called once, when the desk is first drawn. box stays where it is in the document until unmount().
export function mount(box, ctx) {}
// After each read of /api/activity. asked: performance.now() as it was asked for.
export function feed(data, asked) {}
// params: { id } of the paper asked for, if any. from: its place on the desk, or null.
export function grow(params, from) {}
export function shrink() {}
export function move(params) {}
export const mayLeave = () => true;
export function unmount() {}

// Whose the papers on it are: 'mine', 'others' or ''.
export function lies() {
  const { data, ctx } = A.st;
  if (!data.needs_look_total) return '';
  return ctx.can('edit') ? 'mine' : 'others';
}
