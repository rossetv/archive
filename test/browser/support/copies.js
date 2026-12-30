// The papers that are each here twice (the stand-in's -copies), and the question about them.
const { expect } = require('@playwright/test');
const { bar } = require('./pile');
const { ready } = require('./helpers');

const ASKS = 'Which scan do you want to keep?';

const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const answers = (page) => bar(page).locator('[data-answer]');
const toast = (page) => page.locator('.toasts');
const pair = (page) => page.locator('.rv-pair');
const scan = (page, side) => pair(page).locator(`[data-copy="${side}"]`);
const asks = (page) => expect(bar(page).getByRole('heading')).toHaveText(ASKS);

// The papers that wait for this person, as the server lists them.
const waiting = async (page) => (await (await page.request.get('/api/documents?status=needs&limit=200')).json()).documents;

// The id of the paper asked about, by the file its new scan came in as.
async function asking(page, slug) {
  const doc = (await waiting(page)).find((d) => d.cause === 'copy' && (d.file === `${slug}-scan.pdf`));
  expect(doc, `no question about ${slug}`).toBeTruthy();
  return doc.id;
}

// The grown pile on one pair, ready to be answered.
async function open(page, slug) {
  const id = await asking(page, slug);
  await page.goto(`/#/review/${id}`);
  await asks(page);
  await expect(page.locator('.dk-grown .rv-pair')).toBeVisible();
  await ready(page);
  return id;
}

// Where the answer of the pair on the paper id is sent.
const answerPath = async (page, id) => `/api/copies/${(await (await page.request.get(`/api/documents/${id}/review`)).json()).copy.id}/answer`;

// Every request from here on that could change something.
function writes(page) {
  const sent = [];
  page.on('request', (r) => { if (!['GET', 'HEAD'].includes(r.method())) sent.push(`${r.method()} ${new URL(r.url()).pathname}`); });
  return sent;
}

module.exports = { ASKS, answerPath, answers, asking, asks, button, open, pair, scan, toast, waiting, writes };
