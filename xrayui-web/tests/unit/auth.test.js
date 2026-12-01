'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
process.env.XRAY_CORE_HELPER_SOCKET = '/unused-test-helper.sock';
const { createApp } = require('../../app');

async function listen(app) { const server = app.listen(0, '127.0.0.1'); await new Promise(resolve => server.once('listening', resolve)); return { url: `http://127.0.0.1:${server.address().port}`, close: () => new Promise(resolve => server.close(resolve)) }; }
test('web authentication gates APIs, initializes from token and enforces CSRF', async t => {
  let initialized = false, session = '', csrf = '';
  const helperClient = { async request(method, path, options = {}) {
    if (path === '/v1/web/auth/status') return { initialized };
    if (path === '/v1/web/auth/initialize') { assert.equal(options.body.token, 'one-time'); initialized = true; session = 'session'; csrf = 'csrf'; return { sessionToken: session, csrfToken: csrf, expiresAt: Math.floor(Date.now()/1000)+3600 }; }
    if (path === '/v1/web/auth/validate') return { valid: options.body.sessionToken === session && (!options.body.requireCSRF || options.body.csrfToken === csrf) };
    if (path === '/v1/ready') return { status: 'ready', checks: [] };
    throw new Error(`${method} ${path}`);
  }};
  const app = createApp({ helperClient, bootstrapToken: '', controlEnabled: true }); const web = await listen(app); t.after(web.close);
  assert.equal((await fetch(`${web.url}/`, { redirect: 'manual' })).status, 302);
  const init = await fetch(`${web.url}/api/auth/initialize`, { method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({token:'one-time',login:'admin',password:'long-test-password'}) });
  assert.equal(init.status, 200); const cookies = init.headers.getSetCookie(); const cookieHeader = cookies.map(value => value.split(';')[0]).join('; ');
  assert.equal((await fetch(`${web.url}/`, { headers:{cookie:cookieHeader} })).status, 200);
  assert.equal((await fetch(`${web.url}/api/unknown`, { method:'POST', headers:{cookie:cookieHeader,'Content-Type':'application/json'}, body:'{}' })).status, 403);
});
