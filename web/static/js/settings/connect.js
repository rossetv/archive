// How a person connects their own Claude, in the words of Claude's help pages.
import { h } from '../dom.js';
import { copyline } from './ui.js';

const GUIDE = 'https://github.com/rossetv/archive/blob/main/docs/cloudflare.md';

export const step = (n, ...body) => h('div', { class: 'rule' }, h('span', { class: 'num' }, n), h('div', { class: 'body' }, body));
export const value = (ctx, label, text) => h('div', { class: 'value' }, h('span', { class: 't2' }, label), copyline(ctx, text, label.toLowerCase()));
export const note = (...text) => h('div', { class: 's' }, text);

// url is the public address of the connector, empty while none is set; mode is 'sso' behind a gateway.
export function connectSteps(ctx, { url, mode }) {
  const address = url || location.origin + '/mcp';
  return [
    step(1, 'In Claude, on claude.ai or in its app, open Customize, then Connectors. Choose + Add, then Add custom connector.',
      note('On a Team or Enterprise plan, an owner first adds it for everyone under Organization settings, Connectors (Add, Custom, Web), with the address and name below. Then find it under Customize, Connectors and go to step 3.')),
    step(2, 'Enter this address as the server URL and choose Continue. Give it this name, keep the sign-in method Claude found, and choose Add.',
      value(ctx, 'Address', address),
      value(ctx, 'Name', 'Archive'),
      note('The address has to be public and start with https://, or Claude cannot reach it.'),
      !url && note('This is the address you are using now.', ctx.can('manage_settings') && ' Set the public address under Sign-in so Claude gets one that works from anywhere.')),
    step(3, 'Choose Connect next to it, sign in to Archive as yourself and allow Claude.',
      mode === 'sso' && note('Your gateway signs Claude in. It needs extra set-up there: see the ', h('a', { href: GUIDE, target: '_blank', rel: 'noreferrer' }, 'guide'), '.')),
    step(4, 'So that Claude can add files, open Claude’s own settings (not Archive’s), then Capabilities. Turn on Code execution and file creation (also called Create and edit files) and Allow network egress, and add this domain under Additional allowed domains.',
      value(ctx, 'Upload domain', new URL(address).hostname),
      note('On a Team or Enterprise plan, an owner does this under Organization settings, Capabilities. Claude’s menus change now and then: search its settings for “allowed domains”.')),
    step(5, 'Try it: in a new chat, ask Claude “What is in my Archive?”'),
  ];
}
