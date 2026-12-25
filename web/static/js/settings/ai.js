import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { date, plural, sgroup, head, status, select, dialog, submitter, confirmDialog, addCleanup, savebar, reload } from './ui.js';

const PROVIDERS = [['anthropic', 'Anthropic'], ['openai', 'OpenAI']];
const STEPS = [
  ['read', 'Read scans', 'Turns photos and scanned PDFs into text.'],
  ['classify', 'File documents', 'Writes the title, date, sender, type, tags, person and collection.'],
  ['embed', 'Search by meaning', 'Finds “car insurance” even when the page says “motor policy”. Changing it prepares every document again in the background; searching for words keeps working.'],
];

// The last list each provider gave, shown on a later visit while it is asked again. Kept in the browser too,
// so a reload shows a saved model by its name at once.
const lastLists = {};
try {
  const kept = JSON.parse(localStorage.getItem('archive-models'));
  const model = (m) => typeof m?.id === 'string' && typeof m.name === 'string' && Array.isArray(m.purposes);
  for (const [p] of PROVIDERS) if (Array.isArray(kept?.[p]) && kept[p].every(model)) lastLists[p] = kept[p];
} catch { /* private mode or not JSON: no lists yet */ }
const keepLists = () => { try { localStorage.setItem('archive-models', JSON.stringify(lastLists)); } catch { /* lasts until reload */ } };

// The save of a new key and the test after it can each start stopped documents again. No
// number is given when the server withholds one: some are documents the person may not see.
function startedAgain(restarts) {
  if (restarts.some((r) => r && r.documents === undefined)) return ' Waiting documents were started again.';
  const n = restarts.reduce((sum, r) => sum + (r?.documents || 0), 0);
  return n ? ` ${plural(n, 'document', 'documents')} started again.` : '';
}

export async function ai(c, ctx) {
  let s = await api.get('/api/settings/ai');
  // The steps as they were when the page opened, which a save of them names.
  const { version } = s;
  const steps = JSON.parse(JSON.stringify({ read: s.read, classify: s.classify, embed: s.embed }));
  const models = {};
  const failedLists = new Set();
  // Only a provider with a working key is asked, so a fresh install makes no model calls.
  const usable = (provider) => Boolean(provider) && s[provider + '_key'].set && !s[provider + '_key'].needs_reentry;
  const modelsFor = async (provider) => {
    if (!usable(provider)) return [];
    // The promise is kept, so two steps asking at once share one request.
    if (!models[provider]) {
      const asked = api.get('/api/ai/models?provider=' + provider).then((r) => {
        // A key replaced or removed meanwhile has had its list forgotten.
        if (models[provider] === asked) { lastLists[provider] = r.models; keepLists(); }
        return r.models;
      }, () => { if (models[provider] === asked) failedLists.add(provider); return []; });
      models[provider] = asked;
    }
    return models[provider];
  };
  // The banner and the health pill say how the keys are doing, which most calls here change.
  // Never waited for: an answer that does not come must not hold the page.
  const refresh = () => { ctx.refreshMe().catch(() => {}); };
  const bar = savebar(ctx, async () => {
    if (!steps.read.model || !steps.classify.model) throw new Error('Choose a provider and model for Read scans and for File documents.');
    if (steps.embed.provider && !steps.embed.model) throw new Error('Choose a model for search by meaning, or turn it off.');
    s = await api.put('/api/settings/ai', { version, read: steps.read, classify: steps.classify, embed: steps.embed });
    refresh();
  }, () => reload(ctx), () => steps);

  const keyRows = {};
  const redrawKeys = () => Object.values(keyRows).forEach((r) => r.draw());
  // A replaced or removed key may offer other models.
  const forgetModels = (provider) => { delete models[provider]; delete lastLists[provider]; keepLists(); failedLists.delete(provider); };

  const keyRow = (provider, label) => {
    const k = () => s[provider + '_key'];
    const row = h('div', { class: 'srow key' });
    let result;
    // One line says how the key is doing: the newest test, or the last failure until there is one.
    const test = async (saved) => {
      result.replaceChildren();
      // The test says nothing of a restart while reading cannot resume, and then neither does the save's.
      try { const r = await api.post('/api/settings/ai/test', { provider }); result.replaceChildren(status(r.ok ? 'ok' : 'bad', r.message + (r.restarted ? startedAgain([saved, r.restarted]) : ''))); } catch (err) { result.replaceChildren(status('bad', err.message)); }
      refresh();
    };
    const draw = () => {
      const st = k();
      const line = !st.set ? 'No key saved' : st.needs_reentry ? 'Saved, but it needs to be entered again' : `Saved ${date(st.set_at)}`;
      result = h('span', { role: 'status' }, st.last_status && status('bad', st.last_status));
      // A step's model is what there is to ask; with none, only the key is checked.
      const free = !['read', 'classify', 'embed'].some((step) => s[step].provider === provider);
      row.replaceChildren(
        h('div', { class: 'head' }, h('span', { class: 'with-mark' }, h('span', { class: 'avatar small' }, label[0]), label)),
        h('div', { class: 'control' }, h('div', { class: 'secret' }, h('span', { class: 'masked' }, line)),
          h('button', { type: 'button', class: 'btn small', onclick: () => keyDialog(provider, label) }, st.set ? 'Replace' : 'Add key'),
          st.set && h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => test()) }, 'Test'),
          st.set && h('button', { type: 'button', class: 'btn ghost small', onclick: () => confirmDialog(ctx, {
            title: `Remove the ${label} key?`, desc: 'Steps that use it stop working until you add another key.', label: 'Remove',
          }, async () => { s = await api.put('/api/settings/ai', { [provider + '_key']: null }); forgetModels(provider); draw(); drawSteps(); refresh(); }) }, 'Remove')),
        h('p', { class: 'hint' }, st.set && free && h('span', { class: 'key-cost' }, `No saved step uses ${label}, so Test only checks the key, at no cost.`), result));
    };
    draw();
    keyRows[provider] = { draw, test };
    return row;
  };

  // A key saves at once, on its own; step choices stay on the page until you save them.
  const keyDialog = (provider, label) => dialog(ctx, { title: `${s[provider + '_key'].set ? 'Replace' : 'Add'} the ${label} key`, desc: s[`${provider}_key`].set ? 'The new key is stored encrypted and never shown again. The old one stops working as soon as you save.' : 'The key is stored encrypted and never shown again.' }, (close) => {
    const key = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', spellcheck: 'false', 'aria-label': 'API key' });
    const { note, btn } = submitter('Save and test', async () => {
      if (!key.value.trim()) throw new Error('Paste the key first.');
      try {
        s = await api.put('/api/settings/ai', { [provider + '_key']: key.value.trim() });
      } catch (e) {
        // It may have landed: the row behind shows what is held now.
        if (e.unanswered) {
          api.get('/api/settings/ai').then((now) => {
            s = { ...s, anthropic_key: now.anthropic_key, openai_key: now.openai_key };
            redrawKeys();
          }).catch(() => {});
        }
        throw e;
      }
      const { restarted } = s;
      key.value = '';
      close();
      forgetModels(provider);
      keyRows[provider].draw();
      if (!steps.read.provider) { // first key: suggest it for the steps
        steps.read.provider = steps.classify.provider = provider;
        if (provider === 'openai' && !steps.embed.provider) steps.embed.provider = 'openai';
        bar.mark();
      }
      drawSteps();
      await keyRows[provider].test(restarted);
    });
    return { body: [h('label', null, h('span', { class: 'label' }, 'API key'), key), note], foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn] };
  });

  const stepRow = ([k, label, hint]) => {
    const optional = k === 'embed';
    const choices = optional ? [['', 'Off: keyword search only'], ['openai', 'OpenAI']] : [['', 'Choose a provider'], ...PROVIDERS];
    const providerSel = select(choices, steps[k].provider, { 'aria-label': `${label}: provider` });
    const modelSel = h('select', { class: 'field compact auto', 'aria-label': `${label}: model` });
    const tried = h('span', { role: 'status' });
    const tryBtn = h('button', { type: 'button', class: 'btn small', 'aria-label': `Try it: ${label}` }, 'Try it');
    // Offered only for a model that can be asked; an old answer is not about a new choice.
    const offer = () => {
      const p = steps[k].provider;
      tryBtn.hidden = !(usable(p) && steps[k].model);
      tried.replaceChildren();
    };
    tryBtn.addEventListener('click', () => busy(tryBtn, async () => {
      const asked = { step: k, provider: steps[k].provider, model: steps[k].model };
      tried.replaceChildren(status('busy', `Asking ${asked.model}…`));
      let res;
      try { res = await api.post('/api/settings/ai/try', asked); } catch (e) { res = { ok: false, message: e.message }; }
      refresh();
      // The call also tells how the key is doing.
      try {
        const now = await api.get('/api/settings/ai');
        s = { ...s, anthropic_key: now.anthropic_key, openai_key: now.openai_key, read: now.read, classify: now.classify, embed: now.embed };
        redrawKeys();
      } catch { /* the rows keep what they showed */ }
      if (asked.provider === steps[k].provider && asked.model === steps[k].model) tried.replaceChildren(status(res.ok ? 'ok' : 'bad', res.message + (res.restarted ? startedAgain([res.restarted]) : '')));
    }));
    const draw = (all, waiting) => {
      const p = steps[k].provider;
      const list = all.filter((m) => m.purposes.includes(k));
      if (!waiting && !steps[k].model && list[0]) steps[k].model = list[0].id;
      const unchosen = waiting && !steps[k].model;
      const options = unchosen ? [['', 'Loading models…']] : list.map((m) => [m.id, m.name, m.recommended]);
      if (steps[k].model && !options.some(([id]) => id === steps[k].model)) options.unshift([steps[k].model, steps[k].model]);
      if (!options.length) options.push(['', p ? (failedLists.has(p) ? 'Couldn’t list models: check the key' : 'Add a key to choose a model') : optional ? 'No model needed' : 'Choose a provider first']);
      const option = ([id, name]) => h('option', { value: id, selected: id === steps[k].model }, name);
      const best = options.filter(([, , recommended]) => recommended);
      const rest = options.filter(([, , recommended]) => !recommended);
      modelSel.replaceChildren(...(best.length
        ? [h('optgroup', { label: 'Recommended' }, best.map(option)), rest.length ? h('optgroup', { label: 'Others' }, rest.map(option)) : '']
        : rest.map(option)));
      modelSel.value = steps[k].model;
      modelSel.disabled = !usable(p) || unchosen;
    };
    const fill = async () => {
      const p = steps[k].provider;
      // The provider can take seconds to list its models, so what is known already is shown first.
      // A kept list may outlast its key, removed from another browser.
      draw((usable(p) && lastLists[p]) || [], usable(p));
      offer();
      const all = await modelsFor(p);
      // Another provider may have been chosen while this list was on its way.
      if (p !== steps[k].provider) return;
      // With no fresh list, the kept one still names the chosen model.
      if (failedLists.has(p) && steps[k].model && lastLists[p]) return;
      const shown = steps[k].model;
      draw(all, false);
      if (steps[k].model !== shown) offer();
    };
    providerSel.addEventListener('change', async () => {
      steps[k].provider = providerSel.value;
      steps[k].model = '';
      await fill();
      drawNote();
      bar.mark();
    });
    modelSel.addEventListener('change', () => { steps[k].model = modelSel.value; offer(); bar.mark(); });
    fill();
    return h('div', { class: 'srow step' }, h('div', { class: 'head' }, h('span', null, label)), h('div', { class: 'control' }, providerSel, modelSel, tryBtn),
      h('div', { class: 'hint step-notes' }, h('span', null, hint), tried));
  };

  const stepsBox = h('div');
  const keyword = h('p', { class: 'hint keyword-note', role: 'status' });
  const drawNote = () => {
    const turnOn = usable('openai') ? 'Choose OpenAI for it above' : s.openai_key.set ? 'Enter the OpenAI key again' : 'Add an OpenAI key';
    keyword.textContent = steps.embed.provider === 'openai' ? '' : `Search by meaning is off, so search matches keywords only. ${turnOn} to turn it on.`;
  };
  const drawSteps = () => { stepsBox.replaceChildren(...STEPS.map(stepRow)); drawNote(); };
  drawSteps();

  c.append(head('AI providers', 'Keys are stored encrypted and never shown again. You can replace or remove them.'),
    sgroup('Keys', '', PROVIDERS.map(([p, l]) => keyRow(p, l))),
    sgroup('What it does', '', [stepsBox, keyword]),
    h('p', { class: 'hint cost-note' }, 'Test and Try it each send one very small paid request.'));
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
