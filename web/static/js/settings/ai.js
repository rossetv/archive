import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { date, sgroup, head, status, select, dialog, submitter, confirmDialog, addCleanup, savebar, reload } from './ui.js';

const PROVIDERS = [['anthropic', 'Anthropic'], ['openai', 'OpenAI']];
const STEPS = [
  ['read', 'Reading scans', 'Turns photos and scanned PDFs into text.'],
  ['classify', 'Classifying', 'Writes the title, date, sender, type, tags, person and collection.'],
  ['embed', 'Search by meaning', 'Changing this rebuilds the search index in the background. Keyword search keeps working.'],
];

export async function ai(c, ctx) {
  let s = await api.get('/api/settings/ai');
  const steps = JSON.parse(JSON.stringify({ read: s.read, classify: s.classify, embed: s.embed }));
  const models = {};
  const failedLists = new Set();
  // Only a provider with a working key is asked, so a fresh install makes no model calls.
  const usable = (provider) => Boolean(provider) && s[provider + '_key'].set && !s[provider + '_key'].needs_reentry;
  const modelsFor = async (provider) => {
    if (!usable(provider)) return [];
    // The promise is kept, so two steps asking at once share one request.
    if (!models[provider]) {
      models[provider] = api.get('/api/ai/models?provider=' + provider).then((r) => r.models, () => { failedLists.add(provider); return []; });
    }
    return models[provider];
  };
  const bar = savebar(ctx, async () => {
    if (!steps.read.model || !steps.classify.model) throw new Error('Choose a provider and model for reading and for classifying.');
    if (steps.embed.provider && !steps.embed.model) throw new Error('Choose a model for search by meaning, or turn it off.');
    s = await api.put('/api/settings/ai', { read: steps.read, classify: steps.classify, embed: steps.embed });
    reload(ctx);
  }, () => reload(ctx));

  const keyRow = (provider, label) => {
    const k = () => s[provider + '_key'];
    const row = h('div', { class: 'srow' });
    const draw = () => {
      const st = k();
      const line = !st.set ? 'No key saved' : st.needs_reentry ? 'Saved, but it needs to be entered again' : `Saved ${date(st.set_at)}`;
      const result = h('span', { role: 'status' });
      row.replaceChildren(
        h('div', { class: 'head' }, h('span', { class: 'with-mark' }, h('span', { class: 'avatar small' }, label[0]), label)),
        h('div', { class: 'control' }, h('div', { class: 'secret' }, h('span', { class: 'masked' }, line)),
          h('button', { type: 'button', class: 'btn small', onclick: () => keyDialog(provider, label, draw) }, st.set ? 'Replace' : 'Add key'),
          st.set && h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
            result.replaceChildren();
            try { const r = await api.post('/api/settings/ai/test', { provider }); result.append(status(r.ok ? 'ok' : 'bad', r.message)); } catch (err) { result.append(status('bad', err.message)); }
          }) }, 'Test'),
          st.set && h('button', { type: 'button', class: 'btn ghost small', onclick: () => confirmDialog(ctx, {
            title: `Remove the ${label} key?`, desc: 'Steps that use it stop working until you add another key.', label: 'Remove',
          }, async () => { s = await api.put('/api/settings/ai', { [provider + '_key']: null }); draw(); drawSteps(); }) }, 'Remove')),
        h('p', { class: 'hint' }, st.last_status && status('bad', st.last_status), result));
    };
    draw();
    return row;
  };

  // A key saves at once, on its own; step choices stay on the page until you save them.
  const keyDialog = (provider, label, redraw) => dialog(ctx, { title: `${s[provider + '_key'].set ? 'Replace' : 'Add'} the ${label} key`, desc: 'The new key is stored encrypted and never shown again. The old one stops working as soon as you save.' }, (close) => {
    const key = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', spellcheck: 'false', 'aria-label': 'API key' });
    const { note, btn } = submitter('Save and test', async () => {
      if (!key.value.trim()) throw new Error('Paste the key first.');
      s = await api.put('/api/settings/ai', { [provider + '_key']: key.value.trim() });
      key.value = '';
      close();
      redraw();
      if (!steps.read.provider) { // first key: suggest it for the steps
        steps.read.provider = steps.classify.provider = provider;
        if (provider === 'openai' && !steps.embed.provider) steps.embed.provider = 'openai';
        bar.mark();
      }
      drawSteps();
      try { const r = await api.post('/api/settings/ai/test', { provider }); ctx.toast(r.message || (r.ok ? 'The key works.' : 'The key didn’t work.'), { kind: r.ok ? 'ok' : 'bad' }); } catch (e) { ctx.toast(e.message, { kind: 'bad' }); }
    });
    return { body: [h('label', null, h('span', { class: 'label' }, 'API key'), key), note], foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn] };
  });

  const stepRow = ([k, label, hint]) => {
    const optional = k === 'embed';
    const choices = optional ? [['', 'Off: keyword search only'], ['openai', 'OpenAI']] : [['', 'Choose a provider'], ...PROVIDERS];
    const providerSel = select(choices, steps[k].provider, { 'aria-label': `${label}: provider` });
    const modelSel = h('select', { class: 'field compact auto', 'aria-label': `${label}: model` });
    const note = h('p', { class: 'hint' }, hint);
    const fill = async () => {
      const p = steps[k].provider;
      const list = (await modelsFor(p)).filter((m) => m.purposes.includes(k));
      if (!steps[k].model && list[0]) steps[k].model = list[0].id;
      const options = list.map((m) => [m.id, m.name]);
      if (steps[k].model && !options.some(([id]) => id === steps[k].model)) options.unshift([steps[k].model, steps[k].model]);
      if (!options.length) options.push(['', p ? (failedLists.has(p) ? 'Couldn’t list models: check the key' : 'Add a key to choose a model') : optional ? 'No model needed' : 'Choose a provider first']);
      modelSel.replaceChildren(...options.map(([id, name]) => h('option', { value: id, selected: id === steps[k].model }, name)));
      modelSel.value = steps[k].model;
      modelSel.disabled = !usable(p);
    };
    providerSel.addEventListener('change', async () => {
      steps[k].provider = providerSel.value;
      steps[k].model = '';
      await fill();
      drawNote();
      bar.mark();
    });
    modelSel.addEventListener('change', () => { steps[k].model = modelSel.value; bar.mark(); });
    fill();
    return h('div', { class: 'srow' }, h('div', { class: 'head' }, h('span', null, label)), h('div', { class: 'control' }, providerSel, modelSel), note);
  };

  const stepsBox = h('div');
  const keyword = h('p', { class: 'hint', role: 'status' });
  const drawNote = () => { keyword.textContent = steps.embed.provider === 'openai' ? '' : 'Search by meaning is off, so search matches keywords only. Add an OpenAI key to turn it on.'; };
  const drawSteps = () => { stepsBox.replaceChildren(...STEPS.map(stepRow)); drawNote(); };
  drawSteps();

  c.append(head('AI providers', 'Keys are stored encrypted and never shown again. You can replace or remove them.'),
    sgroup('Keys', '', PROVIDERS.map(([p, l]) => keyRow(p, l))),
    sgroup('Which model does each step', '', [stepsBox, keyword]));
  const progress = h('div', { class: 'reindex', role: 'status' });
  c.append(progress);
  const paint = () => {
    progress.replaceChildren(...(s.reindex.running ? [status('busy', `Rebuilding the search index: ${s.reindex.percent}%`)] : []));
  };
  paint();
  let timer = null;
  const poll = () => {
    if (!s.reindex.running) return;
    timer = setTimeout(async () => {
      try { s = { ...s, reindex: (await api.get('/api/settings/ai')).reindex }; paint(); } catch { /* try again next time */ }
      poll();
    }, 5000);
  };
  poll();
  addCleanup(() => clearTimeout(timer));
}
