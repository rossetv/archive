// Says whether the commit pushed to main holds the very tree a pull request's CI run passed, so that CI
// need not test it again. Writes tested=true to GITHUB_OUTPUT only when every part of that is proven.
import { appendFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

// Their hashes key the Go caches of the test jobs, which pull requests find only when a run on main fills them.
const CACHE_KEYS = ['go.mod', 'go.sum', 'test/browser/package-lock.json', 'internal/taxonomy/kinds.go', 'internal/devtools/standin/main.go'];

const need = (proven, otherwise) => {
  if (!proven) throw new Error(otherwise);
};
const same = (a, b) => typeof a === 'string' && a !== '' && a === b;

// Resolves to the number of the pull request whose run proves it, and rejects with what is not proven.
// get takes a path below the repository's in GitHub's API; old is what main was before the push.
export async function proof(get, repo, sha, old) {
  const merged = (await get(`commits/${sha}/pulls?per_page=100`))
    .filter((pull) => pull.merged_at && same(pull.merge_commit_sha, sha) && pull.base.ref === 'main');
  need(merged.length === 1, 'the commit is not the merge of one pull request');
  const [pull] = merged;
  need(same(pull.head.repo?.full_name, repo), 'the pull request is from a fork');
  const head = pull.head.sha;

  const pushed = await get(`git/commits/${sha}`);
  const tip = await get(`git/commits/${head}`);
  need(same(pushed.tree.sha, tip.tree.sha), "the commit's tree is not that of the pull request's head");

  // With main's tip before the merge already in the head, merging the two, as the run did, gives the head's tree.
  const before = pushed.parents[0].sha;
  need(same(before, old), 'the commit does not stand on what main was before the push');
  const compared = await get(`compare/${before}...${head}`);
  need(same(compared.merge_base_commit.sha, before), "the pull request's head did not have all of main");
  need(compared.files.length < 300, 'too many files changed to list them all');
  const keys = compared.files.filter((file) => CACHE_KEYS.includes(file.filename));
  need(!keys.length, `${keys.map((file) => file.filename).join(', ')} changed, so main has to fill new caches`);

  const runs = (await get(`actions/workflows/ci.yml/runs?head_sha=${head}&event=pull_request&per_page=100`)).workflow_runs;
  need(runs.length, 'CI has no run for the head of the pull request');
  need(runs.every((run) => run.status === 'completed'), 'a CI run for the head of the pull request has not ended');
  const last = runs.reduce((a, b) => (b.run_number > a.run_number ? b : a));
  need(last.event === 'pull_request' && same(last.head_sha, head) && last.path === '.github/workflows/ci.yml',
    'the run found is not the one asked for');
  need(same(last.repository?.full_name, repo) && same(last.head_repository?.full_name, repo), 'the run is from a fork');
  need(last.conclusion === 'success', `the last CI run for the head of the pull request ended in ${last.conclusion}`);
  // A run is a success, too, when its tests were skipped.
  const { jobs, total_count: total } = await get(`actions/runs/${last.id}/jobs?per_page=100`);
  need(jobs.length === total, 'too many jobs to list them all');
  for (const kind of ['go tests (', 'browser (']) {
    const tests = jobs.filter((job) => job.name.startsWith(kind));
    need(tests.length && tests.every((job) => job.conclusion === 'success'), `not every "${kind}…)" passed in that run`);
  }
  return pull.number;
}

async function main({ BEFORE, GITHUB_API_URL, GITHUB_REPOSITORY, GITHUB_SHA, GITHUB_TOKEN, GITHUB_OUTPUT }) {
  const get = async (path) => {
    const answer = await fetch(`${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/${path}`, {
      headers: { Authorization: `Bearer ${GITHUB_TOKEN}`, Accept: 'application/vnd.github+json' },
      signal: AbortSignal.timeout(20_000),
    });
    if (!answer.ok) throw new Error(`GitHub answered ${answer.status} to ${path}`);
    return answer.json();
  };
  let tested = false;
  try {
    const pull = await proof(get, GITHUB_REPOSITORY, GITHUB_SHA, BEFORE);
    console.log(`Pull request #${pull} passed CI on this very tree: it is not tested again.`);
    tested = true;
  } catch (error) {
    console.log(`Testing everything: ${error.message}.`);
  }
  appendFileSync(GITHUB_OUTPUT, `tested=${tested}\n`);
}

if (import.meta.url === pathToFileURL(process.argv[1]).href) await main(process.env);
