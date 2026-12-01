'use strict';
document.addEventListener('DOMContentLoaded', async () => {
  const form = document.querySelector('#auth-form'), title = document.querySelector('#auth-title'), description = document.querySelector('#auth-description'), confirmRow = document.querySelector('#confirm-row'), errorBox = document.querySelector('#auth-error');
  const token = new URLSearchParams(location.hash.slice(1)).get('token') || '';
  history.replaceState(null, '', '/auth.html');
  let initialized = true;
  try { const response = await fetch('/api/auth/status'); const status = await response.json(); initialized = status.initialized === true; } catch { errorBox.textContent = 'Состояние авторизации недоступно.'; errorBox.hidden = false; }
  if (!initialized) { title.textContent = 'Создание администратора'; description.textContent = token ? 'Задайте логин и пароль для постоянного доступа.' : 'Откройте одноразовую ссылку, созданную установщиком или CLI.'; confirmRow.hidden = false; form.elements.confirm.required = true; if (!token) form.querySelector('button').disabled = true; form.elements.password.autocomplete = 'new-password'; }
  form.addEventListener('submit', async event => { event.preventDefault(); errorBox.hidden = true; const login = form.elements.login.value, password = form.elements.password.value; if (!initialized && password !== form.elements.confirm.value) { errorBox.textContent = 'Пароли не совпадают.'; errorBox.hidden = false; return; } try { const response = await fetch(initialized ? '/api/auth/login' : '/api/auth/initialize', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({ login, password, ...(!initialized ? { token } : {}) }) }); const result = await response.json(); if (!response.ok) throw new Error(result.message || 'Вход не выполнен'); location.replace('/'); } catch (error) { errorBox.textContent = error.message; errorBox.hidden = false; } });
});
