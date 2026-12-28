// On CI, WebKit can draw no frame for seconds on the first document of a run, and a page's picture is asked for only
// once it does. This draws one, by looking only, so that no test is the one that waits.
async function drawOne(browser, standin) {
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const { info, url } = standin;
    if (info.mode === 'access') await context.setExtraHTTPHeaders({ 'Cf-Access-Jwt-Assertion': info.alex.access_jwt });
    else await context.addCookies([{ name: '__Host-archive', value: info.alex.session, domain: new URL(url).hostname, path: '/', secure: true, httpOnly: true, sameSite: 'Lax' }]);
    const page = await context.newPage();
    const drawn = (selector) => page.waitForFunction((s) => [...document.querySelectorAll(s)].some((img) => img.naturalWidth > 0), selector, { timeout: 60_000 });
    await page.goto(`${url}/#/library?sort=newest`);
    await drawn('.l-card img');
    const { documents } = await (await page.request.get(`${url}/api/documents`)).json();
    await page.goto(`${url}/#/doc/${documents[0].id}`);
    await drawn('.reader img');
  } finally {
    await context.close();
  }
}

module.exports = { drawOne };
