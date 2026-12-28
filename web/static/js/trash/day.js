// A day laid out, or Claude's papers: the papers of the address, in the tray's place.
import { h } from '../dom.js';
import { asked, days, may, kept, redraw } from './state.js';
import { where, stepBack } from './place.js';
import { paper } from './paper.js';
import * as words from './words.js';

function heading(day, papers) {
  if (day === 'claude') return 'Can these go?';
  if (papers.some((d) => d.agreed_at)) return `Goes on ${words.longDay(day)}`;
  return `Thrown away ${words.longDay(words.dayOf(papers[0].moved_at))}`;
}

export function drawDay() {
  const { day, paper: grown } = where();
  if (!day) return null;
  const found = day === 'claude' ? { papers: asked(), left: null } : days().find((d) => d.day === day);
  // A search may leave nothing of it.
  if (!found?.papers.length) return grown ? null : h('div', { class: 'td-day', 'data-day': day }, away());
  const { papers, left } = found;
  return h('div', { class: 'td-day', 'data-day': day },
    h('h2', null, heading(day, papers)),
    h('p', { class: 'td-count' }, left === null ? words.papers(papers.length) : words.pileName(papers.length, left)),
    may('restore') && h('button', {
      type: 'button', class: 'btn small', 'data-key': 'day-all',
      onclick: () => { papers.forEach((d) => kept.picked.add(d.id)); kept.picking = true; redraw(); },
    }, 'Select all'),
    away(),
    h('div', { class: 'td-grid' }, papers.map((d) => paper(d))));
}

const away = () => h('button', { type: 'button', class: 'btn small', 'data-key': 'day-away', onclick: stepBack }, 'Put away');
