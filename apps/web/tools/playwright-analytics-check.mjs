// Playwright browser check для «Аналитики рынка v2» (Ocenka Web).
//
// Запуск (нужны playwright-core и установленный Chrome):
//   $env:OCENKA_PW = '<пароль>'; node apps/web/tools/playwright-analytics-check.mjs --base http://192.168.0.28:8080
// Опции: --password/OCENKA_PW, --email (appraiser@ocenka.local), --tenant, --base,
//        --chrome/CHROME_PATH, --out (.cache/analytics-check), --strict-backend.
// Результат: .cache/analytics-check/playwright-report.json + screenshots/ + CSV-выгрузка.
//
// Сценарий входит как appraiser, проверяет 6 подразделов (обзор, гео, динамика,
// сравнение, ликвидность, качество), глобальные фильтры и deep-link/reload/Back,
// SVG-карту и bbox, графики и детализацию, сортировку/поиск/пагинацию compare,
// CSV-экспорт (POST /market/analytics/v2/export + download), ошибки консоли/5xx,
// мобильный 390px overflow.
//
// Если backend v2 ещё не развёрнут (404/405/501/503 и нет успешных ответов v2),
// сценарий НЕ падает: пишет понятный отчёт backend_ready=false и завершается с
// кодом 0 (с --strict-backend — с кодом 2). Это позволяет запускать проверку
// до готовности backend.
import { existsSync, mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, '..', '..', '..');
function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] && !process.argv[i + 1].startsWith('--') ? process.argv[i + 1] : fallback;
}

const base = arg('base', process.env.OCENKA_BASE || 'http://localhost:8080').replace(/\/+$/, '');
const email = arg('email', 'appraiser@ocenka.local');
const password = arg('password', process.env.OCENKA_PW || '');
const tenant = arg('tenant', process.env.OCENKA_TENANT || '11111111-1111-4111-8111-111111111111');
const outDir = resolve(repoRoot, arg('out', '.cache/analytics-check'));
const shotsDir = join(outDir, 'screenshots');
const strictBackend = process.argv.includes('--strict-backend');
const chromeCandidates = [
  arg('chrome', process.env.CHROME_PATH || ''),
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  '/usr/bin/google-chrome',
  '/usr/bin/google-chrome-stable',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser'
].filter(Boolean);
const chromePath = chromeCandidates.find((candidate) => existsSync(candidate));

if (!password) {
  console.error('нужен --password или OCENKA_PW (пароль appraiser)');
  process.exit(2);
}
mkdirSync(shotsDir, { recursive: true });

const report = {
  started_at: new Date().toISOString(),
  base,
  backend_ready: null,
  backend_statuses: [],
  checks: [],
  issues: [],
  skipped: [],
  console_errors: [],
  http_errors: [],
  request_failures: [],
  aborted_requests: [],
  v2_responses: [],
  v2_requests: [],
  screens: {},
  summary: null
};

function check(name, ok, detail) {
  report.checks.push({ name, ok: !!ok, detail: detail == null ? '' : String(detail).slice(0, 900) });
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ' — ' + String(detail).slice(0, 260) : ''}`);
}
function skip(name, detail) {
  report.skipped.push({ name, detail: detail == null ? '' : String(detail).slice(0, 800) });
  console.log(`SKIP  ${name}${detail ? ' — ' + String(detail).slice(0, 240) : ''}`);
}
function issue(name, detail) {
  report.issues.push({ name, detail: String(detail || '').slice(0, 800) });
}
async function step(name, fn) {
  try {
    await fn();
  } catch (error) {
    const detail = String(error && (error.stack || error.message || error)).slice(0, 900);
    issue(name, detail);
    check(`${name}: шаг выполнен без исключения`, false, detail);
  }
}

const browser = await chromium.launch({
  headless: true,
  ...(chromePath ? { executablePath: chromePath } : {}),
  args: ['--no-sandbox', '--disable-dev-shm-usage']
});

function attach(page) {
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const text = msg.text().slice(0, 600);
    if (/Failed to load resource/i.test(text)) return; // HTTP codes are collected separately
    report.console_errors.push(text);
  });
  page.on('pageerror', (error) => report.console_errors.push('pageerror: ' + String(error).slice(0, 600)));
  page.on('response', (response) => {
    const url = response.url();
    const status = response.status();
    if (status >= 400) report.http_errors.push({ status, url: url.replace(base, '') });
    if (url.includes('/market/analytics/v2/')) {
      report.v2_responses.push({ kind: url.split('/v2/')[1].split('?')[0], status });
    }
  });
  page.on('request', (request) => {
    const url = request.url();
    if (!url.includes('/market/analytics/v2/') || request.method() !== 'POST') return;
    let body = null;
    try { body = request.postDataJSON(); } catch (error) { body = null; }
    report.v2_requests.push({ kind: url.split('/v2/')[1].split('?')[0], body });
  });
  page.on('requestfailed', (request) => {
    if (!request.url().includes('/market/analytics/v2/')) return;
    const failure = (request.failure() || {}).errorText || '';
    // AbortController штатно отменяет устаревшие запросы при смене фильтров —
    // это не ошибка backend; учитываем отдельно и не валим проверку.
    if (failure === 'net::ERR_ABORTED') {
      report.aborted_requests.push({ url: request.url().replace(base, ''), failure });
      return;
    }
    report.request_failures.push({ url: request.url().replace(base, ''), failure });
  });
}

async function newContext(options = {}) {
  const context = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
    locale: 'ru-RU',
    acceptDownloads: true,
    ...options
  });
  // The onboarding tour is not part of analytics; mark it done so screenshots
  // and clicks are not covered by the dialog. login() still handles it defensively.
  await context.addInitScript(() => {
    try { window.localStorage.setItem('ocenka.onboarding.v1', new Date().toISOString()); } catch (error) { /* noop */ }
  });
  return context;
}

async function login(context) {
  const page = await context.newPage();
  attach(page);
  await page.goto(`${base}/api/v1/auth/login?tenant=${encodeURIComponent(tenant)}`, { waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => {});
  if (page.url().includes('/dex/')) {
    await page.fill('input[name="login"], #login', email);
    await page.fill('input[name="password"], #password', password);
    await Promise.all([
      page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => null),
      page.click('button[type="submit"], #submit')
    ]);
  }
  await page.waitForSelector('.app-shell, #app', { timeout: 30000 }).catch(() => {});
  await page.waitForTimeout(900);
  for (let i = 0; i < 4; i += 1) {
    const skipButton = page.getByRole('button', { name: /Пропустить/i }).first();
    if (await skipButton.count() && await skipButton.isVisible().catch(() => false)) {
      await skipButton.click().catch(() => {});
      await page.waitForTimeout(350);
    } else break;
  }
  const loggedIn = await page.evaluate(() => !!document.querySelector('.app-shell') && !document.querySelector('.login-page'));
  if (!loggedIn) {
    const body = await page.evaluate(() => (document.body.innerText || '').slice(0, 300).replace(/\s+/g, ' ')).catch(() => '');
    throw new Error('Вход appraiser не выполнен (нет .app-shell). ' + body);
  }
  return page;
}

async function shot(page, name, { fullPage = false } = {}) {
  const file = join(shotsDir, `${name}.png`);
  await page.screenshot({ path: file, fullPage }).catch(() => {});
  return file;
}

async function goAnalytics(page) {
  await page.goto(`${base}/#/analytics`, { waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => {});
  await page.waitForSelector('h1', { timeout: 30000 }).catch(() => {});
  await page.waitForTimeout(500);
}

async function waitPanelIdle(page, timeout = 65000) {
  await page.waitForSelector('#analytics-panel', { timeout: 30000 });
  await page.waitForFunction(() => {
    const panel = document.querySelector('#analytics-panel');
    return !!panel && panel.getAttribute('aria-busy') === 'false';
  }, null, { timeout });
  await page.waitForTimeout(300);
}

async function selectTab(page, tab) {
  const current = await page.evaluate(() => {
    const panel = document.querySelector('#analytics-panel');
    return panel ? panel.getAttribute('data-analytics-section') : null;
  });
  if (current !== tab) {
    await page.locator(`[data-analytics-tab="${tab}"]`).click();
  }
  await page.waitForFunction((expected) => {
    const panel = document.querySelector('#analytics-panel');
    return !!panel && panel.getAttribute('data-analytics-section') === expected && panel.getAttribute('aria-busy') === 'false';
  }, tab, { timeout: 65000 });
  await page.waitForTimeout(350);
}

async function scrollContent(page, top = 0) {
  await page.evaluate((value) => {
    const node = document.querySelector('.app-content');
    if (node) node.scrollTop = value;
  }, top).catch(() => {});
  await page.waitForTimeout(180);
}

async function tabText(page) {
  return page.evaluate(() => {
    const panel = document.querySelector('#analytics-panel');
    return panel ? panel.innerText : '';
  });
}

async function waitFor(predicate, timeout = 5000, interval = 120) {
  const started = Date.now();
  while (Date.now() - started < timeout) {
    if (await predicate()) return true;
    await new Promise((r) => setTimeout(r, interval));
  }
  return false;
}

async function optionsOf(page, selector) {
  return page.evaluate((sel) => {
    const el = document.querySelector(sel);
    if (!el) return [];
    return Array.from(el.options).map((o) => ({ value: o.value, label: o.textContent || '' }));
  }, selector);
}

async function applyFilters(page) {
  const before = report.v2_requests.length;
  await page.locator('#analytics-apply').click();
  await page.waitForFunction(() => {
    const panel = document.querySelector('#analytics-panel');
    return !!panel && panel.getAttribute('aria-busy') === 'false';
  }, null, { timeout: 65000 }).catch(() => {});
  await page.waitForTimeout(500);
  return report.v2_requests.slice(before);
}

async function exportCsv(page, expectedKind, fileStem) {
  const before = report.v2_requests.length;
  let request = null;
  let response = null;
  let download = null;
  const requestPromise = page.waitForRequest((r) => r.url().includes('/market/analytics/v2/export') && r.method() === 'POST', { timeout: 25000 })
    .then((r) => { request = r; return r; }).catch(() => null);
  const responsePromise = page.waitForResponse((r) => r.url().includes('/market/analytics/v2/export') && r.request().method() === 'POST', { timeout: 25000 })
    .then((r) => { response = r; return r; }).catch(() => null);
  const downloadPromise = page.waitForEvent('download', { timeout: 25000 }).then((d) => { download = d; return d; }).catch(() => null);
  await page.locator('#analytics-export-csv').click();
  await Promise.all([requestPromise, responsePromise, downloadPromise]);
  let body = null;
  try { body = request ? request.postDataJSON() : null; } catch (error) { body = null; }
  if (!request && report.v2_requests.length > before) {
    const last = report.v2_requests.slice(before).find((r) => r.kind === 'export');
    if (last) body = last.body;
  }
  const result = { request: !!request, response: response ? response.status() : null, contentType: response ? (response.headers()['content-type'] || '') : '', body, download: !!download, saved: null, bytes: 0, bom: false };
  if (download) {
    const file = join(outDir, `${fileStem}.csv`);
    await download.saveAs(file).catch(() => {});
    if (existsSync(file)) {
      const buffer = readFileSync(file);
      result.saved = file;
      result.bytes = statSync(file).size;
      result.bom = buffer.length >= 3 && buffer[0] === 0xEF && buffer[1] === 0xBB && buffer[2] === 0xBF;
      result.sample = buffer.slice(0, 220).toString('utf8').replace(/\r?\n/g, ' | ');
      result.filename = download.suggestedFilename();
    }
  }
  return result;
}

function parseHashFilters(hash) {
  const q = String(hash || '').split('?')[1] || '';
  const out = {};
  for (const pair of q.split('&')) {
    if (!pair) continue;
    const [key, value] = pair.split('=');
    try { out[decodeURIComponent(key)] = decodeURIComponent(value || ''); } catch (error) { out[key] = value || ''; }
  }
  return out;
}

class BackendNotReady extends Error {}

let exitCode = 0;
let notReady = false;
let mainContext = null;

try {
  mainContext = await newContext();
  const page = await login(mainContext);
  await goAnalytics(page);

  let loaded = false;
  let initialLoadError = null;
  try {
    await waitPanelIdle(page);
    loaded = true;
  } catch (error) {
    initialLoadError = error;
  }

  if (!loaded) {
    const noAccess = await page.evaluate(() => /Нет доступа к рыночным данным/.test(document.body.innerText || '')).catch(() => false);
    const statuses = report.v2_responses.slice();
    const has2xx = statuses.some((r) => r.status >= 200 && r.status < 300);
    const unavailable = statuses.length > 0 && statuses.every((r) => [404, 405, 501, 502, 503].includes(r.status));
    if (noAccess) {
      check('доступ appraiser к market.read', false, 'UI показал «Нет доступа к рыночным данным»');
      throw new Error('Нет доступа к аналитике (market.read)');
    }
    if (!has2xx && (unavailable || statuses.length === 0)) {
      notReady = true;
      report.backend_statuses = statuses;
      report.backend_reason = statuses.length
        ? `v2 endpoints вернули только ${[...new Set(statuses.map((s) => s.status))].join(', ')}`
        : 'нет ответов /market/analytics/v2/* (таймаут)';
      throw new BackendNotReady(report.backend_reason);
    }
    throw initialLoadError || new Error('Панель аналитики не загрузилась');
  }

  // First-load UI can render an API error even when one endpoint happened to answer 2xx.
  const initialProbe = await page.evaluate(() => {
    const panel = document.querySelector('#analytics-panel');
    const body = document.body.innerText || '';
    const v2ErrorBanner = [...document.querySelectorAll('.banner--error')].some((el) => /Не удалось загрузить (справочники|раздел)/.test(el.innerText || ''));
    const hasDataUi = !!(panel && panel.querySelector('.an-kpi, .an-table, .an-map, .an-compare-controls, .an-completeness, .empty-state'));
    return {
      v2ErrorBanner,
      hasDataUi,
      text: panel ? panel.innerText.slice(0, 300) : body.slice(0, 300),
      v2Statuses: []
    };
  }).catch(() => ({ v2ErrorBanner: false, hasDataUi: false, text: '' }));
  const initialV2 = report.v2_responses.slice();
  const initial2xx = initialV2.filter((r) => r.status >= 200 && r.status < 300).length;
  const initialUnavailable = initialV2.length > 0 && initialV2.every((r) => [404, 405, 501, 502, 503].includes(r.status));
  if (initial2xx === 0 && (initialUnavailable || initialProbe.v2ErrorBanner)) {
    notReady = true;
    report.backend_statuses = initialV2;
    report.backend_reason = initialV2.length
      ? `v2 endpoints недоступны: ${[...new Set(initialV2.map((r) => r.status))].join(', ')}`
      : 'v2 endpoints не ответили, UI показал ошибку загрузки';
    throw new BackendNotReady(report.backend_reason);
  }

  report.backend_ready = true;
  report.backend_statuses = initialV2;

  /* ------------------------- 01. Overview ------------------------- */
  await step('Обзор рынка', async () => {
    await selectTab(page, 'overview');
    await scrollContent(page, 0);
    await shot(page, '01-overview');
    const info = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const tabs = [...document.querySelectorAll('[role="tab"]')];
      const filterIds = ['analytics-property-type', 'analytics-deal-type', 'analytics-market-segment', 'analytics-region-code', 'analytics-city', 'analytics-district', 'analytics-source-code', 'analytics-is-active', 'analytics-period', 'analytics-currency'];
      const filterInfo = filterIds.map((id) => {
        const el = document.getElementById(id);
        if (!el) return { id, exists: false, label: '', value: '' };
        const label = el.labels && el.labels.length ? el.labels[0].innerText.trim() : (el.getAttribute('aria-label') || '');
        return { id, exists: true, label, value: el.value, tag: el.tagName };
      });
      return {
        h1: [...document.querySelectorAll('h1')].filter((el) => el.offsetParent !== null).map((el) => el.innerText.trim()),
        tabs: tabs.map((el) => ({ label: el.innerText.trim(), selected: el.getAttribute('aria-selected'), controls: el.getAttribute('aria-controls'), tabindex: el.tabIndex })),
        filterInfo,
        defaults: { property: document.getElementById('analytics-property-type')?.value, deal: document.getElementById('analytics-deal-type')?.value, currency: document.getElementById('analytics-currency')?.value, period: document.getElementById('analytics-period')?.value },
        kpis: panel ? panel.querySelectorAll('.an-kpi').length : 0,
        kpiLabels: panel ? [...panel.querySelectorAll('.an-kpi__label')].map((el) => el.innerText.trim()) : [],
        empty: !!(panel && panel.querySelector('.empty-state')),
        errorBanners: panel ? panel.querySelectorAll('.banner--error').length : 0,
        liveRegions: document.querySelectorAll('[aria-live]').length,
        formulaDetails: !!document.querySelector('.an-method'),
        formulaText: document.querySelector('.an-method')?.textContent || '',
        actuality: document.querySelector('.an-actuality')?.innerText.replace(/\n+/g, ' | ') || '',
        csvButton: !!document.getElementById('analytics-export-csv'),
        csvDisabled: document.getElementById('analytics-export-csv')?.disabled,
        tableCount: panel ? panel.querySelectorAll('.an-table').length : 0,
        distribution: panel ? panel.querySelectorAll('.an-dist').length : 0,
        segmentsText: panel ? (/Сегменты выборки/i.test(panel.innerText)) : false,
        dataText: panel ? (/О данных/i.test(panel.innerText)) : false,
        topText: panel ? (/Топ-8 территорий/i.test(panel.innerText)) : false,
        backfillText: (document.querySelector('.an-top-notices')?.innerText || '').slice(0, 300),
        badTokens: ['NaN', 'undefined', '[object Object]'].filter((token) => panel && panel.innerText.includes(token)),
        bodyText: panel ? panel.innerText.slice(0, 500).replace(/\n+/g, ' | ') : ''
      };
    });
    report.screens['desktop-overview'] = info;

    check('страница: ровно один видимый h1 «Аналитика рынка»', info.h1.length === 1 && /Аналитика рынка/i.test(info.h1[0]), JSON.stringify(info.h1));
    check('вкладки: 6 подразделов с role=tab и aria-selected', info.tabs.length === 6 && info.tabs.every((t) => t.selected === 'true' || t.selected === 'false') && info.tabs.filter((t) => t.selected === 'true').length === 1, info.tabs.map((t) => t.label).join(' | '));
    check('вкладка «Обзор рынка» активна по умолчанию', /Обзор рынка/i.test(info.tabs.find((t) => t.selected === 'true')?.label || ''), JSON.stringify(info.tabs.find((t) => t.selected === 'true')));
    check('фильтры: все 10 полей существуют', info.filterInfo.filter((f) => f.exists).length === 10, info.filterInfo.filter((f) => !f.exists).map((f) => f.id).join(', '));
    check('фильтры: у всех select есть label', info.filterInfo.every((f) => f.exists && f.label && /[А-Яа-яЁё]/.test(f.label)), info.filterInfo.map((f) => f.id + '=' + JSON.stringify(f.label)).join(' | '));
    check('фильтры по умолчанию: apartment + sale + RUB + 24 мес', info.defaults.property === 'apartment' && info.defaults.deal === 'sale' && info.defaults.currency === 'RUB' && info.defaults.period === '24', JSON.stringify(info.defaults));
    check('есть aria-live регионы', info.liveRegions > 0, 'aria-live=' + info.liveRegions);
    check('есть раскрывающаяся методика/формулы', info.formulaDetails && /Формулы и методика/.test(info.formulaText) && /Цены предложения/i.test(info.formulaText), info.formulaText.slice(0, 180).replace(/\n+/g, ' '));
    check('шапка: бейджи актуальности (наблюдения и витрина)', /Наблюдения:/.test(info.actuality) && /Витрина:/.test(info.actuality), info.actuality);
    if (info.backfillText.length > 0) {
      check('шапка: предупреждение о незавершённом backfill', true, info.backfillText.replace(/\n+/g, ' '));
    } else {
      skip('шапка: предупреждение о незавершённом backfill', 'сервер не сообщил о неполноте/незавершённом backfill (полные данные)');
    }
    check('кнопка «Скачать CSV» присутствует и активна', info.csvButton && !info.csvDisabled, `disabled=${info.csvDisabled}`);
    check('обзор: нет ошибок и «NaN/undefined»', info.errorBanners === 0 && info.badTokens.length === 0, info.badTokens.join(', ') + ' errorBanners=' + info.errorBanners);

    if (info.kpis >= 8) {
      check('обзор: KPI-карточки (объявлений, версий, медианы, средняя, P25/P75)', info.kpiLabels.some((x) => /Объявлений/.test(x)) && info.kpiLabels.some((x) => /Версий/.test(x)) && info.kpiLabels.some((x) => /Медиана цены/.test(x)) && info.kpiLabels.some((x) => /Медиана уд/.test(x)) && info.kpiLabels.some((x) => /Средняя/.test(x)) && info.kpiLabels.some((x) => /P25/.test(x)), info.kpiLabels.join(' | '));
      check('обзор: распределение P10–P90 построено', info.distribution >= 1 && info.tableCount >= 1, `dist=${info.distribution}, tables=${info.tableCount}`);
      check('обзор: блоки «О данных», «Сегменты выборки», «Топ-8 территорий»', info.dataText && info.segmentsText && info.topText, `data=${info.dataText} segments=${info.segmentsText} top=${info.topText}`);
    } else if (info.empty) {
      skip('обзор: KPI и распределение', 'backend вернул пустую выборку по фильтрам по умолчанию');
    } else {
      check('обзор: KPI-карточки присутствуют', false, `kpis=${info.kpis}`);
    }

    const firstOverview = report.v2_requests.find((r) => r.kind === 'overview');
    check('API: overview-запрос содержит scope/domain/filters/as_of', !!firstOverview && firstOverview.body && firstOverview.body.scope === 'system' && firstOverview.body.domain === 'real_estate' && firstOverview.body.filters && firstOverview.body.filters.property_type === 'apartment' && firstOverview.body.filters.deal_type === 'sale' && !!firstOverview.body.as_of, firstOverview ? JSON.stringify(firstOverview.body).slice(0, 260) : 'нет запроса');
    check('API: период 24 мес рассчитан в observed_from/observed_to (YYYY-MM-DD)', !!firstOverview && /^\d{4}-\d{2}-\d{2}$/.test(firstOverview.body?.filters?.observed_from || '') && /^\d{4}-\d{2}-\d{2}$/.test(firstOverview.body?.filters?.observed_to || ''), firstOverview ? `${firstOverview.body.filters.observed_from} — ${firstOverview.body.filters.observed_to}` : 'нет запроса');
    check('API: meta-запрос уходит первым', report.v2_requests.some((r) => r.kind === 'meta'), report.v2_requests.slice(0, 4).map((r) => r.kind).join(', '));

    const beforeIdle = report.v2_requests.length;
    await page.waitForTimeout(1300);
    check('нет бесконечных/лишних запросов в покое', report.v2_requests.length === beforeIdle, `было ${beforeIdle}, стало ${report.v2_requests.length}`);
  });

  /* ---------------------------- 02. Geo ---------------------------- */
  await step('Геоаналитика', async () => {
    await selectTab(page, 'geo');
    await scrollContent(page, 0);
    await shot(page, '02-geo');
    const geo = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      return {
        hash: location.hash,
        svg: !!panel?.querySelector('.an-map__svg'),
        cells: panel ? panel.querySelectorAll('.an-map__cell').length : 0,
        empty: !!panel?.querySelector('.an-map__empty'),
        emptyText: panel?.querySelector('.an-map__empty')?.innerText.replace(/\n+/g, ' | ') || '',
        note: /Схематичная карта: агрегированные H3-ячейки без подложки/.test(text),
        legend: !!panel?.querySelector('.an-map__legend'),
        tableRows: panel ? panel.querySelectorAll('.an-table tbody tr').length : 0,
        error: panel ? panel.querySelectorAll('.banner--error').length : 0,
        badTokens: ['NaN', 'undefined', '[object Object]'].filter((token) => text.includes(token)),
        zoom: panel?.querySelector('.an-map__zoom-status')?.innerText || '',
        text: text.slice(0, 400).replace(/\n+/g, ' | ')
      };
    });
    report.screens['desktop-geo'] = geo;
    check('гео: подпись «Схематичная карта: агрегированные H3-ячейки без подложки»', geo.note, geo.text);
    check('гео: нет ошибок/NaN', geo.error === 0 && geo.badTokens.length === 0, geo.badTokens.join(', ') + ' error=' + geo.error);
    if (geo.svg && geo.cells > 0) {
      check('гео: SVG-карта и H3-ячейки из ответа', geo.cells > 0, `cells=${geo.cells}, zoom=${geo.zoom}`);
      check('гео: легенда карты присутствует', geo.legend, '');
      await page.locator('.an-map__svg').scrollIntoViewIfNeeded();
      await page.waitForTimeout(300);
      await shot(page, '02-geo-map');

      // Click the topmost (last drawn) cell; overlapping schematic hexes are possible at country scale.
      const lastCell = page.locator('.an-map__cell').last();
      await lastCell.click();
      await page.waitForTimeout(350);
      const afterClick = await page.evaluate(() => ({
        selected: document.querySelectorAll('.an-map__cell--selected').length,
        title: document.querySelector('.an-map__detail-title')?.innerText || '',
        detail: (document.querySelector('.an-map__detail')?.innerText || '').replace(/\n+/g, ' | ').slice(0, 500),
        pressed: document.querySelector('.an-map__cell--selected')?.getAttribute('aria-pressed')
      }));
      check('гео: клик по ячейке открывает панель детализации', afterClick.selected >= 1 && /Детализация ячейки/.test(afterClick.title) && /Объявлений/i.test(afterClick.detail), afterClick.detail);

      // Keyboard: focus cell, move, select.
      const firstKey = await page.locator('.an-map__cell').first().getAttribute('data-cell-key');
      await page.locator('.an-map__cell').first().focus();
      await page.keyboard.press('ArrowRight');
      await page.waitForTimeout(160);
      const movedKey = await page.evaluate(() => document.activeElement?.getAttribute('data-cell-key') || '');
      await page.keyboard.press('Enter');
      await page.waitForTimeout(250);
      const keySelected = await page.evaluate(() => document.querySelector('.an-map__cell--selected')?.getAttribute('data-cell-key') || '');
      check('гео: клавиатура — стрелки перемещают фокус, Enter выбирает ячейку', !!movedKey && movedKey !== firstKey && keySelected === movedKey, `first=${firstKey}, moved=${movedKey}, selected=${keySelected}`);

      // Zoom in -> server zoom/resolution.
      const zoomBefore = await page.locator('.an-map__zoom-status').innerText();
      const zoomIn = page.locator('#analytics-geo-zoom-in');
      if (await zoomIn.isEnabled().catch(() => false)) {
        await zoomIn.click();
        await waitPanelIdle(page);
        const zoomAfter = await page.locator('.an-map__zoom-status').innerText();
        const hashAfter = await page.evaluate(() => location.hash);
        check('гео: zoom + меняет zoom/resolution и запрашивает новый срез', zoomBefore !== zoomAfter && /geo_zoom=/.test(hashAfter), `${zoomBefore} -> ${zoomAfter}; hash=${hashAfter}`);
      } else {
        skip('гео: zoom +', 'кнопка недоступна (zoom уже максимальный)');
      }

      // Rectangle selection -> bbox.
      await page.locator('.an-map__svg').scrollIntoViewIfNeeded();
      await page.waitForTimeout(300);
      const selectTool = page.locator('[data-map-tool="select"]');
      if (await selectTool.count()) {
        await selectTool.click();
        await page.waitForTimeout(150);
        const box = await page.locator('.an-map__svg').boundingBox();
        if (box) {
          await page.mouse.move(box.x + box.width * 0.22, box.y + box.height * 0.22);
          await page.mouse.down();
          await page.mouse.move(box.x + box.width * 0.68, box.y + box.height * 0.68, { steps: 10 });
          await page.mouse.up();
          const gotBbox = await waitFor(async () => (await page.evaluate(() => location.hash)).includes('geo_bbox='), 9000);
          if (gotBbox) {
            try { await waitPanelIdle(page); } catch (error) { /* handled by check below */ }
          }
          const bboxState = await page.evaluate(() => ({
            hash: location.hash,
            bbox: !!document.querySelector('.an-map__bbox'),
            resetEnabled: !document.querySelector('#analytics-geo-reset-bbox')?.disabled,
            empty: !!document.querySelector('.an-map__empty')
          }));
          check('гео: прямоугольное выделение задаёт bbox (geo_bbox в hash)', gotBbox && bboxState.bbox, `hash=${bboxState.hash}`);
          if (bboxState.resetEnabled) {
            await page.locator('#analytics-geo-reset-bbox').click();
            await waitPanelIdle(page);
            const resetState = await page.evaluate(() => ({ hash: location.hash, bbox: !!document.querySelector('.an-map__bbox') }));
            check('гео: «Сбросить область» убирает bbox', !resetState.hash.includes('geo_bbox=') && !resetState.bbox, resetState.hash);
          } else {
            check('гео: кнопка «Сбросить область» активна после выделения', false, 'disabled');
          }
        }
      }
    } else if (geo.empty) {
      check('гео: пустое состояние карты при отсутствии ячеек', /Нет H3-ячеек/i.test(geo.emptyText), geo.emptyText);
      skip('гео: клик по ячейке, zoom, bbox', 'backend вернул пустой geo-ответ');
    } else {
      check('гео: есть SVG-карта или пустое состояние', false, geo.text);
    }
  });

  /* --------------------------- 03. Trends -------------------------- */
  await step('Динамика цен', async () => {
    await selectTab(page, 'trends');
    await scrollContent(page, 0);
    await shot(page, '03-trends');
    const trends = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      return {
        hash: location.hash,
        priceSvg: !!panel?.querySelector('.an-chart__svg--price'),
        countSvg: !!panel?.querySelector('.an-chart__svg--counts'),
        priceHits: panel ? panel.querySelectorAll('.an-chart--price .an-chart__hit').length : 0,
        tableRows: panel ? panel.querySelectorAll('.an-table tbody tr').length : 0,
        empty: !!panel?.querySelector('.empty-state'),
        emptyText: panel?.querySelector('.empty-state')?.innerText.replace(/\n+/g, ' | ') || '',
        comparableMessage: /Ценовые графики не строятся/.test(text),
        metrics: !!panel?.querySelector('[data-metric="price"]'),
        granularities: panel ? panel.querySelectorAll('[data-granularity]').length : 0,
        solidBadge: /Цены предложения/.test(text),
        error: panel ? panel.querySelectorAll('.banner--error').length : 0,
        badTokens: ['NaN', 'undefined', '[object Object]'].filter((token) => text.includes(token)),
        tableSearch: !!panel?.querySelector('.an-table__search input'),
        pager: panel?.querySelector('.an-table .an-pager__status')?.innerText || ''
      };
    });
    report.screens['desktop-trends'] = trends;
    check('динамика: переключатели гранулярности и метрики', trends.granularities === 3 && trends.metrics, `gran=${trends.granularities}, metrics=${trends.metrics}`);
    check('динамика: нет ошибок/NaN', trends.error === 0 && trends.badTokens.length === 0, trends.badTokens.join(', ') + ' error=' + trends.error);

    if (trends.empty) {
      check('динамика: пустое состояние при отсутствии точек', /Нет точек динамики/i.test(trends.emptyText), trends.emptyText);
      skip('динамика: графики и детализация', 'backend вернул пустой series');
    } else {
      check('динамика: столбчатый график объёмов построен', trends.countSvg, `countSvg=${trends.countSvg}`);
      if (trends.priceSvg) {
        check('динамика: линейный график медианы с полосой P25–P75 (SVG)', trends.priceSvg && trends.priceHits > 0, `hits=${trends.priceHits}`);
        await page.locator('.an-chart--price .an-chart__hit').nth(Math.min(5, trends.priceHits - 1)).click();
        await page.waitForTimeout(400);
        const selected = await page.evaluate(() => ({
          title: document.querySelector('.an-selection__title')?.innerText || '',
          selection: !!document.querySelector('.an-selection'),
          readout: document.querySelector('.an-chart--price .an-chart__readout')?.innerText || ''
        }));
        const period = selected.title.replace('Детализация периода:', '').trim();
        check('динамика: клик по точке показывает детализацию периода и значения', selected.selection && period.length > 0 && /Медиана/.test(await page.locator('.an-selection').innerText()), selected.title);
        check('динамика: подсказка (readout) соответствует выбранному периоду', !!period && selected.readout.includes(period), `period=${period}; readout=${selected.readout.slice(0, 160)}`);

        await page.locator('.an-chart__svg--price').focus();
        await page.keyboard.press('Home');
        await page.keyboard.press('ArrowRight');
        await page.waitForTimeout(150);
        const keyReadout = await page.locator('.an-chart--price .an-chart__readout').innerText();
        await page.keyboard.press('Enter');
        await page.waitForTimeout(250);
        const keySelected = await page.evaluate(() => !!document.querySelector('.an-selection'));
        check('динамика: график доступен с клавиатуры (←/→, Enter), подсказка обновляется', /медиана/i.test(keyReadout) && keySelected, keyReadout.slice(0, 180));

        const metricButton = page.locator('[data-metric="price"]');
        if (await metricButton.count()) {
          await metricButton.click();
          await waitPanelIdle(page);
          const metricHash = await page.evaluate(() => location.hash);
          const metricTitle = await page.evaluate(() => [...document.querySelectorAll('.an-card__title, .ock-card__title')].map((e) => e.textContent || '').find((t) => /Медиана/.test(t)) || '');
          check('динамика: переключатель метрики (удельная цена → цена объекта)', /metric=price/.test(metricHash) && /цены объекта/.test(metricTitle), `${metricHash}; ${metricTitle}`);
          await page.locator('[data-metric="unit"]').click();
          await waitPanelIdle(page);
        }
      } else if (trends.comparableMessage) {
        check('динамика: comparable=false — график цены скрыт с сообщением', !trends.priceSvg && trends.comparableMessage, 'Ценовые графики не строятся');
      } else {
        check('динамика: линейный график цены присутствует при сопоставимой выборке', false, 'priceSvg=false, сообщение comparable=false не найдено');
      }

      // Granularity: quarter then back to month.
      const quarterButton = page.locator('[data-granularity="quarter"]');
      if (await quarterButton.count()) {
        await quarterButton.click();
        await waitPanelIdle(page);
        const quarterState = await page.evaluate(() => ({
          hash: location.hash,
          svg: !!document.querySelector('#analytics-panel .an-chart__svg'),
          rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length
        }));
        check('динамика: гранулярность «квартал» перестраивает график/таблицу', /granularity=quarter/.test(quarterState.hash) && quarterState.svg && quarterState.rows > 0, JSON.stringify(quarterState));
        await page.locator('[data-granularity="month"]').click();
        await waitPanelIdle(page);
      }

      // Table search, sort, pagination.
      if (trends.tableSearch) {
        const firstPeriod = await page.locator('#analytics-panel .an-table tbody tr td').first().innerText().catch(() => '');
        const needle = firstPeriod.split('\n').map((s) => s.trim()).filter(Boolean)[0]?.slice(0, 4) || '';
        const search = page.locator('#analytics-panel .an-table__search input');
        if (needle) {
          await search.fill(needle);
          await page.waitForTimeout(300);
          const searched = await page.evaluate(() => ({
            meta: document.querySelector('#analytics-panel .an-table__meta')?.innerText || '',
            rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length
          }));
          check('динамика: поиск по таблице точек работает', /Найдено/.test(searched.meta) && searched.rows > 0, searched.meta);
          await search.fill('');
          await page.waitForTimeout(250);
        }
        const pagerBefore = await page.locator('#analytics-panel .an-table .an-pager__status').innerText().catch(() => '');
        await page.locator('#analytics-panel .an-table thead button.an-sort').first().click();
        await page.waitForTimeout(220);
        const sorted = await page.evaluate(() => {
          const th = document.querySelector('#analytics-panel .an-table thead th[aria-sort]');
          return { aria: th ? th.getAttribute('aria-sort') : '', rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length };
        });
        check('динамика: сортировка таблицы (aria-sort)', ['ascending', 'descending'].includes(sorted.aria), JSON.stringify(sorted));
        const nextButton = page.locator('#analytics-panel .an-table .an-pager button[aria-label="Следующая страница"]');
        if (await nextButton.count() && await nextButton.isEnabled().catch(() => false)) {
          await nextButton.click();
          await page.waitForTimeout(300);
          const pagerAfter = await page.locator('#analytics-panel .an-table .an-pager__status').innerText().catch(() => '');
          check('динамика: постраничная навигация таблицы (не длинная таблица)', pagerBefore !== pagerAfter, `${pagerBefore} -> ${pagerAfter}`);
        } else {
          skip('динамика: пагинация таблицы', 'все точки помещаются на одну страницу');
        }
      } else {
        skip('динамика: поиск/сортировка/пагинация таблицы', 'таблица точек не найдена');
      }
    }
  });

  /* --------------------------- 04. Compare ------------------------- */
  await step('Сравнение территорий', async () => {
    await selectTab(page, 'compare');
    await scrollContent(page, 0);
    await shot(page, '04-compare');
    const compare = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      return {
        hash: location.hash,
        controls: !!panel?.querySelector('.an-compare-controls'),
        table: !!panel?.querySelector('.an-table'),
        rows: panel ? panel.querySelectorAll('.an-table tbody tr').length : 0,
        bars: panel ? panel.querySelectorAll('.an-bars__row').length : 0,
        empty: !!panel?.querySelector('.empty-state'),
        emptyText: panel?.querySelector('.empty-state')?.innerText.replace(/\n+/g, ' | ') || '',
        pager: panel?.querySelector('.an-pager__status')?.innerText || '',
        meta: panel?.querySelector('.an-table__meta')?.innerText || '',
        addButtons: panel ? panel.querySelectorAll('[data-add-territory]').length : 0,
        serverNote: /Серверная пагинация/i.test(text),
        error: panel ? panel.querySelectorAll('.banner--error').length : 0,
        badTokens: ['NaN', 'undefined', '[object Object]'].filter((token) => text.includes(token)),
        modeButtons: panel ? panel.querySelectorAll('[data-cmp-mode]').length : 0,
        nextEnabled: (() => {
          const btn = panel ? panel.querySelector('.an-pager button[aria-label="Следующая страница"]') : null;
          return !!(btn && !btn.disabled);
        })(),
        exportDisabled: !!document.getElementById('analytics-export-csv')?.disabled
      };
    });
    report.screens['desktop-compare'] = compare;
    check('сравнение: контролы режима/группировки и таблица/empty', compare.controls && compare.modeButtons === 2 && (compare.table || compare.empty), `controls=${compare.controls}, table=${compare.table}, empty=${compare.empty}`);
    check('сравнение: нет ошибок/NaN', compare.error === 0 && compare.badTokens.length === 0, compare.badTokens.join(', ') + ' error=' + compare.error);

    if (compare.rows > 0) {
      check('сравнение: таблица и сравнительные бары', compare.rows > 0 && (compare.bars > 0 || /Нет ценовых данных/.test(await tabText(page))), `rows=${compare.rows}, bars=${compare.bars}`);
      if (!compare.pager && compare.serverNote && /из\s+\d+/.test(compare.meta)) {
        skip('сравнение: серверная пагинация (limit/offset + total/has_more)', `строк ≤10 — пагинация не требуется, total присутствует (${compare.meta})`);
      } else {
        const totalKnown = /из\s+\d+/.test(compare.pager + ' ' + compare.meta);
        check('сравнение: серверная пагинация (limit/offset + total/has_more)', compare.serverNote && /Страница\s+1/.test(compare.pager) && (totalKnown || compare.nextEnabled), `${compare.pager}; ${compare.meta}; next=${compare.nextEnabled}`);
      }

      await page.locator('.an-compare-table-card').scrollIntoViewIfNeeded();
      await page.waitForTimeout(250);
      await shot(page, '04-compare-table');

      // Server pagination next/prev.
      const next = page.locator('#analytics-panel .an-table .an-pager button[aria-label="Следующая страница"]');
      if (await next.count() && await next.isEnabled().catch(() => false)) {
        const pagerBefore = await page.locator('#analytics-panel .an-pager__status').innerText();
        await next.click();
        await waitPanelIdle(page);
        const pagerAfter = await page.locator('#analytics-panel .an-pager__status').innerText();
        const rowsAfter = await page.locator('#analytics-panel .an-table tbody tr').count();
        check('сравнение: переход на следующую страницу (серверная пагинация)', pagerAfter !== pagerBefore && rowsAfter > 0, `${pagerBefore} -> ${pagerAfter}; rows=${rowsAfter}`);
        const prev = page.locator('#analytics-panel .an-table .an-pager button[aria-label="Предыдущая страница"]');
        if (await prev.count() && await prev.isEnabled().catch(() => false)) {
          await prev.click();
          await waitPanelIdle(page);
        }
      } else {
        skip('сравнение: следующая страница пагинации', 'total ≤ 10 или кнопка недоступна');
      }

      // Search on page 1.
      const firstTerritory = await page.locator('#analytics-panel .an-table tbody tr td').first().innerText().catch(() => '');
      const needle = firstTerritory.split('\n').map((s) => s.trim()).filter(Boolean)[0]?.slice(0, 5) || '';
      const search = page.locator('#analytics-panel .an-table__search input');
      if (needle && await search.count()) {
        await search.fill(needle);
        await page.waitForTimeout(300);
        const searched = await page.evaluate(() => ({
          rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length,
          meta: document.querySelector('#analytics-panel .an-table__meta')?.innerText || ''
        }));
        check('сравнение: поиск по таблице территорий', /Найдено|Строки/.test(searched.meta) && searched.rows >= 1, `${needle}: ${searched.meta}`);
        await search.fill('');
        await page.waitForTimeout(250);
      }
      const sortButton = page.locator('#analytics-panel .an-table thead button.an-sort').first();
      if (await sortButton.count()) {
        await sortButton.click();
        await page.waitForTimeout(220);
        const sorted = await page.evaluate(() => {
          const th = document.querySelector('#analytics-panel .an-table thead th[aria-sort]');
          return th ? th.getAttribute('aria-sort') : '';
        });
        check('сравнение: сортировка таблицы (aria-sort)', ['ascending', 'descending'].includes(sorted), sorted);
      }

      // Add from row -> territories mode.
      const addBtn = page.locator('[data-add-territory]').first();
      let usedQuickAdd = false;
      if (await addBtn.count() && await addBtn.isEnabled().catch(() => false)) {
        await addBtn.click();
        await waitPanelIdle(page);
        const added = await page.evaluate(() => ({
          hash: location.hash,
          chips: document.querySelectorAll('.an-chip').length,
          rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length,
          addBtn: !!document.getElementById('analytics-compare-add')
        }));
        check('сравнение: добавление территории из строки таблицы → режим выбранных территорий', /cmp_mode=territories/.test(added.hash) && added.chips === 1 && added.addBtn, `${added.hash}; chips=${added.chips}; rows=${added.rows}`);
        usedQuickAdd = added.chips === 1;
        if (usedQuickAdd) {
          await page.locator('.an-chip .ock-iconbtn').first().click();
          await waitPanelIdle(page);
        }
      } else {
        issue('compare add from row', 'кнопка «В сравнение» отсутствует/недоступна');
      }

      if (!usedQuickAdd) {
        // Enter territories mode manually for the picker.
        await page.locator('[data-cmp-mode="territories"]').click();
        await waitPanelIdle(page);
      }
      const idleState = await page.evaluate(() => ({
        empty: (document.querySelector('#analytics-panel .empty-state')?.innerText || '').replace(/\n+/g, ' | '),
        chips: document.querySelectorAll('.an-chip').length,
        exportDisabled: !!document.getElementById('analytics-export-csv')?.disabled
      }));
      check('сравнение: без территорий — empty state и экспорт недоступен', /Выберите территории для сравнения/i.test(idleState.empty) && idleState.chips === 0 && idleState.exportDisabled, JSON.stringify(idleState));

      // Picker: first non-empty region.
      const regionOptions = await optionsOf(page, '#analytics-compare-region');
      const region = regionOptions.find((o) => o.value);
      if (region) {
        await page.selectOption('#analytics-compare-region', region.value);
        await page.locator('#analytics-compare-add').click();
        await waitPanelIdle(page);
        const addedPick = await page.evaluate(() => ({
          hash: location.hash,
          chips: document.querySelectorAll('.an-chip').length,
          table: !!document.querySelector('#analytics-panel .an-table'),
          rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length,
          empty: !!document.querySelector('#analytics-panel .empty-state')
        }));
        check('сравнение: выбор территории через селекторы → чип и запрос territories', /cmp_mode=territories/.test(addedPick.hash) && addedPick.chips === 1 && (addedPick.table || addedPick.empty), `${addedPick.hash}; chips=${addedPick.chips}; rows=${addedPick.rows}`);
        await shot(page, '04-compare-territories');
        if (addedPick.chips) {
          await page.locator('.an-chip .ock-iconbtn').first().click();
          await waitPanelIdle(page);
        }
      } else {
        skip('сравнение: выбор территории через селекторы', 'meta не вернул регионы');
      }

      // Back to group_by + city grouping.
      await page.locator('[data-cmp-mode="group"]').click();
      await waitPanelIdle(page);
      const groupSelect = page.locator('#analytics-compare-group');
      if (await groupSelect.count()) {
        await groupSelect.selectOption('city');
        await waitPanelIdle(page);
        const cityState = await page.evaluate(() => ({
          hash: location.hash,
          rows: document.querySelectorAll('#analytics-panel .an-table tbody tr').length,
          pager: document.querySelector('#analytics-panel .an-pager__status')?.innerText || '',
          empty: !!document.querySelector('#analytics-panel .empty-state')
        }));
        check('сравнение: group_by=city переключает группировку и пагинацию', /cmp_group=city/.test(cityState.hash) && (cityState.rows > 0 || cityState.empty), JSON.stringify(cityState));
        await groupSelect.selectOption('region');
        await waitPanelIdle(page);
      }

      // Compare CSV.
      const exp = await exportCsv(page, 'compare', 'export-compare');
      check('CSV сравнения: POST export уходит с kind=compare и group_by', exp.request && exp.body && exp.body.kind === 'compare' && exp.body.group_by === 'region', exp.body ? JSON.stringify(exp.body).slice(0, 260) : 'нет тела');
      check('CSV сравнения: ответ 200 text/csv и непустой файл', exp.response === 200 && /text\/csv/i.test(exp.contentType) && (!exp.download || exp.bytes > 0), `status=${exp.response}, ct=${exp.contentType}, bytes=${exp.bytes}, download=${exp.download}`);
    } else if (compare.empty) {
      check('сравнение: пустое состояние при отсутствии строк', /Нет территорий|Нет строк|Выберите территории/i.test(compare.emptyText), compare.emptyText);
      skip('сравнение: пагинация, поиск, добавление территорий', 'backend не вернул строк для группировки по умолчанию');
    } else {
      check('сравнение: таблица или empty state присутствуют', false, `rows=${compare.rows}`);
    }
  });

  /* -------------------------- 05. Liquidity ------------------------ */
  await step('Ликвидность', async () => {
    await selectTab(page, 'liquidity');
    await scrollContent(page, 0);
    await shot(page, '05-liquidity');
    const liquidity = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      return {
        disclaimer: /Наблюдение, а не подтверждённая продажа/i.test(text) && /(не равно подтверждённой продаже|не является подтверждённой продажей)/i.test(text),
        kpis: panel ? panel.querySelectorAll('.an-kpi').length : 0,
        hist: !!panel?.querySelector('.an-chart__svg--hist'),
        priceCut: /Снижение цены/i.test(text),
        insufficient: /Выборка недостаточна/i.test(text),
        empty: !!panel?.querySelector('.empty-state'),
        emptyText: panel?.querySelector('.empty-state')?.innerText.replace(/\n+/g, ' | ') || '',
        error: panel ? panel.querySelectorAll('.banner--error').length : 0,
        badTokens: ['NaN', 'undefined', '[object Object]'].filter((token) => text.includes(token)),
        table: !!panel?.querySelector('.an-table')
      };
    });
    report.screens['desktop-liquidity'] = liquidity;
    check('ликвидность: дисклеймер «наблюдение, не подтверждённая продажа»', liquidity.disclaimer, '');
    check('ликвидность: нет ошибок/NaN', liquidity.error === 0 && liquidity.badTokens.length === 0, liquidity.badTokens.join(', ') + ' error=' + liquidity.error);
    if (liquidity.empty) {
      check('ликвидность: пустое состояние при отсутствии когорты', /Нет данных о ликвидности/i.test(liquidity.emptyText), liquidity.emptyText);
      skip('ликвидность: KPI, гистограмма, price cut', 'backend вернул пустую когорту');
    } else {
      check('ликвидность: KPI (объявления, длительность, доля снижения, изменения)', liquidity.kpis >= 6 && liquidity.priceCut, `kpis=${liquidity.kpis}, priceCut=${liquidity.priceCut}`);
      check('ликвидность: гистограмма duration_buckets или empty', liquidity.hist || /Нет данных о длительности/.test(await tabText(page)), `hist=${liquidity.hist}`);
      check('ликвидность: таблица корзин (с пагинацией) или empty', liquidity.table || liquidity.empty, `table=${liquidity.table}`);
    }
  });

  /* --------------------------- 06. Quality ------------------------- */
  await step('Качество данных', async () => {
    await selectTab(page, 'quality');
    await scrollContent(page, 0);
    await shot(page, '06-quality');
    const quality = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      const cards = panel ? [...panel.querySelectorAll('.an-completeness')] : [];
      return {
        count: cards.length,
        cards: cards.map((c) => c.innerText.replace(/\n+/g, ' | ').slice(0, 160)),
        allHaveNumberOrNoData: cards.every((c) => /\d/.test(c.innerText) || /нет данных/i.test(c.innerText)),
        hasNoData: /нет данных/i.test(text),
        text: text.slice(0, 600).replace(/\n+/g, ' | '),
        sections: ['Полнота полей', 'Аномалии', 'Дубли', 'Охват источников', 'Backfill', 'Предупреждения'].filter((label) => text.includes(label)),
        error: panel ? panel.querySelectorAll('.banner--error').length : 0,
        empty: !!panel?.querySelector('.empty-state'),
        emptyText: panel?.querySelector('.empty-state')?.innerText.replace(/\n+/g, ' | ') || '',
        badTokens: ['NaN', 'undefined', '[object Object]'].filter((token) => text.includes(token)),
        buttons: panel ? panel.querySelectorAll('.an-completeness').length : 0
      };
    });
    report.screens['desktop-quality'] = quality;
    check('качество: нет ошибок/NaN', quality.error === 0 && quality.badTokens.length === 0, quality.badTokens.join(', ') + ' error=' + quality.error);
    if (quality.empty) {
      check('качество: пустое состояние при отсутствии объявлений', /Нет данных для оценки качества/i.test(quality.emptyText), quality.emptyText);
      skip('качество: карточки полноты, аномалии, охват, backfill', 'backend вернул пустую выборку');
    } else {
      check('качество: 7 карточек полноты (price/area/coords/rooms/year/walls/condition)', quality.count === 7 && quality.allHaveNumberOrNoData, `count=${quality.count}; ${quality.cards.join(' || ').slice(0, 500)}`);
      check('качество: разделы «Полнота», «Аномалии», «Дубли», «Охват», «Backfill», «Предупреждения»', quality.sections.length >= 5, quality.sections.join(', '));
      check('качество: null-поля показываются как «нет данных» (если такие есть), без подмены нулём', !/undefined/.test(quality.text) || quality.hasNoData, quality.hasNoData ? 'есть «нет данных»' : 'null-полей в ответе нет');
    }
  });

  /* ----------------------- 07. Filters / URL ----------------------- */
  await step('Фильтры и URL', async () => {
    await selectTab(page, 'overview');
    await scrollContent(page, 0);
    // Keyboard tablist: ArrowRight moves selection and keeps DOM focus on the new tab
    // (the hash router remounts the screen, so focus is restored by AnalyticsTabs).
    await page.locator('#analytics-tab-overview').focus();
    await page.keyboard.press('ArrowRight');
    await page.waitForFunction(() => {
      const panel = document.querySelector('#analytics-panel');
      return !!panel && panel.getAttribute('data-analytics-section') === 'geo' && document.activeElement?.id === 'analytics-tab-geo';
    }, null, { timeout: 15000 }).catch(() => {});
    const tabKeys = await page.evaluate(() => ({
      hash: location.hash,
      focus: document.activeElement?.id || '',
      selected: document.querySelector('[role="tab"][aria-selected="true"]')?.id || '',
      section: document.querySelector('#analytics-panel')?.getAttribute('data-analytics-section') || ''
    }));
    check('вкладки: клавиатура ←/→/Home/End переключает раздел и сохраняет фокус', tabKeys.focus === 'analytics-tab-geo' && tabKeys.selected === 'analytics-tab-geo' && tabKeys.section === 'geo' && /tab=geo/.test(tabKeys.hash), JSON.stringify(tabKeys));
    await selectTab(page, 'overview');
    await waitPanelIdle(page);
    const firstMetaCount = report.v2_requests.length;
    const regionOptions = await optionsOf(page, '#analytics-region-code');
    const region = regionOptions.find((o) => o.value);
    if (!region) {
      skip('фильтры: регион/город/район', 'meta не вернул регионы');
    } else {
      await page.selectOption('#analytics-region-code', region.value);
      await page.waitForTimeout(650);
      const metaDependency = await waitFor(() => report.v2_requests.slice(firstMetaCount).some((r) => r.kind === 'meta' && r.body?.filters?.region_code === region.value), 4000);
      check('фильтры: выбор региона запрашивает зависимые списки из meta', metaDependency, `region=${region.value}; meta-запрос=${metaDependency}`);
      const cityOptions = await optionsOf(page, '#analytics-city');
      const city = cityOptions.find((o) => o.value);
      if (city) {
        await page.selectOption('#analytics-city', city.value);
        await page.waitForTimeout(600);
      }
      const districtOptions = await optionsOf(page, '#analytics-district');
      const district = districtOptions.find((o) => o.value);
      if (district) {
        await page.selectOption('#analytics-district', district.value);
        await page.waitForTimeout(300);
      }
      await applyFilters(page);
      const hash = decodeURIComponent(await page.evaluate(() => location.hash));
      check('фильтры: регион/город/район применяются и попадают в hash', hash.includes(`region_code=${region.value}`) && (!city || hash.includes(`city=${city.value}`)) && (!district || hash.includes(`district=${district.value}`)), hash);
      const selectedSummary = await page.locator('#analytics-filter-summary').innerText().catch(() => '');
      check('фильтры: применённая выборка отражена в интерфейсе', selectedSummary.includes(region.value) || selectedSummary.length > 10, selectedSummary.slice(0, 180));
      await shot(page, '07-filter-region');
      await page.locator('#analytics-reset').click();
      await page.waitForFunction(() => {
        const p = document.querySelector('#analytics-panel');
        return !!p && p.getAttribute('aria-busy') === 'false' && !location.hash.includes('region_code=');
      }, null, { timeout: 65000 }).catch(() => {});
      await page.waitForTimeout(450);
      const resetValues = await page.evaluate(() => ({
        hash: decodeURIComponent(location.hash),
        property: document.getElementById('analytics-property-type')?.value,
        deal: document.getElementById('analytics-deal-type')?.value,
        region: document.getElementById('analytics-region-code')?.value
      }));
      check('фильтры: «Сбросить фильтры» возвращает defaults и убирает параметры', resetValues.property === 'apartment' && resetValues.deal === 'sale' && resetValues.region === '' && !resetValues.hash.includes('region_code='), JSON.stringify(resetValues));
    }

    // Non-comparable combination: no mixed prices; counts + segments remain.
    await page.selectOption('#analytics-property-type', '');
    await page.selectOption('#analytics-deal-type', '');
    await applyFilters(page);
    const mixed = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      const kpis = panel ? [...panel.querySelectorAll('.an-kpi__label')].map((e) => e.innerText) : [];
      return {
        hash: decodeURIComponent(location.hash),
        notice: [...document.querySelectorAll('#analytics-panel .banner')].map((b) => b.innerText).find((t) => /смешанн/i.test(t)) || '',
        kpis,
        distribution: panel ? panel.querySelectorAll('.an-dist').length : 0,
        priceKpi: kpis.some((label) => /Медиана|Средняя|P25/.test(label)),
        empty: !!panel?.querySelector('.empty-state'),
        segmentsRows: panel ? panel.querySelectorAll('.an-table tbody tr').length : 0,
        segmentsText: /Сегменты выборки/i.test(text)
      };
    });
    report.screens['desktop-mixed'] = mixed;
    check('смешанный набор: пояснение «ценовые показатели не рассчитываются...»', /Ценовые показатели не рассчитываются для смешанных сегментов/.test(mixed.notice) && /выберите один тип объекта и один тип сделки/.test(mixed.notice), mixed.notice.slice(0, 260));
    check('смешанный набор: нет смешанных цен в KPI/распределении', !mixed.priceKpi && mixed.distribution === 0, `priceKpi=${mixed.priceKpi}, dist=${mixed.distribution}, kpis=${mixed.kpis.join(' | ')}`);
    check('смешанный набор: количества/разбивка сегментов доступны или empty state', mixed.segmentsRows > 0 || mixed.empty, `segmentsRows=${mixed.segmentsRows}, empty=${mixed.empty}`);
    check('смешанный набор: property_type=&deal_type= в hash', /property_type=(&|$)/.test(mixed.hash) && /deal_type=(&|$)/.test(mixed.hash), mixed.hash);

    await selectTab(page, 'trends');
    const mixedTrends = await page.evaluate(() => {
      const panel = document.querySelector('#analytics-panel');
      const text = panel ? panel.innerText : '';
      return { priceSvg: !!panel?.querySelector('.an-chart__svg--price'), countSvg: !!panel?.querySelector('.an-chart__svg--counts'), message: /Ценовые графики не строятся/.test(text), hash: decodeURIComponent(location.hash) };
    });
    check('смешанный набор: в динамике ценовой график не рисуется, есть сообщение и объёмы', !mixedTrends.priceSvg && mixedTrends.message && (mixedTrends.countSvg || /Нет точек динамики/.test(await tabText(page))), JSON.stringify(mixedTrends));

    await page.locator('#analytics-reset').click();
    await waitPanelIdle(page);
    const afterReset = await page.evaluate(() => ({ prop: document.getElementById('analytics-property-type')?.value, deal: document.getElementById('analytics-deal-type')?.value, hash: decodeURIComponent(location.hash) }));
    check('смешанный набор: сброс восстанавливает apartment + sale', afterReset.prop === 'apartment' && afterReset.deal === 'sale', JSON.stringify(afterReset));
  });

  /* -------------------- 08. Reload + Back -------------------------- */
  await step('Reload и Back', async () => {
    const secondary = await newContext();
    try {
      const p2 = await login(secondary);
      await goAnalytics(p2);
      await waitPanelIdle(p2);
      const propOptions = await optionsOf(p2, '#analytics-property-type');
      const chosen = propOptions.find((o) => o.value && o.value !== 'apartment') || propOptions.find((o) => o.value);
      if (!chosen) {
        skip('reload/Back фильтров', 'в meta нет типов объектов');
        return;
      }
      await p2.selectOption('#analytics-property-type', chosen.value);
      const beforeApply = report.v2_requests.length;
      await p2.locator('#analytics-apply').click();
      await p2.waitForFunction((value) => decodeURIComponent(location.hash).includes(`property_type=${value}`), chosen.value, { timeout: 8000 }).catch(() => {});
      await waitPanelIdle(p2);
      const appliedHash = await p2.evaluate(() => decodeURIComponent(location.hash));
      const newOverview = report.v2_requests.slice(beforeApply).find((r) => r.kind === 'overview');
      check('фильтр типа объекта: применён в hash и в запросе overview', appliedHash.includes(`property_type=${chosen.value}`) && (!newOverview || newOverview.body?.filters?.property_type === chosen.value), `${appliedHash}; body=${newOverview ? JSON.stringify(newOverview.body.filters) : 'из кэша'}`);

      await p2.reload({ waitUntil: 'domcontentloaded' });
      await p2.waitForTimeout(800);
      await waitPanelIdle(p2);
      const afterReload = await p2.evaluate(() => ({ prop: document.getElementById('analytics-property-type')?.value, deal: document.getElementById('analytics-deal-type')?.value, hash: decodeURIComponent(location.hash) }));
      check('reload: состояние фильтров восстанавливается из hash', afterReload.prop === chosen.value && afterReload.deal === 'sale', JSON.stringify(afterReload));

      await p2.goBack();
      await p2.waitForTimeout(700);
      await waitPanelIdle(p2).catch(() => {});
      const afterBack = await p2.evaluate(() => ({ prop: document.getElementById('analytics-property-type')?.value, deal: document.getElementById('analytics-deal-type')?.value, hash: decodeURIComponent(location.hash) }));
      check('Back: возвращает предыдущее состояние фильтра (apartment, sale)', afterBack.prop === 'apartment' && afterBack.deal === 'sale', JSON.stringify(afterBack));
    } finally {
      await secondary.close().catch(() => {});
    }
  });

  /* ------------------------- 09. CSV overview ---------------------- */
  await step('CSV-экспорт', async () => {
    await selectTab(page, 'overview');
    await scrollContent(page, 0);
    const exp = await exportCsv(page, 'overview', 'export-overview');
    check('CSV: POST /market/analytics/v2/export уходит, kind=overview, body с filters', exp.request && exp.body && exp.body.kind === 'overview' && exp.body.scope === 'system' && exp.body.filters && exp.body.filters.property_type === 'apartment' && exp.body.filters.deal_type === 'sale', exp.body ? JSON.stringify(exp.body).slice(0, 300) : 'нет тела/запроса');
    check('CSV: ответ 200 и Content-Type text/csv', exp.response === 200 && /text\/csv/i.test(exp.contentType), `status=${exp.response}, contentType=${exp.contentType}`);
    if (exp.download) {
      check('CSV: браузер скачал файл market-analytics-overview.csv непустого размера', exp.bytes > 0 && /^market-analytics-overview\.csv$/i.test(exp.filename || ''), `filename=${exp.filename}, bytes=${exp.bytes}`);
      check('CSV: файл начинается с BOM и содержит данные', exp.bom && exp.bytes > 30, exp.sample || '');
    } else {
      skip('CSV: скачанный файл', 'download-событие не сработало; проверены статус 200 и text/csv');
    }
  });

  await mainContext.close().catch(() => {});
  mainContext = null;

  /* -------------------------- 10. Mobile 390 ----------------------- */
  await step('Мобильная вёрстка 390px', async () => {
    const mctx = await newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2 });
    try {
      const mp = await login(mctx);
      await goAnalytics(mp);
      await waitPanelIdle(mp);
      const tabs = ['overview', 'geo', 'trends', 'compare', 'liquidity', 'quality'];
      for (const tab of tabs) {
        await selectTab(mp, tab);
        await scrollContent(mp, 0);
        const info = await mp.evaluate(() => {
          const doc = document.documentElement;
          const main = document.querySelector('.app-content');
          const controls = [...document.querySelectorAll('button, input, select, textarea')].filter((el) => {
            const r = el.getBoundingClientRect();
            const s = getComputedStyle(el);
            return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none' && el.offsetParent !== null;
          });
          const small = controls.filter((el) => {
            const r = el.getBoundingClientRect();
            return r.width < 44 || r.height < 44;
          }).map((el) => ({ tag: el.tagName, text: (el.innerText || el.getAttribute('aria-label') || '').trim().slice(0, 32), w: Math.round(el.getBoundingClientRect().width), h: Math.round(el.getBoundingClientRect().height) }));
          const tinyInputs = [...document.querySelectorAll('input:not([type="hidden"]), select, textarea')].filter((el) => {
            const r = el.getBoundingClientRect();
            return r.width > 0 && r.height > 0 && el.offsetParent !== null;
          }).map((el) => ({ id: el.id, fs: parseFloat(getComputedStyle(el).fontSize) })).filter((x) => x.fs < 16);
          return {
            overflow: doc.scrollWidth - doc.clientWidth,
            mainOverflow: main ? main.scrollWidth - main.clientWidth : 0,
            small: small.slice(0, 10),
            smallCount: small.length,
            tinyInputs: tinyInputs.slice(0, 6),
            tabs: document.querySelectorAll('[role="tab"]').length,
            error: (document.querySelector('#analytics-panel')?.querySelectorAll('.banner--error').length || 0),
            text: (document.querySelector('#analytics-panel')?.innerText || '').slice(0, 90).replace(/\n+/g, ' | ')
          };
        });
        report.screens[`mobile-${tab}`] = info;
        check(`mobile 390: «${tab}» без горизонтального overflow`, info.overflow <= 1 && info.mainOverflow <= 1, `doc=${info.overflow}, main=${info.mainOverflow}`);
        if (tab === 'overview') {
          check('mobile 390: 6 вкладок и нет ошибок', info.tabs === 6 && info.error === 0, `tabs=${info.tabs}, error=${info.error}`);
          check('mobile 390: все видимые controls имеют hit-target ≥44px', info.smallCount === 0, info.small.map((x) => `${x.tag} ${x.w}x${x.h} ${x.text}`).join(' | '));
          check('mobile 390: font-size инпутов/селектов ≥16px', info.tinyInputs.length === 0, JSON.stringify(info.tinyInputs));
        }
        if (tab === 'overview') await shot(mp, 'mobile-01-overview');
        if (tab === 'geo') {
          await mp.locator('.an-map__svg').scrollIntoViewIfNeeded().catch(() => {});
          await mp.waitForTimeout(300);
          await shot(mp, 'mobile-02-geo');
        }
        if (tab === 'compare') {
          await mp.locator('.an-compare-table-card').scrollIntoViewIfNeeded().catch(() => {});
          await mp.waitForTimeout(300);
          await shot(mp, 'mobile-03-compare');
        }
      }
    } finally {
      await mctx.close().catch(() => {});
    }
  });

  /* --------------------------- Итоги ------------------------------- */
  const v2Errors = report.http_errors.filter((e) => e.url.includes('/market/analytics/v2/') && e.status >= 400);
  const serverErrors = report.http_errors.filter((e) => e.status >= 500);
  check('нет ошибок в консоли браузера', report.console_errors.length === 0, report.console_errors.slice(0, 5).join(' | '));
  check('нет 5xx ответов', serverErrors.length === 0, serverErrors.slice(0, 5).map((e) => e.status + ' ' + e.url).join(' | '));
  check('нет ошибок v2 API (4xx/5xx)', v2Errors.length === 0 && report.request_failures.length === 0, v2Errors.concat(report.request_failures.map((f) => ({ status: 'failed', url: f.url }))).slice(0, 5).map((e) => e.status + ' ' + e.url).join(' | ') + (report.aborted_requests.length ? ` (aborted by UI: ${report.aborted_requests.length})` : ''));
} catch (error) {
  if (error instanceof BackendNotReady || (error && error.name === 'BackendNotReady')) {
    report.backend_ready = false;
    report.backend_reason = report.backend_reason || String(error.message || error);
    console.log('\nBACKEND NOT READY — проверки аналитики пропущены.');
    console.log('Причина: ' + report.backend_reason);
    console.log('Статусы v2: ' + JSON.stringify(report.backend_statuses));
    skip('Проверки UI аналитики v2', 'backend ещё не готов: ' + report.backend_reason);
    try {
      const pages = browser.contexts().flatMap((c) => c.pages());
      if (pages[0]) await shot(pages[0], 'backend-not-ready');
    } catch (error) { /* ignore */ }
  } else {
    issue('сценарий', String(error && (error.stack || error.message || error)).slice(0, 900));
    check('сценарий выполнен без исключения', false, String(error && (error.message || error)).slice(0, 500));
  }
} finally {
  await browser.close().catch(() => {});
  report.finished_at = new Date().toISOString();
  const failed = report.checks.filter((c) => c.ok === false).length;
  const passed = report.checks.filter((c) => c.ok === true).length;
  report.summary = {
    total: report.checks.length,
    passed,
    failed,
    skipped: report.skipped.length,
    issues: report.issues.length,
    backend_ready: report.backend_ready
  };
  writeFileSync(join(outDir, 'playwright-report.json'), JSON.stringify(report, null, 2));
  console.log(`\nSUMMARY total=${report.checks.length} passed=${passed} failed=${failed} skipped=${report.skipped.length} backend_ready=${report.backend_ready}`);
  if (report.backend_ready === false) {
    console.log('Backend v2 не готов — это не ошибка UI. Запустите сценарий после развёртывания backend (--strict-backend делает такой исход ошибкой).');
    exitCode = strictBackend ? 2 : 0;
  } else if (failed > 0) {
    exitCode = 1;
  } else {
    exitCode = 0;
  }
  console.log(`report: ${join(outDir, 'playwright-report.json')}`);
  process.exit(exitCode);
}
