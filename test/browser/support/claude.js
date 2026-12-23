const { createHash, randomBytes } = require('node:crypto');
const { expect } = require('@playwright/test');

const CALLBACK = 'https://claude.ai/api/mcp/auth_callback';

// Connects Claude as the signed-in person, as claude.ai does, and returns a way to use its tools.
async function connectClaude(page) {
  const { client_id } = await (await page.request.post('/oauth/register', { data: { client_name: 'Claude', redirect_uris: [CALLBACK] } })).json();
  const verifier = randomBytes(32).toString('base64url');
  const challenge = createHash('sha256').update(verifier).digest('base64url');
  const asked = new URLSearchParams({ client_id, redirect_uri: CALLBACK, response_type: 'code', code_challenge: challenge, code_challenge_method: 'S256' });
  const consent = await (await page.request.get(`/oauth/authorize?${asked}`)).text();
  const form = Object.fromEntries([...consent.matchAll(/<input type="hidden" name="(\w+)" value="([^"]*)">/g)].map(([, name, value]) => [name, value]));
  const allowed = await page.request.post('/oauth/authorize', { form: { ...form, decision: 'allow' }, maxRedirects: 0 });
  const code = new URL(allowed.headers().location).searchParams.get('code');
  const token = await page.request.post('/oauth/token', { form: { grant_type: 'authorization_code', client_id, redirect_uri: CALLBACK, code, code_verifier: verifier } });
  const { access_token } = await token.json();
  return async (name, args) => {
    const res = await page.request.post('/mcp', {
      headers: { Authorization: `Bearer ${access_token}`, Accept: 'application/json, text/event-stream' },
      data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } },
    });
    const body = await res.json();
    expect(body.result?.isError || !body.result, JSON.stringify(body)).toBeFalsy();
    return body.result;
  };
}

module.exports = { connectClaude };
