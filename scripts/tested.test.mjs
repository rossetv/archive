import assert from 'node:assert/strict';
import { test } from 'node:test';
import { proof } from './tested.mjs';

const repo = 'someone/thing';
const sha = 'merge-commit';

// GitHub's answers for a merge that is proven, changed by each case.
const answers = () => ({
  pulls: [{ number: 7, merged_at: '2026-01-01T00:00:00Z', merge_commit_sha: sha, base: { ref: 'main' }, head: { sha: 'head', repo: { full_name: repo } } }],
  pushed: { tree: { sha: 'tree' }, parents: [{ sha: 'before' }, { sha: 'head' }] },
  tip: { tree: { sha: 'tree' } },
  compared: { merge_base_commit: { sha: 'before' }, files: [{ filename: 'web/static/app.js' }] },
  runs: [{ id: 30, run_number: 3, status: 'completed', conclusion: 'success', event: 'pull_request', head_sha: 'head', path: '.github/workflows/ci.yml', repository: { full_name: repo }, head_repository: { full_name: repo } }],
  jobs: [{ name: 'go tests (rest)', conclusion: 'success' }, { name: 'browser (webkit-phone 1/2)', conclusion: 'success' }, { name: 'merge', conclusion: 'skipped' }],
  old: 'before',
});

const ask = (change) => {
  const given = answers();
  change(given);
  const paths = {
    [`commits/${sha}/pulls?per_page=100`]: given.pulls,
    [`git/commits/${sha}`]: given.pushed,
    'git/commits/head': given.tip,
    'compare/before...head': given.compared,
    'actions/workflows/ci.yml/runs?head_sha=head&event=pull_request&per_page=100': { workflow_runs: given.runs },
    'actions/runs/30/jobs?per_page=100': { jobs: given.jobs, total_count: given.total ?? given.jobs?.length },
  };
  return proof(async (path) => {
    if (!paths[path]) throw new Error(`GitHub answered 404 to ${path}`);
    return paths[path];
  }, repo, sha, given.old);
};

test('a merge of the tree a run passed is proven', async () => {
  assert.equal(await ask(() => {}), 7);
  assert.equal(await ask(({ runs }) => runs.push({ ...runs[0], run_number: 2, conclusion: 'failure' })), 7);
});

const doubts = {
  'no pull request': (a) => { a.pulls = []; },
  'a pull request merged as another commit': (a) => { a.pulls[0].merge_commit_sha = 'other'; },
  'a pull request still open': (a) => { a.pulls[0].merged_at = null; },
  'a pull request into another branch': (a) => { a.pulls[0].base.ref = 'next'; },
  'a fork': (a) => { a.pulls[0].head.repo.full_name = 'other/thing'; },
  'a deleted fork': (a) => { a.pulls[0].head.repo = null; },
  'another tree': (a) => { a.tip.tree.sha = 'other'; },
  'no trees': (a) => { a.pushed.tree = {}; a.tip.tree = {}; },
  'a head without all of main': (a) => { a.compared.merge_base_commit.sha = 'older'; },
  'new dependencies': (a) => { a.compared.files.push({ filename: 'go.sum' }); },
  'a list of files cut short': (a) => { a.compared.files = Array(300).fill({ filename: 'a' }); },
  'no run': (a) => { a.runs = []; },
  'a red run': (a) => { a.runs[0].conclusion = 'failure'; },
  'a cancelled run': (a) => { a.runs[0].conclusion = 'cancelled'; },
  'a red run after a green one': (a) => { a.runs.push({ ...a.runs[0], run_number: 4, conclusion: 'failure' }); },
  'a run under way': (a) => { a.runs.push({ ...a.runs[0], run_number: 2, status: 'in_progress', conclusion: null }); },
  'a run of another event': (a) => { a.runs[0].event = 'workflow_dispatch'; },
  'a run of a fork': (a) => { a.runs[0].head_repository.full_name = 'other/thing'; },
  'browser tests that were skipped': (a) => { a.jobs[1].conclusion = 'skipped'; },
  'no Go tests in the run': (a) => { a.jobs.shift(); },
  'a list of jobs cut short': (a) => { a.total = 101; },
  'a commit that does not stand on main': (a) => { a.old = 'other'; },
  'not knowing what main was': (a) => { a.old = ''; },
  'an answer with a part missing': (a) => { delete a.compared.files; },
  'an API error': (a) => { a.tip = null; },
};

for (const [name, change] of Object.entries(doubts)) {
  test(`${name} is not proven`, async () => {
    await assert.rejects(ask(change));
  });
}
