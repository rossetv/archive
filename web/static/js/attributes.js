// The attributes a household records about its documents, and how their values are written.
import { fmtDate } from './common.js';

// The kinds, in the order they are offered in.
const WORDS = {
  one: { name: 'One name from a list', hint: 'Such as a team, a car or a flat. New names join the list as they come up.' },
  several: { name: 'Several names from a list', hint: 'Such as everyone on a booking. New names join the list as they come up.' },
  id: { name: 'An ID that comes back', hint: 'Such as an account or a membership. Numbers, letters or both.' },
  text: { name: 'Free text', hint: 'A few words, different on every document.' },
  date: { name: 'A date', hint: 'Such as the day a passport runs out.' },
  amount: { name: 'An amount of money', hint: 'Such as the total of a bill, in its own currency.' },
};
const SIGNS = { GBP: '£', EUR: '€', USD: '$', JPY: '¥' };

export const KINDS = Object.keys(WORDS);
export const kindWords = (kind) => WORDS[kind];

// Those that are on and that the reader hears of, in their order.
export const attributes = (ctx) => ctx.me()?.attributes || [];
export const byKey = (ctx, key) => attributes(ctx).find((a) => a.key === key);
export const label = (ctx, key) => byKey(ctx, key)?.name || '';

// Written from the digits as they are, which a number would round. Two decimals, or three where the third says something.
export function amountText({ figure, currency }) {
  const [, minus, whole, part = ''] = /^(-?)(\d+)(?:\.(\d*))?$/.exec(figure) || [null, '', figure];
  const number = `${whole.replace(/\B(?=(\d{3})+$)/g, ',')}.${part.padEnd(2, '0').replace(/^(\d\d)0+$/, '$1')}`;
  const sign = SIGNS[currency];
  return `${minus}${sign || (currency ? `${currency} ` : '')}${number}`;
}

export const dateText = (iso) => fmtDate(iso);

export const accountText = ({ of, id }) => (of ? `${of} · ${id}` : id);

// One document's value in words, "" for none.
export function valueText(value) {
  if (!value) return '';
  if (value.refs) return value.refs.map((r) => r.name).join(', ');
  if (value.account) return accountText(value.account);
  if (value.date) return dateText(value.date);
  if (value.amount) return amountText(value.amount);
  return value.text || '';
}
