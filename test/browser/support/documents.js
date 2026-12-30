const { randomInt, randomUUID } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { expect } = require('@playwright/test');

const word = () => Array.from({ length: 3 }, () => 'bdfgklmnprstvz'[randomInt(14)] + 'aeiou'[randomInt(5)]).join('');

// The sample letter followed by made-up paragraphs, so that no two read like two scans of one paper.
function newPDF(standin) {
  const sample = fs.readFileSync(path.join(standin.info.samples, 'born-digital-1page.pdf'), 'latin1');
  const own = Array.from({ length: 14 }, () => `(${Array.from({ length: 8 }, word).join(' ')}) Tj T* `).join('');
  // The text is the file's last object, so only its length and the start of the table after it move.
  const longer = sample.replace(/\/Length \d+ >>\nstream\n([\s\S]*?)ET\nendstream/, (_, body) => `/Length ${body.length + own.length + 2} >>\nstream\n${body}${own}ET\nendstream`);
  const pdf = longer.replace(/startxref\n\d+/, `startxref\n${longer.indexOf('\nxref\n') + 1}`);
  return { name: `letter-${randomUUID().slice(0, 8)}.pdf`, mimeType: 'application/pdf', buffer: Buffer.from(pdf, 'latin1') };
}

async function filed(page, id) {
  // Filing is the server's own work, which a busy machine can hold up for longer than a page takes.
  await expect.poll(async () => (await (await page.request.get(`/api/documents/${id}`)).json()).status, { timeout: 20_000 }).not.toBe('processing');
  return (await page.request.get(`/api/documents/${id}`)).json();
}

// A filed document of the test's own, under a title nothing else has, for tests that change one.
async function addDocument(page, standin) {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const added = await page.request.post('/api/documents', { headers, multipart: { files: newPDF(standin) } });
  expect(added.ok(), await added.text()).toBe(true);
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  const title = `Own letter ${randomUUID().slice(0, 8)}`;
  const renamed = await page.request.patch(`/api/documents/${id}`, { headers, data: { title } });
  expect(renamed.ok(), await renamed.text()).toBe(true);
  return { id, title };
}

module.exports = { newPDF, filed, addDocument };
