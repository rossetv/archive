// The account button, signing in with password and code, and ways for a session to end.
const { expect } = require('@playwright/test');
const { readsAnswered } = require('./reads');

const account = (page) => page.getByRole('button', { name: /^Account:/ });

// scope is the page, or the "Sign in again" dialog over it.
async function signIn(scope, standin, who) {
  const { email, password } = standin.info[who];
  await scope.getByLabel('Email').fill(email);
  await scope.getByLabel('Password').fill(password);
  await scope.getByRole('button', { name: 'Continue' }).click();
  const { code } = await standin.control('/totp', { user: who });
  // The sixth digit sends the form.
  await scope.getByLabel('Code', { exact: true }).fill(code);
}

// A page picture still on its way as a session ends is refused, and the browser logs that. Call before the page loads.
const answerFirstPages = (page) => page.route('**/api/documents/*/{thumb*,pages/*}', (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>' }));

// A read of Settings still on its way as the session ends is refused, which the browser logs.
async function boardRead(page) {
  await expect(page.locator('.board .tile')).not.toHaveCount(0);
  await expect(page.locator('.board .tile.waiting, .spanel .filling')).toHaveCount(0);
}

// The session is gone from under the page. A read still on its way then is refused, which the browser logs.
async function dropSession(page) {
  await readsAnswered(page);
  await page.context().clearCookies();
}

// The server's answer to sign-out, made up: the worker's tests share their sessions, so none is really ended.
async function endsSession(page, status = 204) {
  await page.route('**/api/logout', async (route) => {
    await dropSession(page);
    await route.fulfill({ status, json: status === 204 ? undefined : { error: 'No session' } });
  });
}

async function signOutFromMenu(page) {
  await account(page).click();
  await page.getByRole('menuitem', { name: 'Sign out' }).click();
}

// A request from the app itself, which is what notices that a session has ended.
const ask = (page, path) => page.evaluate((p) => {
  window.got ||= [];
  window.appModule('api.js').then((m) => m.api.get(p)).then(() => window.got.push('ok'), () => window.got.push('refused'));
}, path);

// A passkey check that completes only when the test calls window.touch(). WebKit keeps no property set on
// navigator.credentials itself.
async function slowPasskey(page) {
  await page.route(/\/api\/(stepup|login\/passkey)\/begin$/, (route) => route.fulfill({ json: { ceremony: 'c', options: { publicKey: { challenge: 'AAAA' } } } }));
  await page.evaluate(() => {
    const bytes = new Uint8Array(4).buffer;
    const get = () => new Promise((resolve) => {
      window.touch = () => resolve({ id: 'a', rawId: bytes, type: 'public-key', response: { clientDataJSON: bytes, authenticatorData: bytes, signature: bytes } });
    });
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: { get } });
  });
}

async function touch(page) {
  await page.waitForFunction(() => window.touch);
  await page.evaluate(() => window.touch());
}

// Anything the page was about to send has been sent once a later request of its own is answered.
const quiet = (page) => page.evaluate(async () => {
  await new Promise((resolve) => setTimeout(resolve));
  await fetch('/healthz');
});

module.exports = { account, answerFirstPages, signIn, dropSession, endsSession, signOutFromMenu, ask, behindAGateway, slowPasskey, touch, quiet, boardRead };

// The server's answer about who is signed in says a gateway does the signing in.
async function behindAGateway(page) {
  await page.route('**/api/me', async (route) => {
    try {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), mode: 'sso' } });
    } catch (e) {
      // A page that has reloaded, or a test that has ended, no longer waits for this answer.
      if (!/disposed|closed|Test ended/.test(e.message)) throw e;
    }
  });
}
