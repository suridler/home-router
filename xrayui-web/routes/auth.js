'use strict';
const express = require('express');
const { asyncHandler } = require('../lib/async-handler');

const SESSION_COOKIE = 'xrayui_session';
const CSRF_COOKIE = 'xrayui_csrf';
function cookies(req) { return Object.fromEntries(String(req.headers.cookie || '').split(';').map(v => v.trim()).filter(Boolean).map(v => { const i = v.indexOf('='); return i < 0 ? [v, ''] : [v.slice(0, i), decodeURIComponent(v.slice(i + 1))]; })); }
function cookie(name, value, { httpOnly = true, maxAge } = {}) { return `${name}=${encodeURIComponent(value)}; Path=/; SameSite=Strict${httpOnly ? '; HttpOnly' : ''}${maxAge === undefined ? '' : `; Max-Age=${maxAge}`}`; }
function clearCookies(res) { res.append('Set-Cookie', cookie(SESSION_COOKIE, '', { maxAge: 0 })); res.append('Set-Cookie', cookie(CSRF_COOKIE, '', { httpOnly: false, maxAge: 0 })); }
async function validate(backend, req, requireCSRF = false) { const values = cookies(req); if (!values[SESSION_COOKIE]) return false; const result = await backend.helperClient.request('POST', '/v1/web/auth/validate', { body: { sessionToken: values[SESSION_COOKIE], csrfToken: req.get('x-csrf-token') || '', requireCSRF } }); return result.valid === true; }
function setSession(res, result) { const maxAge = Math.max(0, result.expiresAt - Math.floor(Date.now() / 1000)); res.append('Set-Cookie', cookie(SESSION_COOKIE, result.sessionToken, { maxAge })); res.append('Set-Cookie', cookie(CSRF_COOKIE, result.csrfToken, { httpOnly: false, maxAge })); }

function registerAuthRoutes(app, backend) {
  const router = express.Router();
  router.get('/api/auth/status', asyncHandler(async (_req, res) => res.json(await backend.helperClient.request('GET', '/v1/web/auth/status'))));
  router.post('/api/auth/initialize', asyncHandler(async (req, res) => { const result = await backend.helperClient.request('POST', '/v1/web/auth/initialize', { body: { token: req.body?.token || '', login: req.body?.login || '', password: req.body?.password || '' } }); setSession(res, result); res.json({ ok: true }); }));
  router.post('/api/auth/login', asyncHandler(async (req, res) => { const result = await backend.helperClient.request('POST', '/v1/web/auth/login', { body: { login: req.body?.login || '', password: req.body?.password || '' } }); setSession(res, result); res.json({ ok: true }); }));
  router.post('/api/auth/logout', asyncHandler(async (req, res) => { const values = cookies(req); if (!await validate(backend, req, true)) return res.status(403).json({ ok: false, code: 'csrf_invalid', message: 'CSRF token is invalid' }); if (values[SESSION_COOKIE]) await backend.helperClient.request('POST', '/v1/web/auth/logout', { body: { sessionToken: values[SESSION_COOKIE] } }); clearCookies(res); res.json({ ok: true }); }));
  app.use(router);
  return asyncHandler(async (req, res, next) => {
    const requireCSRF = !['GET', 'HEAD', 'OPTIONS'].includes(req.method);
    if (await validate(backend, req, requireCSRF)) return next();
    if (req.path.startsWith('/api/')) return res.status(requireCSRF ? 403 : 401).json({ ok: false, code: requireCSRF ? 'csrf_invalid' : 'authentication_required', message: requireCSRF ? 'CSRF token is invalid' : 'Authentication required' });
    res.redirect('/auth.html');
  });
}
module.exports = { registerAuthRoutes, cookies, validate };
