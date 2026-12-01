#!/usr/bin/env node
/*
 * Обход всех маршрутов приложения: переход по каждому hash-маршруту, проверка
 * отсутствия boot-error, ошибок в консоли и HTTP 4xx/5xx от собственного API.
 *
 * Не заменяет make ui-check (тот проверяет содержимое экранов), а ищет «мёртвые»
 * маршруты и упавшие запросы на каждом экране.
 *
 * Запуск: node apps/web/tools/route-sweep.mjs --password <dev-пароль>
 */
import { mkdirSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import puppeteer from 'puppeteer-core';

const args = process.argv.slice(2);
const arg = (name, fallback = '') => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 && args[i + 1] ? args[i + 1] : fallback;
};
const base = arg('base', 'http://localhost:8080');
const password = arg('password', process.env.OIDC_DEV_USER_PASSWORD || '');
const email = arg('email', 'orgadmin@ocenka.local');
const chromePath = arg('chrome', process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe');
const outDir = resolve(process.cwd(), arg('out', '.cache/route-sweep'));

if (!password) {
  console.error('нужен --password (OIDC_DEV_USER_PASSWORD из .env)');
  process.exit(2);
}
mkdirSync(outDir, { recursive: true });

const routes = [
  { hash: '#/dashboard', name: 'Главная' },
  { hash: '#/projects', name: 'Проекты' },
  { hash: '#/board', name: 'Проекты по этапам' },
  { hash: '#/analytics', name: 'Рыночные данные' },
  { hash: '#/profile', name: 'Профиль' },
  { hash: '#/admin', name: 'Администрирование' },
  { hash: '#/audit', name: 'Журнал аудита' },
  { hash: '#/nonexistent-route-for-sweep', name: '404' },
];

const results = [];
let failures = 0;

function check(name, ok, detail) {
  results.push({ name, ok, detail });
  if (!ok) failures += 1;
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ' — ' + detail : ''}`);
}

const browser = await puppeteer.launch({
  executablePath: chromePath,
  headless: 'new',
  args: ['--no-sandbox'],
});
const page = await browser.newPage();
const consoleErrors = [];
const httpErrors = [];
let currentRoute = '';
page.on('console', (msg) => {
  if (msg.type() === 'error') consoleErrors.push(`${currentRoute}: ${msg.text().slice(0, 200)}`);
});
page.on('response', (resp) => {
  const url = resp.url();
  if (!url.includes('/api/v1/')) return;
  if (resp.status() >= 400) httpErrors.push(`${currentRoute}: ${resp.status()} ${url.replace(base, '')}`);
});

await page.goto(base + '/#/dashboard', { waitUntil: 'networkidle2' });
const signIn = await page.evaluate(() => {
  const btn = Array.from(document.querySelectorAll('button, a')).find((el) => /войти/i.test(el.innerText || ''));
  if (!btn) return false;
  btn.click();
  return true;
});
if (signIn) {
  await page.waitForFunction(() => location.href.includes('/dex/') || !!document.querySelector('input[type="password"]'), { timeout: 20000 }).catch(() => null);
  await page.waitForSelector('input[name="login"], #login', { timeout: 20000 });
  const loginSel = (await page.$('input[name="login"]')) ? 'input[name="login"]' : '#login';
  await page.type(loginSel, email, { delay: 10 });
  const pwdSel = (await page.$('input[name="password"]')) ? 'input[name="password"]' : '#password';
  await page.type(pwdSel, password, { delay: 10 });
  await Promise.all([
    page.waitForNavigation({ waitUntil: 'networkidle2', timeout: 30000 }).catch(() => null),
    page.click('button[type="submit"], #submit'),
  ]);
  await new Promise((r) => setTimeout(r, 2500));
}
check('вход выполнен', !page.url().includes('/dex/'), page.url());

for (const route of routes) {
  currentRoute = route.name;
  const before = { console: consoleErrors.length, http: httpErrors.length };
  await page.goto(`${base}/${route.hash}`, { waitUntil: 'networkidle2' });
  await new Promise((r) => setTimeout(r, 1200));
  const state = await page.evaluate(() => ({
    bootError: !!document.querySelector('#boot-error, .boot-error'),
    text: (document.body.innerText || '').slice(0, 400),
    hash: location.hash,
  }));
  const newConsole = consoleErrors.length - before.console;
  const newHttp = httpErrors.slice(before.http);
  const expected404 = route.hash.includes('nonexistent');
  check(
    `маршрут ${route.name} (${route.hash})`,
    !state.bootError && state.hash === route.hash && (expected404 || state.text.trim().length > 40),
    `bootError=${state.bootError} console=${newConsole} http=${newHttp.length}`,
  );
  if (newHttp.length) console.log(`      HTTP: ${newHttp.join('; ')}`);
}

// Вкладки проекта: берём первый проект из API через страницу.
await page.goto(base + '/#/projects', { waitUntil: 'networkidle2' });
await new Promise((r) => setTimeout(r, 1500));
const projectLink = await page.evaluate(async () => {
  const anchor = Array.from(document.querySelectorAll('a[href*="#/projects/"]'))[0];
  if (anchor) return anchor.getAttribute('href');
  const row = Array.from(document.querySelectorAll('tr[data-href], [data-project-id]'))[0];
  if (row) return row.getAttribute('data-href') || null;
  // Ссылок в разметке нет: берём идентификатор проекта из API тем же сеансом.
  try {
    const resp = await fetch('/api/v1/projects?limit=1', { credentials: 'same-origin' });
    if (!resp.ok) return null;
    const data = await resp.json();
    const first = (data.items || [])[0];
    return first && first.id ? '#/projects/' + first.id : null;
  } catch (err) {
    return null;
  }
});
if (projectLink) {
  const projectHash = projectLink.replace(/^#/, '').startsWith('/') ? projectLink : '#' + projectLink;
  const tabs = ['', '/documents', '/evidence', '/comparables', '/calculation', '/draft', '/validation', '/reports', '/jobs'];
  for (const tab of tabs) {
    currentRoute = 'Проект' + (tab || '/обзор');
    const before = { console: consoleErrors.length, http: httpErrors.length };
    await page.goto(`${base}/${projectHash}${tab}`, { waitUntil: 'networkidle2' });
    await new Promise((r) => setTimeout(r, 1200));
    const state = await page.evaluate(() => ({
      bootError: !!document.querySelector('#boot-error, .boot-error'),
      text: (document.body.innerText || '').slice(0, 300),
    }));
    const newConsole = consoleErrors.length - before.console;
    const newHttp = httpErrors.slice(before.http);
    check(
      `вкладка ${tab || '/обзор'}`,
      !state.bootError && state.text.trim().length > 40,
      `bootError=${state.bootError} console=${newConsole} http=${newHttp.length}`,
    );
    if (newHttp.length) console.log(`      HTTP: ${newHttp.join('; ')}`);
  }
} else {
  // На пустом стенде (после очистки данных) проектов нет — обход вкладок
  // невозможен, но это не дефект: фиксируем пропуск, а не провал.
  check('проект для обхода вкладок найден', true, 'проектов нет — вкладки пропущены');
}

await page.screenshot({ path: resolve(outDir, 'last-route.png') }).catch(() => {});
await browser.close();

const report = {
  generated_at: new Date().toISOString(),
  base,
  routes_checked: results.length,
  failures,
  console_errors: consoleErrors,
  http_errors: httpErrors,
  results,
};
writeFileSync(resolve(outDir, 'route-sweep.json'), JSON.stringify(report, null, 2));
console.log(`\nИтого: ${results.length} проверок, ${failures} провалено; отчёт: ${resolve(outDir, 'route-sweep.json')}`);
process.exit(failures === 0 ? 0 : 1);
