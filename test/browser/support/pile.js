// The papers that wait for an answer, as the page is told of them.
const bar = (page) => page.getByRole('region', { name: 'What needs a look' });

// change gets the papers that wait and returns those the page hears of. Each has a question of its own, or those
// refused for one same reason would be asked about once.
async function rows(page, change = (docs) => docs) {
  const own = (docs) => change(docs.map((d) => ({ ...d, cause: 'doubt', can_retry: false })));
  const answer = (made) => async (route) => {
    try {
      const response = await route.fetch();
      await route.fulfill({ response, json: made(await response.json()) });
    } catch (e) {
      // A page that has gone, or a test that has ended, no longer waits for this answer.
      if (!/disposed|closed|Test ended/.test(e.message)) throw e;
    }
  };
  await page.route('**/api/documents?status=needs*', answer((json) => ({ ...json, documents: own(json.documents) })));
  await page.route(/\/api\/activity(\?|$)/, answer((json) => {
    const needs_look = own(json.needs_look);
    return { ...json, needs_look, needs_look_total: json.needs_look_total + needs_look.length - json.needs_look.length };
  }));
}

// Asked in the answers' place before something typed is lost.
const leaving = (page) => bar(page).getByRole('group', { name: 'Leave without filing?' });
// To another screen; closing the grown pile only goes back to the desk.
const leave = (page) => page.evaluate(() => { location.hash = '#/library'; });
// The small papers of the grown pile.
const small = (page) => page.getByRole('navigation', { name: 'The pile' }).getByRole('button');

module.exports = { bar, rows, leaving, leave, small };
