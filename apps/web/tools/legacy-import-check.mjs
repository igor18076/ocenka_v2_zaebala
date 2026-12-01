#!/usr/bin/env node
/*
 * Проверка пользовательского импорта данных старого приложения (AC16/LA21)
 * через реальный HTTP-стек: вход в Dex как org_admin, затем preview → import →
 * повторный import (идемпотентность) → история импортов → наличие проектов.
 *
 * Запуск: node apps/web/tools/legacy-import-check.mjs --password <dev-пароль>
 */
import { readFileSync, writeFileSync } from 'node:fs';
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
if (!password) {
  console.error('нужен --password (OIDC_DEV_USER_PASSWORD из .env)');
  process.exit(2);
}

// Уникальные legacy-id на каждый запуск: проверка идемпотентности выполняется
// повторной отправкой ТОГО ЖЕ файла в рамках одного прогона.
const runId = String(Date.now()).slice(-6);
const legacyId1 = 900000 + Number(runId);
const legacyId2 = legacyId1 + 1;

const sample = {
  schema: 'ocenka.legacy.v1',
  source_db: 'legacy-check.sqlite',
  exported_at: '2026-01-01T00:00:00Z',
  counts: { objects: 2, analogs: 1, object_documents: 1 },
  data: {
    objects: [
      {
        id: legacyId1, title: 'Проверка импорта: квартира', address: 'г. Москва, ул. Проверочная, 1',
        type: 'Квартира', area: 61.4, floors: 9, year: 2005, cadastral: '77:01:0009001:1',
        purpose: 'жилое', client: 'ООО «Проверка»', cond: 'хорошее',
      },
      {
        id: legacyId2, title: 'Проверка импорта: дом', address: 'МО, пос. Проверочный, д. 2',
        type: 'Жилой дом', area: 180, floors: 2, year: 2018, cadastral: '50:20:0009002:2',
      },
    ],
    analogs: [{ id: 1, object_id: legacyId1 }],
    object_documents: [{ object_id: legacyId1, name: 'выписка.pdf', size: 2048 }],
  },
};

const results = [];
let failures = 0;
function check(name, ok, detail) {
  results.push({ name, ok, detail });
  if (!ok) failures += 1;
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ' — ' + detail : ''}`);
}

const browser = await puppeteer.launch({
  executablePath: chromePath, headless: 'new', args: ['--no-sandbox'],
});
const page = await browser.newPage();
await page.goto(base + '/#/dashboard', { waitUntil: 'networkidle2' });
const signedIn = await page.evaluate(() => {
  const btn = Array.from(document.querySelectorAll('button, a')).find((el) => /войти/i.test(el.innerText || ''));
  if (!btn) return false;
  btn.click();
  return true;
});
if (signedIn) {
  await page.waitForSelector('input[name="login"], #login', { timeout: 30000 });
  await page.type((await page.$('input[name="login"]')) ? 'input[name="login"]' : '#login', email, { delay: 10 });
  await page.type((await page.$('input[name="password"]')) ? 'input[name="password"]' : '#password', password, { delay: 10 });
  await Promise.all([
    page.waitForNavigation({ waitUntil: 'networkidle2', timeout: 30000 }).catch(() => null),
    page.click('button[type="submit"], #submit'),
  ]);
  await new Promise((r) => setTimeout(r, 2000));
}
check('вход выполнен', !page.url().includes('/dex/'), page.url());

// UI-сценарий: загрузка файла через карточку «Импорт из старого приложения».
const uiSample = JSON.parse(JSON.stringify(sample));
uiSample.data.objects[0].id = legacyId1 + 1000;
uiSample.data.objects[0].title = 'UI-проверка: квартира';
uiSample.data.objects[1].id = legacyId2 + 1000;
uiSample.data.objects[1].title = 'UI-проверка: дом';
const uiSamplePath = resolve('.cache/legacy-ui-sample.json');
writeFileSync(uiSamplePath, JSON.stringify(uiSample));

await page.goto(base + '/#/admin', { waitUntil: 'networkidle2' });
await new Promise((r) => setTimeout(r, 1500));
// Онбординг показывается при первом входе и перекрывает содержимое — закрываем.
await page.evaluate(() => {
  const skip = Array.from(document.querySelectorAll('button')).find((b) => (b.innerText || '').trim() === 'Пропустить');
  if (skip) skip.click();
});
await new Promise((r) => setTimeout(r, 500));
const uploadInput = await page.$('input[data-testid="legacy-file"]');
check('UI: карточка импорта доступна', !!uploadInput);
if (uploadInput) {
  await uploadInput.uploadFile(uiSamplePath);
  await new Promise((r) => setTimeout(r, 400));
  const previewButton = await page.evaluateHandle(() => Array.from(document.querySelectorAll('button'))
    .find((btn) => (btn.innerText || '').trim() === 'Проверить'));
  await previewButton.asElement().click();
  await new Promise((r) => setTimeout(r, 1500));
  const previewText = await page.evaluate(() => document.body.innerText);
  check('UI: предпросмотр показал проекты', /Проектов:\s*2/.test(previewText), previewText.match(/Проектов:\s*\d+/)?.[0] || '');
  const importButton = await page.evaluateHandle(() => Array.from(document.querySelectorAll('button'))
    .find((btn) => (btn.innerText || '').trim() === 'Импортировать'));
  await importButton.asElement().click();
  await new Promise((r) => setTimeout(r, 2500));
  const afterImport = await page.evaluate(() => document.body.innerText);
  check('UI: импорт завершён', /Импорт завершён/.test(afterImport), afterImport.match(/Создано:\s*\d+[^\n]*/)?.[0] || '');
  check('UI: таблица результатов показана', /UI-проверка: квартира/.test(afterImport));
}

const call = async (method, path, body) => page.evaluate(async (m, p, b) => {
  const resp = await fetch('/api/v1' + p, {
    method: m,
    credentials: 'same-origin',
    headers: b ? { 'Content-Type': 'application/json' } : {},
    body: b ? JSON.stringify(b) : undefined,
  });
  let data = null;
  try { data = await resp.json(); } catch { data = null; }
  return { status: resp.status, data };
}, method, path, body ?? null);

const payload = sample;
const preview = await call('POST', '/legacy/import/preview', payload);
check('предпросмотр: 200', preview.status === 200, `status=${preview.status}`);
check('предпросмотр: 2 проекта', preview.data?.project_count === 2, `count=${preview.data?.project_count}`);
check('предпросмотр: схема распознана', preview.data?.schema === 'ocenka.legacy.v1', String(preview.data?.schema));
check('предпросмотр: конфликтов нет', Array.isArray(preview.data?.conflicts) && preview.data.conflicts.length === 0,
  JSON.stringify(preview.data?.conflicts));
check('предпросмотр: документы отмечены', preview.data?.documents_count === 1, `docs=${preview.data?.documents_count}`);
check('предпросмотр: неподдерживаемые перечислены', preview.data?.unsupported?.analogs === 1,
  JSON.stringify(preview.data?.unsupported));

const first = await call('POST', '/legacy/import', payload);
check('импорт: 201', first.status === 201, `status=${first.status}`);
check('импорт: создано 2 проекта', first.data?.created === 2, `created=${first.data?.created}`);
check('импорт: исходник сохранён в S3', typeof first.data?.source_key === 'string' && first.data.source_key.startsWith('legacy/'),
  String(first.data?.source_key));

const second = await call('POST', '/legacy/import', payload);
check('повторный импорт: 200', second.status === 200, `status=${second.status}`);
check('повторный импорт: без дубликатов', second.data?.created === 2 && /уже импортирован/.test(String(second.data?.note)),
  `created=${second.data?.created} note=${second.data?.note}`);

const history = await call('GET', '/legacy/imports');
check('история импортов: есть запись', history.status === 200 && (history.data?.items?.length || 0) >= 1,
  `items=${history.data?.items?.length}`);

const projects = await call('GET', '/projects?limit=100');
const codes = (projects.data?.items || []).map((p) => p.code);
check('проекты созданы с ожидаемыми кодами', codes.includes('LEG-' + legacyId1) && codes.includes('LEG-' + legacyId2),
  `codes=${codes.filter((c) => c.startsWith('LEG-')).join(',')}`);

const bad = await call('POST', '/legacy/import/preview', { schema: 'unknown', data: {} });
check('некорректный файл отклонён', bad.status === 200 && bad.data?.valid === false, `status=${bad.status} valid=${bad.data?.valid}`);

await browser.close();
writeFileSync(resolve('.cache/legacy-import-check.json'),
  JSON.stringify({ generated_at: new Date().toISOString(), results, failures }, null, 2));
console.log(`\nИтого: ${results.length} проверок, ${failures} провалено`);
process.exit(failures === 0 ? 0 : 1);
