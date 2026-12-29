// AI: who does each of the three jobs, and the two keys that pay for it. A model is saved as soon as it is chosen; a
// key is typed, tried and then saved.
import { h } from '../dom.js';
import { api } from '../api.js';
import { icon } from '../icons.js';
import * as reads from './reads.js';
import { held, saveNow, serverForm } from './save.js';
import { confirmDialog, date, plural, say } from './ui.js';
import { button, dot, item, part, textButton, tileHead, trouble } from './parts.js';
import { UNPAID, unpaid } from './advice.js';

const PROVIDERS = { anthropic: 'Anthropic', openai: 'OpenAI' };
const JOBS = [
  ['read', 'Reads your scans', 'Turns photos and paper into text'],
  ['classify', 'Files your documents', 'Writes the title, date, folder and details'],
  ['embed', 'Searches by meaning', 'Finds “boiler repair” when you type “heating”'],
];
const OFF = 'Off: match words only';
const LOADING = 'Loading models…';
const UNLISTED = 'Couldn’t list models: check the key';
const POLL_MS = 5000;

const keyOf = (s, provider) => s[`${provider}_key`];
const noKeys = (s) => !Object.keys(PROVIDERS).some((p) => keyOf(s, p).set);
const plain = ({ provider, model }) => ({ provider, model });
// The server's sentences point to this page, which is where they are read.
const here = (text) => text.replace(/;\s*replace it in Settings, AI/, '').replace(/(in|under) Settings, AI/, 'here').replace(/([^.!?])$/, '$1.');
const KEY_REFUSED = /refused the key|refused this key|key was refused|refused access/;

// The save of a key and a test can each start stopped documents again. No number is given when the server withholds
// one: some are documents the person may not see.
function startedAgain(restarted) {
  if (!restarted) return '';
  if (restarted.documents === undefined) return ' Waiting documents were started again.';
  return restarted.documents ? ` ${plural(restarted.documents, 'document', 'documents')} started again.` : '';
}

// The last list each provider gave, kept in the browser: the menus are full at once while it is asked again.
const lastLists = {};
try {
  const kept = JSON.parse(localStorage.getItem('archive-models'));
  const model = (m) => typeof m?.id === 'string' && typeof m.name === 'string' && Array.isArray(m.purposes);
  for (const p of Object.keys(PROVIDERS)) if (Array.isArray(kept?.[p]) && kept[p].every(model)) lastLists[p] = kept[p];
} catch { /* private mode or not JSON: no lists yet */ }
const keepLists = () => { try { localStorage.setItem('archive-models', JSON.stringify(lastLists)); } catch { /* lasts until reload */ } };
// How often each provider's key has changed here: a list asked for before is not kept, whichever panel asked.
const changes = {};

// The panel is taller while there is something to say above the jobs.
let tall = false;

export const tile = {
  open: 'Open AI',
  load: () => reads.ai(),
  draw: (s, { state }) => {
    const bad = state.problem?.state === 'bad' && state.problem.summary;
    tall = Boolean(bad) || noKeys(s);
    let [tone, word, line] = ['ok', 'Working', s.embed.provider ? 'Reads, files and searches' : 'Reads and files; searches by words'];
    if (bad) [tone, word, line] = ['bad', 'Stopped', /model/.test(bad) ? here(bad) : KEY_REFUSED.test(bad) ? 'A key was refused' : UNPAID.test(bad) ? unpaid(bad).short : here(bad)];
    else if (noKeys(s)) [tone, word, line] = ['warn', 'No key yet', 'Nothing is read without one'];
    else if (!s.read.provider || !s.classify.provider) [tone, word, line] = ['warn', 'Not set up', 'Choose a model'];
    return [tileHead('AI', h('p', { class: ['state', tone === 'bad' && 'bad'] }, dot(tone), word)), h('p', { class: 'sb-quiet', title: line }, line)];
  },
};

export const panel = {
  title: 'AI', sub: 'Archive pays for the AI with your own keys.', width: 900, height: () => (tall ? 700 : 600), styles: ['ai'],

  async fill(p, arg) {
    const health = () => reads.health().then((r) => r.parts.find((x) => x.key === 'ai'), () => undefined);
    let [s, state] = await Promise.all([reads.ai(), health()]);
    tall = state?.state === 'bad' || noKeys(s);

    const usable = (provider) => Boolean(provider) && keyOf(s, provider).set && !keyOf(s, provider).needs_reentry;
    // The names the server has seen a model listed under: all there is to show before a list comes.
    const names = new Map();
    const learn = () => { for (const [k] of JOBS) if (s[k].name) names.set(`${s[k].provider}/${s[k].model}`, s[k].name); };
    learn();
    const learnListed = (provider, models) => { for (const m of models) if (!names.has(`${provider}/${m.id}`)) names.set(`${provider}/${m.id}`, m.name); };
    const named = ({ provider, model }) => names.has(`${provider}/${model}`) && `${PROVIDERS[provider]} · ${names.get(`${provider}/${model}`)}`;

    /* ---------- the providers' lists ---------- */

    // A provider's models, or 'failed'; nothing yet while it is asked and none is kept. A kept list whose key has
    // gone is not used.
    const lists = {};
    for (const [x, models] of Object.entries(lastLists)) if (usable(x)) { lists[x] = models; learnListed(x, models); }
    const asked = {};
    // Those whose kept list stands because asking again failed.
    const stale = new Set();
    // Only a provider with a working key is asked, so a fresh install makes no model calls.
    const list = (provider) => {
      const then = changes[provider];
      asked[provider] ??= api.get(`/api/ai/models?provider=${provider}`).then((r) => r.models, () => 'failed');
      const mine = asked[provider];
      return mine.then((got) => {
        // A key replaced or removed meanwhile has had its list forgotten.
        if (asked[provider] !== mine || changes[provider] !== then) return 'gone';
        if (got !== 'failed') {
          lists[provider] = lastLists[provider] = got;
          keepLists();
          stale.delete(provider);
          learnListed(provider, got);
        } else if (lists[provider] && lists[provider] !== 'failed') stale.add(provider);
        else lists[provider] = 'failed';
        if (p.open) drawJobs(true);
        return got;
      });
    };
    // A replaced or removed key may offer other models.
    const forget = (provider) => {
      changes[provider] = (changes[provider] || 0) + 1;
      delete asked[provider];
      delete lists[provider];
      delete lastLists[provider];
      stale.delete(provider);
      keepLists();
      // Nor does what a job was tried with hold for another key.
      for (const [step] of JOBS) if (chosen(step).provider === provider) rows[step].said.replaceChildren();
    };

    /* ---------- the jobs ---------- */

    // Choices that cannot be saved yet: reading and filing are only saved together.
    let pending = {};
    // Those on their way, which stand in the menus whatever is read meanwhile.
    let going = {};
    const chosen = (step) => going[step] || pending[step] || s[step];

    const rows = Object.fromEntries(JOBS.map(([step, title, why]) => {
      const select = h('select', { class: 'field', 'aria-label': title, 'data-now': true });
      const none = h('span', { class: 'hint none' });
      const tryIt = textButton('Try it', () => tryJob(step), 'try');
      tryIt.setAttribute('aria-label', `Try it: ${title}`);
      const said = h('p', { class: 'said', role: 'status' });
      const row = h('div', { class: 'item sb-job' }, h('div', null, h('b', null, title), h('span', null, why)), none, select, tryIt);
      select.addEventListener('change', () => pick(step, select.value));
      return [step, { el: h('div', { class: 'job-box', 'data-job': step }, row, said), row, select, none, tryIt, said }];
    }));
    const note = h('p', { class: 'hint jobs-note', role: 'status' });
    // A first key has models chosen with it, and so starts paid work: its form says so before the press.
    const firstPick = () => !chosen('read').provider && !chosen('classify').provider;
    const warnings = new Set();

    const tell = (el, ok, text) => el.replaceChildren(...(text ? [h('span', { class: ['result', !ok && 'bad'] }, dot(ok ? 'ok' : 'bad'), h('span', null, text))] : []));

    function drawJob([step]) {
      const { select, none, tryIt } = rows[step];
      const choice = chosen(step);
      const providers = (step === 'embed' ? ['openai'] : Object.keys(PROVIDERS)).filter(usable);
      const off = step === 'embed' && !choice.provider;
      const bare = noKeys(s) || (!providers.length && (off || !choice.provider));
      none.hidden = !bare;
      none.textContent = step === 'embed' ? OFF : 'Needs a key';
      select.hidden = bare;
      tryIt.hidden = bare;
      // Beside a menu it keeps its place, so that the menus stay in one column.
      tryIt.classList.toggle('unseen', Boolean(pending[step]) || !usable(choice.provider));
      if (bare) return;

      const value = choice.provider ? `${choice.provider}/${choice.model}` : '';
      const loading = providers.some((x) => !lists[x]);
      const offered = providers.flatMap((x) => (Array.isArray(lists[x]) ? lists[x] : []).filter((m) => m.purposes.includes(step))
        .map((m) => ({ value: `${x}/${m.id}`, label: (`${x}/${m.id}` === value && named(choice)) || `${PROVIDERS[x]} · ${m.name}`, recommended: m.recommended })));
      const option = (o) => h('option', { value: o.value, disabled: o.disabled }, o.label);
      const first = [];
      if (step === 'embed') first.push({ value: '', label: OFF });
      else if (!choice.provider) first.push({ value: '', label: loading ? LOADING : 'Choose a model', disabled: true });
      if (choice.provider && !offered.some((o) => o.value === value)) {
        const name = named(choice);
        // Never the id: a model nobody has a name for is waited for, or said to be unknown.
        const unknown = !usable(choice.provider) ? `${PROVIDERS[choice.provider]} · needs a key`
          : !lists[choice.provider] ? LOADING : lists[choice.provider] === 'failed' ? UNLISTED : `${PROVIDERS[choice.provider]} · a model no longer listed`;
        first.push({ value, label: name || unknown, disabled: !name });
      }
      const best = offered.filter((o) => o.recommended);
      const rest = offered.filter((o) => !o.recommended);
      select.replaceChildren(...first.map(option),
        ...(best.length ? [h('optgroup', { label: 'Recommended' }, best.map(option)), rest.length ? h('optgroup', { label: 'Others' }, rest.map(option)) : ''] : rest.map(option)),
        ...(loading && value ? [option({ value: 'loading', label: LOADING, disabled: true })] : []));
      select.value = value;
    }

    // What comes late never changes a menu somebody may have open: it is drawn once they have left it.
    function drawJobs(late) {
      for (const job of JOBS) {
        const { select } = rows[job[0]];
        if (late && select === document.activeElement && [...select.options].some((o) => !o.disabled && !o.selected)) {
          select.addEventListener('blur', () => drawJob(job), { once: true });
        } else drawJob(job);
      }
      const notes = [];
      const failed = Object.keys(PROVIDERS).some((x) => usable(x) && lists[x] === 'failed');
      if (failed && JOBS.some(([k]) => named(chosen(k)) || !chosen(k).provider)) notes.push(`${UNLISTED}.`);
      if ([...stale].some(usable)) notes.push('Couldn’t refresh the model list.');
      if (Object.keys(pending).length) notes.push('Choose a model for reading and one for filing, and they are saved together.');
      if (!noKeys(s) && !usable('openai') && !chosen('embed').provider) {
        notes.push(`Search by meaning needs OpenAI: ${keyOf(s, 'openai').set ? 'enter its key again' : 'add an OpenAI key'} to turn it on.`);
      }
      note.textContent = notes.join(' ');
      note.hidden = !notes.length;
      for (const el of warnings) el.hidden = !firstPick();
    }

    // then() follows a save, while the panel is still there.
    async function save(steps, at, from, then) {
      going = { ...going, ...steps };
      const settle = () => { for (const k of Object.keys(steps)) if (going[k] === steps[k]) delete going[k]; };
      const done = (answer) => {
        settle();
        // The panel may have been closed since: the save is made and the tile read anew all the same.
        if (!p.open) { p.ctx.refreshMe().catch(() => {}); return; }
        s = answer;
        learn();
        pending = {};
        if (from) tell(rows[from].said, true, startedAgain(answer.restarted).trim());
        drawJobs();
        poll();
        after();
        then?.();
      };
      await saveNow(p, 'ai', (copy) => { for (const [k, choice] of Object.entries(steps)) copy[k] = plain(choice); },
        { at, done, undo: () => { pending = {}; going = {}; drawJobs(); } });
      settle();
    }

    function set(step, choice) {
      const next = { ...pending, [step]: choice };
      const whole = (k) => (next[k] || s[k]).provider;
      if (!whole('read') || !whole('classify')) {
        pending = next;
        drawJobs();
        return;
      }
      save(next, rows[step].select, step);
    }

    // Another model for search by meaning prepares every document again, which is paid.
    function askEmbed(choice, title, label) {
      confirmDialog(p.ctx, {
        title, label, danger: false, keep: chosen('embed').provider ? 'Keep it as it is' : 'Leave it off', at: rows.embed.row,
        desc: 'Every document is prepared again in the background, which is paid. Searching for words keeps working meanwhile.',
      }, () => { set('embed', choice); });
    }

    function pick(step, value) {
      tell(rows[step].said, true, '');
      const [provider, ...model] = value.split('/');
      const choice = { provider, model: model.join('/') };
      if (step !== 'embed' || !provider) { set(step, choice); return; }
      // The menu stands as saved until the yes.
      drawJob([step]);
      const on = chosen('embed').provider;
      askEmbed(choice, on ? 'Use another model for search by meaning?' : 'Turn on search by meaning?', on ? 'Change it' : 'Turn it on');
    }

    async function tryJob(step) {
      const { tryIt, said } = rows[step];
      const sent = { step, ...plain(chosen(step)) };
      if (tryIt.disabled) return;
      tryIt.disabled = true;
      tryIt.textContent = 'One moment…';
      tell(said, true, '');
      const res = await api.post('/api/settings/ai/try', sent).catch((e) => ({ ok: false, message: e.message }));
      tryIt.disabled = false;
      tryIt.textContent = 'Try it';
      // An answer about another choice is not about this one.
      if (chosen(step).provider === sent.provider && chosen(step).model === sent.model) {
        tell(said, res.ok, res.message + startedAgain(res.restarted));
        say(res.message);
      }
      await heard();
    }

    /* ---------- the keys ---------- */

    const keys = Object.fromEntries(Object.entries(PROVIDERS).map(([provider, label]) => {
      const el = h('div', { class: 'key-box', 'data-key': provider });
      const said = h('p', { class: 'said', role: 'status' });
      let form = null;

      function draw() {
        // What is being typed stays.
        if (form) return;
        const k = keyOf(s, provider);
        const line = k.needs_reentry ? 'Saved, but it needs to be entered again' : k.set ? `Key saved ${date(k.set_at)}` : 'No key';
        const bad = k.set && k.last_status && !/^The key works|worked/.test(k.last_status);
        // With no step using the key, a test only asks whether it is taken.
        const free = k.set && !JOBS.some(([step]) => s[step].provider === provider);
        const act = (text, name, press, kind) => {
          const b = kind === 'words' ? textButton(text, press) : button(text, press, kind);
          b.setAttribute('aria-label', name);
          return b;
        };
        const row = item('key', label, bad ? here(k.last_status) : line,
          h('div', { class: 'acts' },
            k.set && act('Test', `Test the ${label} key`, () => test(), 'words'),
            act(k.set ? 'Replace' : 'Add key', `${k.set ? 'Replace' : 'Add'} the ${label} key`, () => open(), k.set ? 'small ghost' : noKeys(s) && provider === 'anthropic' ? 'small primary' : 'small'),
            k.set && act('Remove', `Remove the ${label} key`, () => remove(row), 'small ghost')));
        if (bad) row.querySelector(':scope > div > span').classList.add('bad');
        if (bad && !k.needs_reentry) row.querySelector('div').append(h('span', { class: 'since' }, line));
        if (free) row.querySelector('div').append(h('span', null, 'No step uses it, so Test only checks the key, at no cost.'));
        el.replaceChildren(row, said);
      }

      async function test() {
        const b = el.querySelector('.sb-words');
        if (!b || b.disabled) return;
        b.disabled = true;
        b.textContent = 'One moment…';
        tell(said, true, '');
        const res = await api.post('/api/settings/ai/test', { provider }).catch((e) => ({ ok: false, message: e.message }));
        tell(said, res.ok, here(res.message) + startedAgain(res.restarted));
        say(res.message);
        await heard();
        // The row may say the same by now.
        if (el.querySelector('span.bad')?.textContent === here(res.message)) tell(said, true, '');
        el.querySelector('.sb-words')?.focus({ preventScroll: true });
      }

      function remove(row) {
        confirmDialog(p.ctx, { title: `Remove the ${label} key?`, desc: 'Steps that use it stop working until you add another key.', label: 'Remove', at: row }, async () => {
          const done = (answer) => {
            s = answer;
            forget(provider);
            tell(said, true, '');
            drawAll();
            after();
          };
          await saveNow(p, 'ai', (copy) => { copy[`${provider}_key`] = null; }, { at: row, done });
        });
      }

      function close() {
        form = null;
        draw();
        el.querySelector('.acts .btn')?.focus({ preventScroll: true });
      }

      function open() {
        if (form) { form.querySelector('input').focus(); return; }
        const field = h('input', { class: 'field', type: 'password', autocomplete: 'off', spellcheck: 'false', placeholder: 'Paste the key', 'aria-label': `${label} key` });
        let restarted;
        const first = !s.read.provider && !s.classify.provider;
        const hadOpenAI = keyOf(s, 'openai').set;
        let tried;
        const bar = serverForm(p, 'ai', {
          label: 'Save and test', done: 'Saved.',
          fields(copy) {
            const typed = field.value.trim();
            if (!typed) return { missing: 'Paste the key first.', at: field };
            copy[`${provider}_key`] = typed;
            return undefined;
          },
          test: async (body) => { tried = await api.post('/api/settings/ai/test', { provider, key: body[`${provider}_key`] }); return tried; },
          // A key the provider refuses cannot be saved at all.
          anyway: (result) => !result.refused && !result.error,
          // What follows from a new key starts with its save, so that closing the panel does not stop it.
          async put(body) {
            const answer = await api.put('/api/settings/ai', body);
            forget(provider);
            s = answer;
            if (usable(provider)) suggest(provider, first, provider === 'openai' && !hadOpenAI);
            return answer;
          },
          then(answer) {
            // A choice of models may have been saved since.
            s = held('ai');
            restarted = answer.restarted;
            field.value = '';
            close();
            tell(said, true, `${tried?.ok ? 'The key works.' : 'Saved.'}${startedAgain(restarted)}`);
            drawAll();
            after();
          },
        });
        const warning = h('small', { class: 'hint', hidden: !firstPick() },
          'Archive then chooses a model for reading and one for filing, and starts on the documents that wait. This uses your key.');
        warnings.add(warning);
        form = h('form', { class: 'inline-form', onsubmit: (e) => { e.preventDefault(); bar.querySelector('.btn.primary')?.click(); } },
          field, warning, h('small', { class: 'hint' }, 'Stored encrypted, and never shown again.'), bar);
        // The foot's own Cancel turns a page back, and here there is none.
        bar.addEventListener('click', (e) => { if (e.target.closest('.finish button')?.textContent === 'Cancel') { p.clean(form); close(); } });
        el.querySelector('.acts')?.remove();
        el.append(form);
        said.remove();
        field.focus({ preventScroll: true });
        form.scrollIntoView({ block: 'nearest' });
      }

      draw();
      return [provider, { el, draw, open, test }];
    }));

    // A new key's list is asked for, and with a first key a model is chosen for reading and filing and saved.
    async function suggest(provider, first, offerSearch) {
      const got = await list(provider);
      if (got === 'gone' || got === 'failed') return;
      const best = (step) => {
        const fit = got.filter((m) => m.purposes.includes(step));
        const m = fit.find((x) => x.recommended) || fit[0];
        return m && { provider, model: m.id };
      };
      const thenSearch = () => {
        const embed = offerSearch && best('embed');
        if (embed && p.open && !s.embed.provider && s.read.provider && s.classify.provider) askEmbed(embed, 'Turn on search by meaning?', 'Turn it on');
      };
      if (first && !s.read.provider && !s.classify.provider && !Object.keys(pending).length) {
        const read = best('read');
        const classify = best('classify');
        if (read && classify) await save({ read, classify }, undefined, undefined, thenSearch);
        return;
      }
      thenSearch();
    }

    /* ---------- what is wrong, and what is being done ---------- */

    const top = part('top-note', () => {
      if (state?.state === 'bad') {
        const text = here(state.summary);
        const provider = Object.keys(PROVIDERS).find((x) => text.includes(PROVIDERS[x]));
        const [next, act] = /^Enter/.test(text) ? ['Documents wait until it is entered again.', 'Enter the key']
          : /^Add/.test(text) ? ['Documents wait until there is one.', 'Add the key']
            : /model/.test(text) ? ['Documents wait, and start again once another model is saved.']
              : KEY_REFUSED.test(text) ? ['Documents wait to be read and filed. They go on by themselves once a new key is saved.', 'Replace the key']
                : UNPAID.test(text) ? [`${unpaid(text).fix}, then press Test. Documents wait until you do.`, 'Test']
                  : ['Nothing is lost; documents waiting for the AI are tried again.'];
        return trouble(text, next, act && provider && button(act, () => keys[provider][act === 'Test' ? 'test' : 'open'](), 'small'));
      }
      return noKeys(s) && h('p', { class: 'hint' }, 'Without a key nothing is read or filed. Make one at Anthropic or OpenAI, and paste it under Your keys.');
    });

    const reindex = h('div', { class: 'reindex', role: 'status' });
    let timer;
    // The panel was filled anew or closed: an answer still on its way starts no further round.
    let over = false;
    function paint() {
      const { running, percent } = s.reindex;
      const bar = h('div', { class: 'bar-line', 'aria-hidden': 'true' }, h('i'));
      bar.firstChild.style.width = `${percent}%`;
      reindex.replaceChildren(...(running ? [h('p', { class: 'hint' }, `Rebuilding the search index: ${percent}%. Searching for words keeps working.`), bar] : []));
    }
    function poll() {
      clearTimeout(timer);
      if (over) return;
      paint();
      if (!s.reindex.running) return;
      timer = setTimeout(async () => {
        try { s = { ...s, reindex: (await reads.ai()).reindex }; } catch { /* asked again next time */ }
        poll();
      }, POLL_MS);
    }
    p.onClose(() => { over = true; clearTimeout(timer); });

    function drawAll() {
      drawJobs();
      for (const k of Object.values(keys)) k.draw();
      top.draw();
      poll();
      for (const x of Object.keys(PROVIDERS)) if (usable(x)) list(x);
    }

    // The banner at the top of every page and the line above the board tell how the keys are doing.
    async function after() {
      p.ctx.refreshMe().catch(() => {});
      state = await health();
      if (p.open) top.draw();
    }
    // A test or a try tells how a key is doing, and may have started documents again.
    async function heard() {
      // A save may have been answered while this was on its way: save.js keeps the newer of the two.
      try { await reads.ai(); s = held('ai'); } catch { /* the rows keep what they showed */ }
      p.changed('ai');
      if (!p.open) return;
      learn();
      drawJobs();
      for (const k of Object.values(keys)) k.draw();
      await after();
    }

    p.dirty(() => Object.keys(pending).length > 0);
    drawAll();
    p.body.replaceChildren(h('div', { class: 'sb-one' }, top,
      h('h3', { class: 'big' }, 'Who does what'), h('div', { class: 'items' }, JOBS.map(([step]) => rows[step].el)), note, reindex,
      h('h3', { class: 'big' }, 'Your keys'), h('div', { class: 'items' }, Object.values(keys).map((k) => k.el)),
      h('p', { class: 'hint' }, 'Test and Try it each send one very small paid request.')));
    const asks = Object.keys(PROVIDERS).find((x) => x === String(arg || '').toLowerCase());
    if (asks) keys[asks].open();
  },
};
