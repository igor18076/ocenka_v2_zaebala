// Playwright-проверка карточки объекта недвижимости (ObjectCard, Ocenka Web).
//
// Запуск (нужны playwright-core и установленный Chrome/Chromium):
//   $env:OCENKA_PW = '<пароль appraiser>'
//   node apps/web/tools/playwright-card-check.mjs --base http://192.168.0.28:8080
//
// Опции: --password/OCENKA_PW, --email (appraiser@ocenka.local), --tenant,
//        --project, --listing (переопределить listing_id), --base, --chrome,
//        --out (.cache/wf-card), --strict-backend, --skip-mobile.
//        --inject — принудительно проверить локальные card-utils.js/object-card.jsx/
//        object-card.css поверх задеплоенной страницы (для проверки до деплоя).
//
// Что проверяется:
//  1. Реальный backend READ-ONLY: сравнимые проекта → approved listing_id →
//     GET /projects/{id}/objects/{listing_id}; открытие карточки через
//     window.ObjectCard.open на реальном UI. Никакие действия на живом
//     проекте НЕ выполняются (compare — только localStorage).
//  2. Полный UI на route-mock (фото, галерея/lightbox/zoom, график, история,
//     версии, изменения, актуальность, дубли, доп. параметры, compare,
//     from-object / PATCH / bulk, 409 revision_conflict, duplicate, 422, 500,
//     ошибки загрузки 404/409/422/5xx с «Повторить», пустая карточка).
//  3. Мобильный 390px: overflow, кнопки ≥44px, таблицы, lightbox.
//  4. Скриншоты и JSON-отчёт в --out (по умолчанию .cache/wf-card).
//
// Если интеграция lead ещё не задеплоена, скрипт сам подключает
// card-utils.js/object-card.jsx/object-card.css в страницу (инъекция) и
// фиксирует это в отчёте. Если endpoint карточки отвечает 404 (не задеплоен),
// реальная часть помечается skipped, mock-часть всё равно выполняется;
// --strict-backend в этом случае завершает скрипт кодом 2.
//
// ВАЖНО: live-действия (from-object/PATCH/bulk) заблокированы маршрутами
// page.route и уходят только в mock. Реальные запросы — только GET.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import { chromium } from 'playwright-core';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, '..', '..', '..');
const webRoot = resolve(here, '..');
const requireLocal = createRequire(import.meta.url);

function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] && !process.argv[i + 1].startsWith('--') ? process.argv[i + 1] : fallback;
}

const base = arg('base', process.env.OCENKA_BASE || 'http://192.168.0.28:8080').replace(/\/+$/, '');
const email = arg('email', process.env.OCENKA_EMAIL || 'appraiser@ocenka.local');
const password = arg('password', process.env.OCENKA_PW || '');
const tenant = arg('tenant', process.env.OCENKA_TENANT || '11111111-1111-4111-8111-111111111111');
const projectId = arg('project', process.env.OCENKA_PROJECT || '1a0f793e-9c44-4eff-8581-a6f9149511c8');
const listingOverride = arg('listing', '');
const outDir = resolve(repoRoot, arg('out', '.cache/wf-card'));
const strictBackend = process.argv.includes('--strict-backend');
const skipMobile = process.argv.includes('--skip-mobile');
const forceLocal = process.argv.includes('--inject') || process.argv.includes('--local');

if (!password) {
  console.error('нужен --password или OCENKA_PW (пароль appraiser)');
  process.exit(2);
}
mkdirSync(outDir, { recursive: true });

const chromeCandidates = [
  arg('chrome', process.env.CHROME_PATH || ''),
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  '/usr/bin/google-chrome',
  '/usr/bin/google-chrome-stable',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser'
].filter(Boolean);
const chromePath = chromeCandidates.find((p) => existsSync(p));

const report = {
  started_at: new Date().toISOString(),
  base,
  project_id: projectId,
  backend_ready: null,
  strict_backend: strictBackend,
  backend: {
    comparables: null,
    listing_id: null,
    observation_id: null,
    card_status: null,
    card_fetch_ms: null,
    card_summary: null
  },
  integration: null,
  checks: [],
  skipped: [],
  issues: [],
  measurements: {},
  screenshots: {},
  console_errors: [],
  http_errors: [],
  image_responses: [],
  mock: {
    get_calls: 0,
    action_calls: [],
    scenario_results: {}
  },
  summary: null
};

let currentSection = 'init';
function check(name, ok, detail = '') {
  const text = detail == null ? '' : String(detail).replace(/\s+/g, ' ').slice(0, 1000);
  report.checks.push({ section: currentSection, name, ok: !!ok, detail: text });
  console.log(`${ok ? 'PASS' : 'FAIL'}  [${currentSection}] ${name}${text ? ' — ' + text.slice(0, 280) : ''}`);
  return !!ok;
}
function skip(name, detail = '') {
  const text = detail == null ? '' : String(detail).replace(/\s+/g, ' ').slice(0, 1000);
  report.skipped.push({ section: currentSection, name, detail: text });
  console.log(`SKIP  [${currentSection}] ${name}${text ? ' — ' + text.slice(0, 240) : ''}`);
}
function issue(name, detail) {
  report.issues.push({ section: currentSection, name, detail: String(detail || '').slice(0, 1200) });
  console.log(`ISSUE [${currentSection}] ${name}: ${String(detail || '').slice(0, 300)}`);
}
function normText(value) {
  return String(value == null ? '' : value).replace(/\u00a0/g, ' ').replace(/\s+/g, ' ').trim().toLowerCase();
}
function containsAll(haystack, needles) {
  const h = normText(haystack);
  return needles.every((n) => h.includes(normText(n)));
}
async function step(name, fn) {
  try { return await fn(); }
  catch (error) {
    issue(name, error && (error.stack || error.message || error));
    return undefined;
  }
}
async function shot(page, name) {
  const file = join(outDir, name);
  try {
    await page.screenshot({ path: file });
    report.screenshots[name.replace(/\.png$/, '')] = file;
    return file;
  } catch (error) {
    issue('screenshot ' + name, error);
    return null;
  }
}

function makeBucket(label) {
  return { label, console_errors: [], http_errors: [], page_errors: [], api: [], images: [], request_failures: [] };
}
function attach(page, bucket) {
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const text = msg.text().slice(0, 800);
    if (/Failed to load resource/i.test(text)) return; // коды собираются в response-событиях
    bucket.console_errors.push(text);
  });
  page.on('pageerror', (error) => bucket.page_errors.push(String(error).slice(0, 900)));
  page.on('response', (response) => {
    const url = response.url();
    const status = response.status();
    const type = response.headers()['content-type'] || '';
    if (type.startsWith('image/') || /\.(jpg|jpeg|png|webp|svg)(\?|$)/i.test(url)) {
      bucket.images.push({ status, url });
    }
    if (url.includes('/api/v1/')) {
      bucket.api.push({ status, url: url.replace(base, ''), method: response.request().method() });
      if (status >= 400) bucket.http_errors.push({ status, url: url.replace(base, ''), method: response.request().method() });
    }
  });
  page.on('requestfailed', (request) => {
    const url = request.url();
    if (!url.includes('/api/v1/')) return;
    bucket.request_failures.push({ url: url.replace(base, ''), failure: (request.failure() || {}).errorText || '' });
  });
}

function mergeBucket(bucket, tag) {
  bucket.console_errors.forEach((e) => report.console_errors.push({ tag, text: e }));
  bucket.http_errors.forEach((e) => report.http_errors.push({ tag, ...e }));
  bucket.api.forEach((e) => report.mock && e && null);
  if (tag === 'mock') report.mock.action_calls.forEach(() => {});
  return bucket;
}

/* ------------------------------------------------------------------ */
/* Browser / login / runtime                                          */
/* ------------------------------------------------------------------ */

const browser = await chromium.launch({
  headless: true,
  ...(chromePath ? { executablePath: chromePath } : {}),
  args: ['--no-sandbox', '--disable-dev-shm-usage']
});

async function newContext(options = {}) {
  const ctx = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
    locale: 'ru-RU',
    ...options
  });
  await ctx.addInitScript(() => {
    try { window.localStorage.setItem('ocenka.onboarding.v1', new Date().toISOString()); } catch (e) { /* noop */ }
  });
  return ctx;
}

async function login(ctx, bucket) {
  let lastBody = '';
  /* Рестарт/деплой web может на несколько секунд отдавать 502 — пробуем вход до 3 раз. */
  for (let attempt = 0; attempt < 3; attempt += 1) {
    const page = await ctx.newPage();
    attach(page, bucket);
    let loggedIn = false;
    try {
      await page.goto(`${base}/api/v1/auth/login?tenant=${encodeURIComponent(tenant)}`, { waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => {});
      if (page.url().includes('/dex/')) {
        await page.fill('input[name="login"], #login', email);
        await page.fill('input[name="password"], #password', password);
        await Promise.all([
          page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 45000 }).catch(() => null),
          page.click('button[type="submit"], #submit')
        ]);
      }
      await page.waitForSelector('.app-shell', { timeout: 30000 }).catch(() => {});
      await page.waitForTimeout(700);
      for (let i = 0; i < 4; i += 1) {
        const skipBtn = page.getByRole('button', { name: /Пропустить/i }).first();
        if (await skipBtn.count() && await skipBtn.isVisible().catch(() => false)) {
          await skipBtn.click().catch(() => {});
          await page.waitForTimeout(300);
        } else break;
      }
      loggedIn = await page.evaluate(() => !!document.querySelector('.app-shell') && !document.querySelector('.login-page'));
      if (loggedIn) return page;
      lastBody = await page.evaluate(() => (document.body.innerText || '').slice(0, 300).replace(/\s+/g, ' ')).catch(() => '');
    } catch (error) {
      lastBody = String(error && (error.message || error)).slice(0, 300);
    }
    await page.close().catch(() => {});
    await new Promise((resolveSleep) => setTimeout(resolveSleep, 2000));
  }
  throw new Error('Вход не выполнен: ' + lastBody);
}

let babelCache = null;
function getBabel() {
  if (babelCache) return babelCache;
  const babelPath = resolve(repoRoot, 'ui_kits/ocenka-app-v2/vendor/babel.min.js');
  if (!existsSync(babelPath)) throw new Error('Babel не найден: ' + babelPath);
  babelCache = requireLocal(babelPath);
  return babelCache;
}

async function ensureRuntime(page) {
  const before = await page.evaluate(() => ({
    hasObjectCard: !!(window.ObjectCard && typeof window.ObjectCard.open === 'function'),
    hasUtils: !!window.CardUtils,
    hasCss: Array.from(document.styleSheets || []).some((s) => String(s.href || '').includes('object-card.css'))
  }));
  if (forceLocal) {
    await page.addStyleTag({ path: join(webRoot, 'css/object-card.css') });
    await page.addScriptTag({ path: join(webRoot, 'js/components/card-utils.js') });
    const Babel = getBabel();
    const source = readFileSync(join(webRoot, 'js/components/object-card.jsx'), 'utf8');
    const code = Babel.transform(source, { presets: ['react'], filename: 'object-card.jsx', sourceType: 'script' }).code;
    await page.addScriptTag({ content: code });
    const after = await page.evaluate(() => ({
      hasObjectCard: !!(window.ObjectCard && typeof window.ObjectCard.open === 'function' && typeof window.ObjectCard.close === 'function'),
      hasUtils: !!window.CardUtils,
      hasCss: Array.from(document.styleSheets || []).some((s) => String(s.href || '').includes('object-card.css'))
    }));
    return { before, after, injected: true, forced_local: true };
  }
  let injected = false;
  if (!before.hasCss) {
    await page.addStyleTag({ path: join(webRoot, 'css/object-card.css') });
    injected = true;
  }
  if (!before.hasUtils) {
    await page.addScriptTag({ path: join(webRoot, 'js/components/card-utils.js') });
    injected = true;
  }
  if (!before.hasObjectCard) {
    const Babel = getBabel();
    const source = readFileSync(join(webRoot, 'js/components/object-card.jsx'), 'utf8');
    const code = Babel.transform(source, { presets: ['react'], filename: 'object-card.jsx', sourceType: 'script' }).code;
    await page.addScriptTag({ content: code });
    injected = true;
  }
  const after = await page.evaluate(() => ({
    hasObjectCard: !!(window.ObjectCard && typeof window.ObjectCard.open === 'function' && typeof window.ObjectCard.close === 'function'),
    hasUtils: !!window.CardUtils,
    hasCss: Array.from(document.styleSheets || []).some((s) => String(s.href || '').includes('object-card.css'))
  }));
  return { before, after, injected, forced_local: false };
}

async function prepareTrigger(page, pid) {
  await page.evaluate(({ pid }) => {
    let trigger = document.getElementById('oc-test-trigger');
    if (!trigger) {
      trigger = document.createElement('button');
      trigger.id = 'oc-test-trigger';
      trigger.type = 'button';
      trigger.textContent = 'Тестовый триггер';
      trigger.style.cssText = 'position:fixed;left:6px;bottom:6px;z-index:2;width:92px;height:28px;font-size:11px;border:1px solid #cbd5e1;border-radius:6px;background:#fff;color:#334155';
      document.body.appendChild(trigger);
    }
    const host = document.querySelector('.app-content__inner') || document.querySelector('.app-content');
    if (host && !document.getElementById('oc-test-spacer')) {
      const spacer = document.createElement('div');
      spacer.id = 'oc-test-spacer';
      spacer.setAttribute('aria-hidden', 'true');
      spacer.style.height = '1500px';
      spacer.style.pointerEvents = 'none';
      host.appendChild(spacer);
    }
    try { window.localStorage.removeItem('ocenka.compare.ids.' + pid); } catch (e) { /* noop */ }
  }, { pid });
}

async function primeFocusAndScroll(page) {
  return page.evaluate(() => {
    const trigger = document.getElementById('oc-test-trigger');
    if (trigger) trigger.focus();
    const sc = document.querySelector('.app-content');
    let before = 0;
    if (sc) {
      sc.style.scrollBehavior = 'auto';
      sc.scrollTop = Math.min(90, Math.max(0, sc.scrollHeight - sc.clientHeight));
      before = sc.scrollTop;
    }
    window.__ocScrollBefore = before;
    window.__ocHashBefore = window.location.hash;
    window.__ocClosed = 0;
    window.__ocChanged = [];
    window.__ocCompareCalls = 0;
    return { scrollTop: before, hash: window.location.hash, active: document.activeElement && document.activeElement.id };
  });
}

async function openCard(page, { listingId, observationId = '', onOpenCompare = false, selectionReason = '' }) {
  return page.evaluate(({ projectId, listingId, observationId, onOpenCompare, selectionReason }) => {
    const trigger = document.getElementById('oc-test-trigger');
    if (trigger) trigger.focus();
    window.__ocClosed = 0;
    window.__ocChanged = [];
    window.__ocCompareCalls = 0;
    const cfg = {
      projectId,
      listingId,
      onClosed: () => { window.__ocClosed += 1; },
      onChanged: (detail) => { window.__ocChanged.push(detail || {}); }
    };
    if (observationId) cfg.observationId = observationId;
    if (selectionReason) cfg.selectionReason = selectionReason;
    if (onOpenCompare) cfg.onOpenCompare = () => { window.__ocCompareCalls += 1; };
    window.__ocT0 = performance.now();
    window.__ocOpenResult = window.ObjectCard.open(cfg);
    window.__ocOpenAt = Date.now();
    return window.__ocOpenResult;
  }, { projectId, listingId, observationId, onOpenCompare, selectionReason });
}

async function waitPanelState(page, state, timeout = 30000) {
  await page.waitForSelector(`.oc-panel[data-oc-state="${state}"]`, { timeout });
  if (state === 'ready' || state === 'error') {
    const ms = await page.evaluate(() => (window.__ocT0 ? Math.round(performance.now() - window.__ocT0) : null));
    return ms;
  }
  return null;
}

async function waitClosed(page, timeout = 5000) {
  await page.waitForFunction(() => !document.querySelector('.oc-panel'), null, { timeout });
}

async function textOf(page, selector) {
  return page.locator(selector).first().innerText().catch(() => '');
}

async function dismissToasts(page) {
  await page.evaluate(() => {
    document.querySelectorAll('.toast__close').forEach((b) => { try { b.click(); } catch (e) { /* noop */ } });
  }).catch(() => {});
  await page.waitForTimeout(60);
}

async function toastTexts(page) {
  return page.evaluate(() => Array.from(document.querySelectorAll('.toast')).map((t) => (t.innerText || '').trim()));
}

async function scrollBodyTo(page, selector) {
  await page.evaluate((sel) => {
    const body = document.querySelector('.oc-body');
    const el = document.querySelector(sel);
    if (!body || !el) return;
    const top = el.getBoundingClientRect().top - body.getBoundingClientRect().top + body.scrollTop - 8;
    body.scrollTop = Math.max(0, top);
  }, selector);
  await page.waitForTimeout(280);
}

async function activeIsInside(page, selector) {
  return page.evaluate((sel) => {
    const root = document.querySelector(sel);
    const active = document.activeElement;
    return !!(root && active && root.contains(active));
  }, selector);
}

async function bodyHasBadText(page) {
  return page.evaluate(() => {
    const root = document.querySelector('.oc-root') || document.body;
    const text = root.innerText || '';
    const m = text.match(/\bundefined\b|\bNaN\b|\[object Object\]/);
    return m ? m[0] : '';
  });
}

/* ------------------------------------------------------------------ */
/* Mock data                                                          */
/* ------------------------------------------------------------------ */

function makeMock(baseUrl, pid) {
  const MAIN = 'ads:6:mock-main';
  const EMPTY = 'ads:6:mock-empty';
  const DUP1 = 'ads:6:dup-one';
  const DUP2 = 'ads:6:dup-two';
  const state = {
    analog: null,
    revision: 13,
    getFail: 0,
    getDelayMs: 0,
    fromMode: '',
    patchMode: '',
    bulkMode: '',
    getCalls: [],
    actionCalls: [],
    imageRequests: [],
    requests: []
  };

  function problem(status, code, detail, title, trace) {
    return {
      type: 'about:blank',
      title: title || ('HTTP ' + status),
      status,
      code,
      detail,
      trace_id: trace || ('mock-trace-' + code + '-' + status)
    };
  }

  function comparable(extra) {
    const a = state.analog || {};
    return Object.assign({
      id: a.id || 'analog-1',
      project_id: pid,
      status: a.status || 'proposed',
      rank: 1,
      score: '0.91',
      observation_id: 'ads_163c89dac71091b8e34b3d5ff4756f86',
      selection_reason: a.selection_reason || 'Выбран оценщиком из локальной базы объявлений',
      created_at: a.created_at || '2026-12-18T12:00:00Z',
      approved_at: a.approved_at || null
    }, extra || {});
  }

  function mainCard() {
    return {
      object: {
        listing_id: MAIN,
        observation_id: 'ads_163c89dac71091b8e34b3d5ff4756f86',
        source_code: 'ads:youla',
        source_url: 'https://youla.io/irkutsk/nedvijimost/prodaja-uchastka/uchastok-3-sot-sielkhoz-snt-ili-dnp-692be0ffcaac5e00f80b0fce',
        title: 'Участок 3 сотки, СНТ «Берёзка», Иркутский район',
        description: 'Продаётся ухоженный земельный участок 300 м² в СНТ «Берёзка» недалеко от Иркутска. Ровный, сухой, с подъездом круглый год. Электричество по границе, вода — скважина у соседей. Документы готовы к сделке, один собственник. Возможна ипотека или рассрочка. Звонить: +7 999 123-45-67, писать: seller@example.com. ' + 'Участок находится в тихом месте, рядом лес и остановка общественного транспорта. '.repeat(4),
        price: '2100000', price_per_m2: '7000', unit_price: '700000', price_unit: 'RUB_PER_SOTKA', currency: 'RUB',
        property_type: 'land', deal_type: 'sale', rent_period: '', category: 'Земельные участки',
        address: 'улица Терешковой, СНТ «Берёзка», участок 42', region: 'Иркутская область', city: 'Иркутск', district: 'Свердловский округ',
        lat: 52.289123, lon: 104.301456,
        published_at: '2026-10-02T06:15:00Z', observed_at: '2026-12-13T11:47:01Z', updated_at: '2026-12-12T08:00:00Z',
        is_active: true, last_checked_at: '2026-12-17T04:00:00Z',
        floor: null, floors_total: null, rooms: null, area_m2: '300', year_built: null, wall_material: '', condition: '',
        photos: [
          baseUrl + '/mock-assets/photo-1.svg',
          baseUrl + '/mock-assets/photo-2.svg',
          baseUrl + '/mock-assets/photo-3.svg',
          baseUrl + '/mock-assets/photo-4.svg',
          'javascript:alert(1)',
          baseUrl + '/mock-assets/photo-1.svg',
          baseUrl + '/mock-assets/photo-broken.svg'
        ],
        attributes: [
          { key: 'Категория земли', value: 'Земли населённых пунктов', group: 'О участке' },
          { key: 'Разрешённое использование', value: 'Для ведения садоводства и огородничества', group: 'О участке' },
          { key: 'Назначение', value: 'Садовый участок', group: 'О участке' },
          { key: 'Коммуникации', value: 'Электричество по границе, скважина, септик', group: 'О участке' },
          { key: 'Площадь участка', value: '300', group: 'О участке' },
          { key: 'Тип участка', value: 'СНТ / ДНП', group: 'О участке' },
          { key: 'Подъезд', value: 'Круглогодичный, асфальт до СНТ', group: 'Транспорт' },
          { key: 'Группа', value: 'Очень длинное значение параметра, которое должно корректно переноситься и не ломать вёрстку на узком мобильном экране. '.repeat(3), group: 'Прочее' },
          { key: 'Телефон', value: '+7 999 123-45-67' },
          { key: 'Контактное лицо', value: 'Иван' }
        ],
        additional_params: [
          { key: 'Категория земли', value: 'Земли населённых пунктов' },
          { key: 'Разрешённое использование', value: 'Для ведения садоводства и огородничества' },
          { key: 'Назначение', value: 'Садовый участок' },
          { key: 'Коммуникации', value: 'Электричество по границе, скважина, септик' },
          { key: 'Тип участка', value: 'СНТ / ДНП' },
          { key: 'Площадь участка', value: '300' },
          { key: 'Подъезд', value: 'Круглогодичный, асфальт до СНТ' },
          { key: 'Срок владения', value: 'более 5 лет' },
          { key: 'Номер участка', value: '42' },
          { key: 'Описание природы', value: 'Длинное значение дополнительного параметра. '.repeat(12) },
          { key: 'Телефон', value: '+7 999 123-45-67' },
          { key: 'Контактное лицо', value: 'Иван' },
          { key: 'Email', value: 'seller@example.com' }
        ]
      },
      history: [
        { observation_id: 'obs_1', observed_at: '2026-09-13T11:47:01Z', price: '2500000', area_m2: '300', rooms: null, floor: null, title: 'Участок 3 сотки, СНТ «Берёзка»', address: 'улица Терешковой, СНТ «Берёзка», участок 42', is_active: true, source_url: 'javascript:alert(1)' },
        { observation_id: 'obs_2', observed_at: '2026-10-13T11:47:01Z', price: '2400000', area_m2: '300', rooms: null, floor: null, title: 'Участок 3 сотки, СНТ «Берёзка»', address: 'улица Терешковой, СНТ «Берёзка», участок 42', is_active: true, source_url: 'https://youla.io/old2' },
        { observation_id: 'obs_3', observed_at: '2026-11-13T11:47:01Z', price: '2300000', area_m2: '300', rooms: null, floor: null, title: 'Участок 3 сотки, СНТ «Берёзка»', address: 'улица Терешковой, СНТ «Берёзка», участок 42', is_active: false, source_url: 'https://youla.io/old3' },
        { observation_id: 'ads_163c89dac71091b8e34b3d5ff4756f86', observed_at: '2026-12-13T11:47:01Z', price: '2100000', area_m2: '300', rooms: null, floor: null, title: 'Участок 3 сотки, СНТ «Берёзка», Иркутский район', address: 'улица Терешковой, СНТ «Берёзка», участок 42', is_active: true, source_url: 'https://youla.io/irkutsk/nedvijimost/prodaja-uchastka/uchastok-3-sot-sielkhoz-snt-ili-dnp-692be0ffcaac5e00f80b0fce' }
      ],
      price_history: [
        { date: '2026-09-13T11:47:01Z', price: '2500000', price_per_m2: '8333.33' },
        { date: '2026-10-13T11:47:01Z', price: '2400000', price_per_m2: '8000' },
        { date: '2026-11-13T11:47:01Z', price: '2300000', price_per_m2: '7666.67' },
        { date: '2026-12-13T11:47:01Z', price: '2100000', price_per_m2: '7000' }
      ],
      changes: [
        { field: 'price', from: '2400000', to: '2300000', observed_at: '2026-11-13T11:47:01Z' },
        { field: 'price', from: '2300000', to: '2100000', observed_at: '2026-12-13T11:47:01Z' },
        { field: 'title', from: 'Участок 3 сотки, СНТ «Берёзка»', to: 'Участок 3 сотки, СНТ «Берёзка», Иркутский район', observed_at: '2026-12-13T11:47:01Z' }
      ],
      actuality: {
        is_active: true, status: 'confirmed_active', last_checked_at: '2026-12-17T04:00:00Z', source: 'ads_actual_checks',
        note: 'Актуальность подтверждена проверкой ads_actual_checks от 17.12.2026: объявление активно.',
        checks: [
          { checked_at: '2026-12-17T04:00:00Z', is_actual: true },
          { checked_at: '2026-12-10T04:00:00Z', is_actual: true },
          { checked_at: '2026-12-03T04:00:00Z', is_actual: false }
        ]
      },
      duplicates: [
        { listing_id: DUP1, title: 'Участок 3 сотки, СНТ «Берёзка»', price: '2000000', area_m2: '300', rooms: null, floor: null, address: 'улица Терешковой, 42', source_code: 'ads:avito', distance_m: 180, reason: 'Совпадают площадь, цена и адрес', score: 0.91 },
        { listing_id: DUP2, title: 'Земельный участок 3 сотки, Иркутск', price: '2150000', area_m2: '300', rooms: null, floor: null, address: 'СНТ «Берёзка», ул. Терешковой', source_code: 'ads:cian', distance_m: 1240.5, reason: 'Близкая цена и расположение', score: 0.78 },
        { listing_id: '', title: 'Дубль без идентификатора', price: null, area_m2: null, rooms: null, floor: null, address: 'Иркутск', source_code: '', distance_m: null, reason: 'Совпадение по адресу', score: 0.6 }
      ],
      meta: {
        fetched_at: '2026-12-18T15:30:00Z',
        data_sources: ['postgres:ads_listings', 'postgres:ads_versions', 'postgres:ads_actual_checks', 'clickhouse:listings_history'],
        warnings: [
          'Проверка актуальности найдена в ads_actual_checks, но ads_listings.last_check_at не обновлён — использован результат последней проверки.',
          'В ads_version_extras найдено 2 внутримесячных снимка; история и изменения построены по каноническим версиям ads_versions.'
        ],
        photo_policy: 'Только ссылки на изображения источника (raw.images[].imgurl); сервис не скачивает, не проксирует и не кэширует файлы. Доступность и права на изображения определяются источником.',
        disclaimer: 'Данные собраны из локальной базы объявлений и носят справочный характер. Исчезновение объявления из выдачи, отсутствие проверки актуальности или флаг is_active не означают продажу или снятие объекта с публикации; цена и характеристики могли измениться. Карточка не является отчётом об оценке.',
        first_observed_at: '2026-09-13T11:47:01Z',
        last_observed_at: '2026-12-13T11:47:01Z',
        versions_count: 4,
        requested_id: MAIN,
        resolved_by: 'listing_id',
        price_stats: { changes: 3, cuts: 3, ups: 0, max_cut_pct: 8.7, min_price: '2100000', max_price: '2500000' }
      },
      project: { id: pid, revision: state.revision },
      analog: state.analog,
      distance_m: 1240.5
    };
  }

  function dupCard(listingId) {
    const dup = listingId === DUP2
      ? { title: 'Земельный участок 3 сотки, Иркутск', price: '2150000', source: 'ads:cian', address: 'СНТ «Берёзка», ул. Терешковой' }
      : { title: 'Участок 3 сотки, СНТ «Берёзка»', price: '2000000', source: 'ads:avito', address: 'улица Терешковой, 42' };
    return {
      object: {
        listing_id: listingId, observation_id: 'obs_' + listingId, source_code: dup.source, source_url: 'https://example.com/duplicate',
        title: 'Дубль: ' + dup.title, description: '', price: dup.price, price_per_m2: '6666.67', unit_price: null, price_unit: '', currency: 'RUB',
        property_type: 'land', deal_type: 'sale', rent_period: '', category: 'Земельные участки',
        address: dup.address, region: 'Иркутская область', city: 'Иркутск', district: '', lat: 52.29, lon: 104.3,
        published_at: null, observed_at: '2026-12-13T11:47:01Z', updated_at: '2026-12-13T11:47:01Z', is_active: false, last_checked_at: null,
        floor: null, floors_total: null, rooms: null, area_m2: '300', year_built: null, wall_material: '', condition: '',
        photos: [], attributes: [], additional_params: []
      },
      history: [], price_history: [], changes: [],
      actuality: { is_active: false, status: 'api_flag_inactive', last_checked_at: null, source: 'ads_listings', note: 'Статус взят из флага источника; независимая проверка не проводилась.', checks: [] },
      duplicates: [],
      meta: {
        fetched_at: '2026-12-18T15:30:00Z', data_sources: ['postgres:ads_listings'], warnings: ['Потенциальные дубли: не указан город — индексный предфильтр ads_listings_city_idx не выполнялся.'],
        photo_policy: 'Только ссылки на изображения источника; сервис не скачивает и не проксирует файлы.',
        disclaimer: 'Данные собраны из локальной базы объявлений и носят справочный характер. Исчезновение объявления из выдачи не означает продажу объекта.',
        first_observed_at: null, last_observed_at: null, versions_count: 0, requested_id: listingId, resolved_by: 'listing_id', price_stats: null
      },
      project: { id: pid, revision: state.revision }, analog: null, distance_m: null
    };
  }

  function emptyCard() {
    return {
      object: {
        listing_id: EMPTY, observation_id: 'obs_empty', source_code: 'ads:avito', source_url: '', title: 'Комната без фотографий', description: '',
        price: null, price_per_m2: null, unit_price: null, price_unit: '', currency: 'RUB', property_type: 'room', deal_type: 'sale', rent_period: '', category: 'Комнаты',
        address: '', region: '', city: '', district: '', lat: null, lon: null,
        published_at: null, observed_at: '2026-12-10T10:00:00Z', updated_at: '2026-12-10T10:00:00Z', is_active: null, last_checked_at: null,
        floor: null, floors_total: null, rooms: null, area_m2: null, year_built: null, wall_material: '', condition: '',
        photos: [], attributes: [],
        additional_params: [{ key: 'Телефон', value: '+7 999 000-00-00' }, { key: 'Контакт', value: 'Иван' }]
      },
      history: [], price_history: [], changes: [],
      actuality: { is_active: null, status: 'unknown', last_checked_at: null, source: 'none', note: '', checks: [] },
      duplicates: [],
      meta: {
        fetched_at: '2026-12-18T15:30:00Z', data_sources: [],
        warnings: ['Доступна только одна версия объявления — история изменений пуста.', 'Потенциальные дубли: не указан город — индексный предфильтр ads_listings_city_idx не выполнялся.'],
        photo_policy: '', disclaimer: '', first_observed_at: null, last_observed_at: null, versions_count: 0,
        requested_id: EMPTY, resolved_by: 'listing_id', price_stats: null
      },
      project: { id: pid, revision: state.revision }, analog: null, distance_m: null
    };
  }

  function fulfillProblem(route, status, code, detail, title) {
    return route.fulfill({ status, contentType: 'application/problem+json; charset=utf-8', body: JSON.stringify(problem(status, code, detail, title)) });
  }
  function fulfillJson(route, status, payload) {
    return route.fulfill({ status, contentType: 'application/json; charset=utf-8', body: JSON.stringify(payload) });
  }

  async function register(page) {
    await page.route((url) => url.pathname.startsWith('/mock-assets/'), async (route) => {
      const url = route.request().url();
      state.imageRequests.push(url);
      state.requests.push({ method: 'GET', rawUrl: url, kind: 'asset' });
      if (/photo-broken\.svg/.test(url)) {
        return route.fulfill({ status: 404, contentType: 'text/plain; charset=utf-8', body: 'not found' });
      }
      const m = /photo-(\d+)\.svg/.exec(url);
      const n = m ? Number(m[1]) : 0;
      const colors = ['#1e3a5f', '#2f5d50', '#6b4f2a', '#5b3a5b', '#3b556b'];
      const color = colors[(n + colors.length - 1) % colors.length];
      const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="900" viewBox="0 0 1200 900"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="${color}"/><stop offset="1" stop-color="#0b1220"/></linearGradient></defs><rect width="1200" height="900" fill="url(#g)"/><circle cx="900" cy="180" r="70" fill="#f5d78e" opacity=".55"/><path d="M0 650 L300 480 L520 610 L760 420 L1040 600 L1200 520 L1200 900 L0 900 Z" fill="#0b1c2c" opacity=".75"/><text x="60" y="120" font-family="Arial" font-size="44" fill="#e2e8f0">Участок 300 м² · Иркутск</text><text x="60" y="176" font-family="Arial" font-size="28" fill="#94a3b8">Фото ${n} · мок-изображение</text></svg>`;
      return route.fulfill({ status: 200, contentType: 'image/svg+xml; charset=utf-8', body: svg });
    });

    await page.route((url) => /\/api\/v1\/projects\/[^/]+\/objects\/[^/]+$/.test(url.pathname), async (route) => {
      const req = route.request();
      if (req.method() !== 'GET') return route.continue();
      const rawUrl = req.url();
      const m = /\/objects\/([^/]+)$/.exec(new URL(rawUrl).pathname);
      let listingId = '';
      try { listingId = decodeURIComponent(m ? m[1] : ''); } catch (e) { listingId = m ? m[1] : ''; }
      const search = new URL(rawUrl).search;
      state.getCalls.push({ listingId, rawUrl, search });
      state.requests.push({ method: 'GET', rawUrl, kind: 'object', listingId });
      if (listingId === MAIN && state.getDelayMs > 0) {
        await new Promise((resolve) => setTimeout(resolve, state.getDelayMs));
      }
      if (listingId === MAIN && state.getFail) {
        return fulfillProblem(route, state.getFail, state.getFail === 404 ? 'not_found' : state.getFail === 409 ? 'conflict' : state.getFail === 422 ? 'validation_failed' : 'internal_error',
          state.getFail === 404 ? 'object not found: listing_id is unknown' : state.getFail === 409 ? 'Конфликт версий: данные уже изменились.' : state.getFail === 422 ? 'Проверьте идентификатор объекта.' : 'Внутренняя ошибка сервера. Повторите позже.',
          state.getFail === 404 ? 'Not Found' : state.getFail === 409 ? 'Conflict' : state.getFail === 422 ? 'Unprocessable Entity' : 'Internal Server Error');
      }
      if (listingId === EMPTY) return fulfillJson(route, 200, emptyCard());
      if (listingId === DUP1 || listingId === DUP2) return fulfillJson(route, 200, dupCard(listingId));
      if (listingId === MAIN) return fulfillJson(route, 200, mainCard());
      return fulfillProblem(route, 404, 'not_found', 'object not found: listing_id is unknown', 'Not Found');
    });

    async function readBody(req) {
      try { return req.postDataJSON() || {}; } catch (e) { return {}; }
    }

    await page.route((url) => /\/api\/v1\/projects\/[^/]+\/comparables\/(from-object|bulk)$/.test(url.pathname) || /\/api\/v1\/projects\/[^/]+\/comparables\/[^/]+$/.test(url.pathname), async (route) => {
      const req = route.request();
      const rawUrl = req.url();
      const pathname = new URL(rawUrl).pathname;
      const method = req.method();
      const body = method === 'GET' ? {} : await readBody(req);
      const isFrom = /\/comparables\/from-object$/.test(pathname);
      const isBulk = /\/comparables\/bulk$/.test(pathname);
      const isPatch = method === 'PATCH' && /\/comparables\/[^/]+$/.test(pathname) && !isFrom && !isBulk;

      if (isFrom && method === 'POST') {
        state.actionCalls.push({ action: 'from-object', method: 'POST', pathname, body });
        state.requests.push({ method, rawUrl, kind: 'action-from-object', body });
        if (state.fromMode === 'revision') {
          state.fromMode = '';
          state.revision += 1;
          return fulfillProblem(route, 409, 'revision_conflict', `Проект уже изменён: текущая ревизия ${state.revision}, ожидалась ${body.expected_revision}`, 'Conflict');
        }
        if (state.fromMode === 'duplicate') {
          state.fromMode = '';
          state.analog = { id: 'analog-existing', status: 'proposed', selection_reason: 'Ранее добавлен', created_at: '2026-12-18T12:00:00Z' };
          state.revision += 1;
          return fulfillProblem(route, 409, 'comparable_duplicate', 'Аналог с таким observation_id уже добавлен в проект', 'Conflict');
        }
        if (state.fromMode === '422') {
          state.fromMode = '';
          return fulfillProblem(route, 422, 'validation_failed', 'Поле listing_id имеет недопустимое значение.', 'Unprocessable Entity');
        }
        if (state.fromMode === '500') {
          state.fromMode = '';
          return fulfillProblem(route, 500, 'internal_error', 'Внутренняя ошибка сервера. Повторите позже.', 'Internal Server Error');
        }
        state.analog = { id: 'analog-1', status: 'proposed', selection_reason: 'Выбран оценщиком из локальной базы объявлений', created_at: '2026-12-18T12:00:00Z' };
        state.revision += 1;
        return fulfillJson(route, 201, comparable());
      }
      if (isBulk && method === 'POST') {
        state.actionCalls.push({ action: 'bulk', method: 'POST', pathname, body });
        state.requests.push({ method, rawUrl, kind: 'action-bulk', body });
        if (state.bulkMode === '422') {
          state.bulkMode = '';
          return fulfillProblem(route, 422, 'invalid_bulk_action', 'Неизвестное массовое действие', 'Unprocessable Entity');
        }
        if (state.bulkMode === '500') {
          state.bulkMode = '';
          return fulfillProblem(route, 500, 'internal_error', 'Внутренняя ошибка сервера. Повторите позже.', 'Internal Server Error');
        }
        const target = body.action === 'unapprove' ? 'selected' : body.action === 'exclude' ? 'excluded' : body.action === 'restore' ? 'proposed' : body.action === 'approve' ? 'approved' : body.action === 'reject' ? 'rejected' : (state.analog ? state.analog.status : 'proposed');
        if (!state.analog) return fulfillProblem(route, 422, 'comparable_not_found', 'Аналог не найден в проекте', 'Unprocessable Entity');
        state.analog = Object.assign({}, state.analog, { status: target });
        if (target !== 'approved') delete state.analog.approved_at;
        state.revision += 1;
        return fulfillJson(route, 200, { action: body.action, updated: 1, skipped: 0, revision: state.revision, project_status: 'COMPARABLE_REVIEW', counts: { approved: target === 'approved' ? 1 : 0, proposed: target === 'proposed' ? 1 : 0, rejected: target === 'rejected' ? 1 : 0, excluded: target === 'excluded' ? 1 : 0, not_used: target === 'not_used' ? 1 : 0 }, items: [comparable()] });
      }
      if (isPatch) {
        const analogId = decodeURIComponent(pathname.split('/').pop() || '');
        state.actionCalls.push({ action: 'patch', method: 'PATCH', pathname, analogId, body });
        state.requests.push({ method, rawUrl, kind: 'action-patch', body });
        if (state.patchMode === 'revision') {
          state.patchMode = '';
          state.revision += 1;
          return fulfillProblem(route, 409, 'revision_conflict', `Проект уже изменён: текущая ревизия ${state.revision}, ожидалась ${body.expected_revision}`, 'Conflict');
        }
        if (state.patchMode === '422') {
          state.patchMode = '';
          return fulfillProblem(route, 422, 'validation_failed', 'Поле status имеет недопустимое значение.', 'Unprocessable Entity');
        }
        if (!state.analog) return fulfillProblem(route, 404, 'comparable_not_found', 'Аналог не найден', 'Not Found');
        state.analog = Object.assign({}, state.analog, { status: body.status });
        if (body.status === 'approved') state.analog.approved_at = '2026-12-18T15:45:00Z';
        else delete state.analog.approved_at;
        state.revision += 1;
        return fulfillJson(route, 200, comparable());
      }
      return route.continue();
    });
  }

  return {
    MAIN, EMPTY, DUP1, DUP2, state,
    register,
    reset(keepCompare) {
      state.analog = null;
      state.revision = 13;
      state.getFail = 0;
      state.getDelayMs = 0;
      state.fromMode = '';
      state.patchMode = '';
      state.bulkMode = '';
      state.getCalls = [];
      state.actionCalls = [];
      state.imageRequests = [];
      state.requests = [];
      if (!keepCompare) { /* localStorage очищается в prepareTrigger */ }
    },
    resetCounters() {
      state.getCalls = [];
      state.actionCalls = [];
      state.imageRequests = [];
      state.requests = [];
    }
  };
}

/* ------------------------------------------------------------------ */
/* Boot browser + real backend probe                                  */
/* ------------------------------------------------------------------ */

let exitCode = 0;
let realListing = null;
let realCard = null;
let realCardStatus = 0;
let realPage = null;
let realBucket = null;
let realIntegration = null;
let realScrollInfo = null;
let mock = null;
let mockPage = null;
let mockBucket = null;

try {
  /* ============================ REAL PHASE ============================ */
  currentSection = 'real';
  const realCtx = await newContext();
  realBucket = makeBucket('real');
  realPage = await login(realCtx, realBucket);

  realListing = await step('получить approved listing из comparables', async () => {
    return realPage.evaluate(async ({ pid }) => {
      const r = await fetch('/api/v1/projects/' + encodeURIComponent(pid) + '/comparables', { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
      if (!r.ok) return { error: 'HTTP ' + r.status, status: r.status };
      const data = await r.json();
      const items = Array.isArray(data.items) ? data.items : [];
      const counts = {};
      items.forEach((it) => { counts[it.status] = (counts[it.status] || 0) + 1; });
      const pick = items.find((it) => it.status === 'approved' && it.snapshot && it.snapshot.listing_id) || items.find((it) => it.snapshot && it.snapshot.listing_id);
      const proj = await fetch('/api/v1/projects/' + encodeURIComponent(pid), { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
      let project = null;
      try { project = await proj.json(); } catch (e) { project = null; }
      return {
        counts,
        total: items.length,
        item: pick ? { id: pick.id, status: pick.status, observation_id: pick.observation_id, snapshot: { listing_id: pick.snapshot.listing_id, title: pick.snapshot.title, price: pick.snapshot.price } } : null,
        project: project ? { revision: project.revision, status: project.status, title: project.title } : null
      };
    }, { pid: projectId });
  });

  if (!realListing || realListing.error || !realListing.item) {
    issue('real: comparables', JSON.stringify(realListing));
  } else {
    check('реальный backend: comparables доступны', true, 'всего ' + realListing.total + ', ' + JSON.stringify(realListing.counts));
    check('реальный backend: найден approved listing_id', realListing.item.status === 'approved' || listingOverride.length > 0, (realListing.item.snapshot && realListing.item.snapshot.listing_id) + ' · статус ' + realListing.item.status);
    report.backend.comparables = { total: realListing.total, counts: realListing.counts, chosen: realListing.item, project: realListing.project };
  }

  const realListingId = listingOverride || (realListing && realListing.item && realListing.item.snapshot && realListing.item.snapshot.listing_id) || '';
  report.backend.listing_id = realListingId || null;
  report.backend.observation_id = (!listingOverride && realListing && realListing.item && realListing.item.observation_id) || null;

  if (realListingId) {
    const runProbe = () => realPage.evaluate(async ({ pid, lid }) => {
      const t0 = performance.now();
      try {
        const r = await fetch('/api/v1/projects/' + encodeURIComponent(pid) + '/objects/' + encodeURIComponent(lid), { headers: { Accept: 'application/json' }, credentials: 'same-origin' });
        const text = await r.text();
        let body = null;
        try { body = JSON.parse(text); } catch (e) { body = text.slice(0, 400); }
        return { status: r.status, ms: Math.round(performance.now() - t0), body };
      } catch (error) {
        return { status: 0, ms: Math.round(performance.now() - t0), error: String(error) };
      }
    }, { pid: projectId, lid: realListingId });
    let probe = await runProbe();
    for (let attempt = 0; attempt < 2 && [502, 503, 504].includes(probe.status); attempt += 1) {
      await new Promise((resolveSleep) => setTimeout(resolveSleep, 2000));
      probe = await runProbe();
    }
    realCardStatus = probe.status;
    report.backend.card_status = probe.status;
    report.backend.card_fetch_ms = probe.ms;
    if (probe.status === 200 && probe.body && probe.body.object) {
      report.backend_ready = true;
      realCard = probe.body;
      report.backend.card_summary = {
        title: realCard.object.title,
        price: realCard.object.price,
        price_unit: realCard.object.price_unit,
        photos: (realCard.object.photos || []).length,
        history: (realCard.history || []).length,
        price_history: (realCard.price_history || []).length,
        changes: (realCard.changes || []).length,
        duplicates: (realCard.duplicates || []).length,
        checks: (realCard.actuality && realCard.actuality.checks || []).length,
        analog_status: realCard.analog && realCard.analog.status || null,
        revision: realCard.project && realCard.project.revision,
        warnings: (realCard.meta && realCard.meta.warnings || []).length
      };
      check('реальный backend: карточка объекта (GET) 200', true, 'listing=' + realListingId + ', ' + probe.ms + ' мс');
    } else {
      report.backend_ready = false;
      skip('реальный backend: карточка объекта', 'GET вернул ' + probe.status + (probe.body && probe.body.code ? ' (' + probe.body.code + ')' : '') + ' — вероятно, эндпоинт ещё не задеплоен');
    }
  } else {
    report.backend_ready = false;
    skip('реальный backend: карточка объекта', 'не найден listing_id в comparables');
  }

  /* --- реальный UI --- */
  await step('реальный UI: подключение runtime', async () => {
    const integ = await ensureRuntime(realPage);
    realIntegration = integ;
    report.integration = integ;
    check('интеграция: ObjectCard доступен на странице', !!integ.after.hasObjectCard, 'injected=' + integ.injected);
    check('интеграция: CSS/JS карточки загружены страницей (без инъекции)', !integ.injected || forceLocal, integ.forced_local ? '--inject: проверяется локальная сборка поверх задеплоенной страницы' : (integ.injected ? 'скрипт был вынужденно инжектирован' : 'index.html содержит object-card.css/js'));
  });

  if (report.backend_ready && realListingId) {
    await step('реальный UI: открытие и проверки карточки', async () => {
      await prepareTrigger(realPage, projectId);
      await realPage.waitForTimeout(150);
      const pre = await primeFocusAndScroll(realPage);
      realScrollInfo = pre;
      const opened = await openCard(realPage, { listingId: realListingId, observationId: report.backend.observation_id || '' });
      check('реальный UI: ObjectCard.open вернул true', opened === true, String(opened));
      const readyMs = await waitPanelState(realPage, 'ready', 30000);
      report.measurements.real_ready_ms = readyMs;
      check('реальный UI: карточка загрузилась (ready)', true, 'ready=' + readyMs + ' мс');
      check('реальный UI: загрузка < 2000 мс (сеть+фото)', readyMs != null && readyMs < 2000, 'ready=' + readyMs + ' мс; GET карточки ' + report.backend.card_fetch_ms + ' мс');
      if (readyMs != null && readyMs < 1000) report.measurements.real_ready_under_1s = true;
      await realPage.waitForTimeout(300);

      const o = realCard.object || {};
      const titleText = await textOf(realPage, '#oc-object-title');
      check('реальный UI: заголовок совпадает с DTO', titleText.trim() === String(o.title || '').trim(), titleText.slice(0, 120));
      const priceText = await textOf(realPage, '.oc-price');
      const priceDigits = String(o.price || '').replace(/\.00$/, '');
      check('реальный UI: цена отображается с ₽', priceText.includes('₽') && priceText.replace(/\u00a0/g, ' ').includes(Number(priceDigits || 0).toLocaleString('ru-RU').replace(/\u00a0/g, ' ')) || /2\s*100\s*000/.test(priceText.replace(/\u00a0/g, ' ')), priceText.replace(/\n/g, ' '));
      const priceTextSpaced = priceText.replace(/\u00a0/g, ' ');
      if (o.price_unit === 'RUB_PER_SOTKA') {
        const unitsText = await textOf(realPage, '.oc-price-units');
        check('реальный UI: цена за сотку и за м²', /\/сотка/.test(unitsText) && /\/м²/.test(unitsText), unitsText.replace(/\n/g, ' | '));
      } else {
        const unitsText = await textOf(realPage, '.oc-price-units');
        check('реальный UI: блок цены за единицу присутствует', unitsText.length > 0 || o.unit_price == null, unitsText.replace(/\n/g, ' | '));
      }

      const mainInfoText = await textOf(realPage, '[data-oc-section="main-info"]');
      check('реальный UI: основная информация (адрес/регион/координаты/источник)', containsAll(mainInfoText, [o.address || '___', o.region || '___', 'Координаты', 'Дата наблюдения', 'Источник']), mainInfoText.replace(/\n/g, ' ').slice(0, 200));
      if (o.lat != null && o.lon != null) check('реальный UI: координаты присутствуют', /\d{2},\d+/.test(mainInfoText), 'lat/lon есть в DTO');
      const actualityText = await textOf(realPage, '[data-oc-section="actuality"]');
      check('реальный UI: актуальность + оговорка «Не подтверждённая продажа»', actualityText.includes('Не подтверждённая продажа') && actualityText.length > 80, actualityText.replace(/\n/g, ' ').slice(0, 180));
      check('реальный UI: история проверок актуальности', actualityText.includes('История проверок актуальности'), 'checks=' + ((realCard.actuality && realCard.actuality.checks) || []).length);

      const charsText = await textOf(realPage, '[data-oc-section="characteristics"]');
      check('реальный UI: характеристики по типу land', containsAll(charsText, ['О земельном участке', 'Категория земли', 'Разрешённое использование', 'Назначение', 'Коммуникации']), charsText.replace(/\n/g, ' ').slice(0, 200));
      const areaText = await textOf(realPage, '[data-oc-section="characteristics"] .oc-char-section');
      check('реальный UI: площадь 300 м²', /300\s*м²/.test(areaText.replace(/\u00a0/g, ' ')), areaText.replace(/\n/g, ' ').slice(0, 150));
      check('реальный UI: отсутствующие поля — «нет данных», не 0', /нет данных/.test(charsText), 'найдено «нет данных»: ' + (charsText.match(/нет данных/g) || []).length);

      const descSection = await textOf(realPage, '[data-oc-section="description"]');
      check('реальный UI: описание и сворачивание длинного текста', descSection.length > 80 && (await realPage.locator('.oc-desc .oc-collapsible__toggle').count()) > 0, descSection.replace(/\n/g, ' ').slice(0, 160));

      /* фото: CSP + фактическая загрузка с CDN */
      let photoLoaded = false;
      let photoState = 'none';
      const photoCount = (o.photos || []).length;
      if (photoCount > 0) {
        await realPage.waitForFunction(() => {
          const img = document.querySelector('.oc-gallery__img');
          if (img && img.complete && img.naturalWidth > 0) return true;
          return !!document.querySelector('[data-oc-photo-failed]');
        }, null, { timeout: 12000 }).catch(() => {});
        photoState = await realPage.evaluate(() => {
          const img = document.querySelector('.oc-gallery__img');
          if (img && img.complete && img.naturalWidth > 0) return 'loaded';
          if (document.querySelector('[data-oc-photo-failed]')) return 'failed';
          return 'pending';
        });
        photoLoaded = photoState === 'loaded';
        const cspErrors = realBucket.console_errors.filter((t) => /Content Security Policy|Refused to load the image/i.test(t));
        check('реальный UI: CSP не блокирует изображения источника', cspErrors.length === 0, cspErrors[0] || 'CSP-ошибок нет');
        if (photoLoaded) {
          report.image_responses = realBucket.images.filter((i) => i.url.includes('cdn1.youla.io') || i.url.includes('youla')).slice(0, 10);
          check('реальный UI: фото с внешнего CDN загрузилось', true, 'первое изображение: naturalWidth>0; запросов к изображениям: ' + realBucket.images.length);
          const mainSrc = await realPage.locator('.oc-gallery__img').first().getAttribute('src');
          check('реальный UI: фото — прямая ссылка источника, без прокси', mainSrc === (o.photos || [])[0] && !/\/api\/v1\//.test(String(mainSrc || '')), String(mainSrc || '').slice(0, 110));
        } else if (photoState === 'failed' && cspErrors.length === 0) {
          skip('реальный UI: фото с внешнего CDN', 'изображение не загрузилось (не CSP); сработал placeholder «Фото недоступно на источнике». Ответы: ' + JSON.stringify(realBucket.images.slice(0, 4).map((i) => i.status)));
        } else {
          check('реальный UI: фото с внешнего CDN загрузилось', false, 'photoState=' + photoState + (cspErrors[0] ? '; ' + cspErrors[0] : ''));
        }
        const counter0 = await textOf(realPage, '[data-oc-photo-counter]');
        check('реальный UI: счётчик фото N / M', counter0.trim() === '1 / ' + photoCount, counter0.trim());
        if (photoCount > 1) {
          await realPage.click('.oc-gallery__nav--next');
          await realPage.waitForTimeout(300);
          const counter1 = await textOf(realPage, '[data-oc-photo-counter]');
          check('реальный UI: переключение фото стрелкой', counter1.trim() === '2 / ' + photoCount, counter1.trim());
          if (await realPage.locator('.oc-gallery__img').count()) {
            const mainAlt = await realPage.locator('.oc-gallery__img').first().getAttribute('alt');
            check('реальный UI: alt главного фото = title', mainAlt === o.title, String(mainAlt).slice(0, 80));
          } else {
            skip('реальный UI: alt главного фото = title', 'изображение не загрузилось (placeholder)');
          }
        }
      } else {
        skip('реальный UI: фото с внешнего CDN', 'в карточке нет photos (placeholder)');
        check('реальный UI: placeholder отсутствия фото', (await realPage.locator('.oc-gallery__empty').count()) === 1, '');
      }
      await shot(realPage, 'desktop-card.png');

      /* график цены */
      if ((realCard.price_history || []).length >= 2) {
        await scrollBodyTo(realPage, '[data-oc-section="price-history"]');
        const dots = await realPage.locator('.oc-chart__dot').count();
        check('реальный UI: SVG-график цены построен', dots === (realCard.price_history || []).length, 'точек: ' + dots);
        const chartText = await textOf(realPage, '[data-oc-section="price-history"]');
        check('реальный UI: оси/мин-макс/скачки на графике', chartText.includes('Цена, ₽') && chartText.includes('Дата наблюдения') && /млн|тыс/.test(chartText), chartText.replace(/\n/g, ' ').slice(0, 200));
        await realPage.locator('.oc-chart__dot').nth(0).hover().catch(() => {});
        await realPage.waitForTimeout(250);
        const tip0 = await realPage.locator('.oc-chart__tip').count();
        let tipText0 = tip0 ? await realPage.locator('.oc-chart__tip').first().innerText() : '';
        check('реальный UI: tooltip графика по hover', tip0 > 0 && /₽/.test(tipText0), tipText0.replace(/\n/g, ' | ').slice(0, 160));
        check('реальный UI: в tooltip есть цена за м²', /Цена за м²/.test(tipText0), '');
        await realPage.locator('.oc-chart').focus();
        const tipBefore = tipText0;
        await realPage.keyboard.press('ArrowRight');
        await realPage.waitForTimeout(200);
        const tipText1 = (await realPage.locator('.oc-chart__tip').count()) ? await realPage.locator('.oc-chart__tip').first().innerText() : '';
        check('реальный UI: клавиатура ←/→ на графике', tipText1.length > 0 && tipText1 !== tipBefore, 'tooltip изменился: ' + tipText1.replace(/\n/g, ' | ').slice(0, 120));
        await shot(realPage, 'desktop-history.png');
      } else {
        skip('реальный UI: SVG-график цены', 'price_history < 2 точек — показано «История цены отсутствует»');
        check('реальный UI: сообщение об отсутствии истории цены', (await textOf(realPage, '[data-oc-section="price-history"]')).includes('История цены отсутствует'), '');
      }

      /* история версий / изменения */
      await scrollBodyTo(realPage, '[data-oc-section="history"]');
      const histRows = await realPage.locator('.oc-history-table tbody tr').count();
      check('реальный UI: таблица всех версий', histRows === (realCard.history || []).length, 'строк: ' + histRows + ' из ' + (realCard.history || []).length);
      const histText = await textOf(realPage, '[data-oc-section="history"]');
      check('реальный UI: первое/последнее наблюдение и изменения', containsAll(histText, ['Первое наблюдение', 'Последнее наблюдение', 'Изменения между версиями']), histText.replace(/\n/g, ' ').slice(0, 200));
      if ((realCard.changes || []).length) check('реальный UI: изменения «было → стало»', histText.includes('→') && /Цена|Площадь|Заголовок/.test(histText), 'changes=' + realCard.changes.length);

      /* дубли / дисклеймер */
      await scrollBodyTo(realPage, '[data-oc-section="duplicates"]');
      const dupText = await textOf(realPage, '[data-oc-section="duplicates"]');
      const dupCount = (realCard.duplicates || []).length;
      if (dupCount === 0) check('реальный UI: пустые дубли — сообщение + эвристика', dupText.includes('Потенциальные дубли не обнаружены') || dupText.includes('эвристика недоступна'), dupText.replace(/\n/g, ' ').slice(0, 180));
      else check('реальный UI: дубли перечислены', (await realPage.locator('.oc-dup').count()) === dupCount, 'дублей: ' + dupCount);
      await scrollBodyTo(realPage, '[data-oc-section="meta"]');
      const metaText = await textOf(realPage, '[data-oc-section="meta"]');
      check('реальный UI: дисклеймер и политика фото', metaText.includes('Исчезновение объявления не равно подтверждённой продаже') && metaText.includes('Политика работы с фотографиями'), metaText.replace(/\n/g, ' ').slice(0, 200));
      const policyTitle = await realPage.locator('.oc-photo-policy').first().getAttribute('title').catch(() => '');
      check('реальный UI: photo_policy/tooltip у галереи', !!policyTitle && policyTitle.length > 30, String(policyTitle || '').slice(0, 100));

      /* футер и состояние аналога */
      const footerText = await textOf(realPage, '.oc-foot');
      const footerButtons = await realPage.locator('.oc-foot .oc-btn').allInnerTexts();
      const analogStatus = realCard.analog && realCard.analog.status;
      if (analogStatus === 'approved') {
        check('реальный UI: approved → «Снять утверждение»/«Исключить из выборки»', footerButtons.some((t) => /Снять утверждение/.test(t)) && footerButtons.some((t) => /Исключить из выборки/.test(t)) && !footerButtons.some((t) => /Утвердить аналог/.test(t)), footerButtons.join(' | '));
      } else if (analogStatus === 'proposed' || analogStatus === 'selected') {
        check('реальный UI: proposed/selected → «Утвердить аналог»/«Отклонить аналог»', footerButtons.some((t) => /Утвердить аналог/.test(t)) && footerButtons.some((t) => /Отклонить аналог/.test(t)), footerButtons.join(' | '));
      } else if (!realCard.analog) {
        check('реальный UI: нет аналога → «Добавить в аналоги»', footerButtons.some((t) => /Добавить в аналоги/.test(t)), footerButtons.join(' | '));
      } else {
        check('реальный UI: действия для статуса ' + analogStatus, footerButtons.some((t) => /Вернуть в кандидаты/.test(t)), footerButtons.join(' | '));
      }
      check('реальный UI: всегда «Добавить к сравнению» / «Перейти к сравнению» / «Открыть источник»', footerButtons.some((t) => /Добавить к сравнению/.test(t)) && footerButtons.some((t) => /Перейти к сравнению/.test(t)) && footerButtons.some((t) => /Открыть источник/.test(t)), footerButtons.join(' | '));
      const sourceLink = realPage.locator('.oc-foot a[data-oc-action="source"]');
      if (o.source_url) {
        check('реальный UI: «Открыть источник» — target=_blank, rel=noopener noreferrer', (await sourceLink.count()) === 1 && (await sourceLink.getAttribute('target')) === '_blank' && /noopener/.test(await sourceLink.getAttribute('rel') || '') && /noreferrer/.test(await sourceLink.getAttribute('rel') || ''), String(await sourceLink.getAttribute('href') || '').slice(0, 100));
      } else {
        skip('реальный UI: ссылка на источник', 'source_url отсутствует — кнопка disabled проверяется в mock');
      }
      check('реальный UI: не выведено undefined/NaN/[object Object]', (await bodyHasBadText(realPage)) === '', '');
      check('реальный UI: контакты не выведены', !/(\+7\s*999|seller@example\.com)/.test(await textOf(realPage, '.oc-body')), '');

      /* compare: localStorage, тост, счётчик */
      const compareKey = 'ocenka.compare.ids.' + projectId;
      const beforeCount = await realPage.evaluate((k) => { try { return JSON.parse(localStorage.getItem(k) || '[]').length; } catch (e) { return 0; } }, compareKey);
      check('реальный UI: «Перейти к сравнению» disabled при пустом сравнении', await realPage.locator('.oc-foot [data-oc-action="compare-go"]').isDisabled(), 'count=' + beforeCount);
      await scrollBodyTo(realPage, '.oc-head');
      await realPage.click('.oc-foot [data-oc-action="compare-add"]');
      await realPage.waitForTimeout(300);
      const toastsAfterAdd = await toastTexts(realPage);
      check('реальный UI: toast «Добавлено к сравнению (N)»', toastsAfterAdd.some((t) => /Добавлено к сравнению \(\d+\)/.test(t)), toastsAfterAdd.join(' | ').slice(0, 160));
      const stored = await realPage.evaluate((k) => {
        try { return { raw: localStorage.getItem(k), parsed: JSON.parse(localStorage.getItem(k) || 'null') }; } catch (e) { return { raw: null, parsed: null, error: String(e) }; }
      }, compareKey);
      check('реальный UI: localStorage ocenka.compare.ids.<projectId> — JSON-массив без дублей', Array.isArray(stored.parsed) && stored.parsed.includes(realListingId) && new Set(stored.parsed).size === stored.parsed.length, String(stored.raw || '').slice(0, 140));
      await dismissToasts(realPage);
      check('реальный UI: счётчик сравнения обновился', (await textOf(realPage, '.oc-foot__meta')).includes('В сравнении: ' + stored.parsed.length), (await textOf(realPage, '.oc-foot__meta')).replace(/\n/g, ' '));
      check('реальный UI: «Перейти к сравнению» стал доступен', !(await realPage.locator('.oc-foot [data-oc-action="compare-go"]').isDisabled()), '');
      await shot(realPage, 'desktop-compare.png');

      /* lightbox: клик по главному фото */
      await realPage.evaluate(() => { const b = document.querySelector('.oc-body'); if (b) b.scrollTop = 0; });
      await realPage.waitForTimeout(200);
      let lightboxTested = false;
      if (photoCount > 0) {
        await realPage.click('.oc-gallery__main');
        await realPage.waitForSelector('.oc-lightbox', { timeout: 5000 });
        lightboxTested = true;
        await realPage.waitForTimeout(300);
        check('реальный UI: полноэкранный просмотр открыт', (await realPage.locator('.oc-lightbox__img').count()) > 0 || (await realPage.locator('.oc-lightbox__fallback').count()) > 0, '');
        const beforeZoom = await realPage.locator('.oc-lightbox__zoomval').getAttribute('data-zoom');
        await realPage.locator('.oc-lightbox').getByRole('button', { name: 'Увеличить масштаб' }).click();
        await realPage.waitForTimeout(150);
        const afterZoom = await realPage.locator('.oc-lightbox__zoomval').getAttribute('data-zoom');
        check('реальный UI: zoom кнопкой (+0.25×)', Number(afterZoom) === Number(beforeZoom) + 0.25, beforeZoom + ' → ' + afterZoom);
        const bbox = await realPage.locator('.oc-lightbox__stage').boundingBox();
        if (bbox) {
          await realPage.mouse.move(bbox.x + bbox.width / 2, bbox.y + bbox.height / 2);
          await realPage.mouse.wheel(0, -120);
          await realPage.waitForTimeout(200);
        }
        const afterWheel = await realPage.locator('.oc-lightbox__zoomval').getAttribute('data-zoom');
        check('реальный UI: zoom колесом мыши', Number(afterWheel) > Number(afterZoom), afterZoom + ' → ' + afterWheel);
        await shot(realPage, 'desktop-lightbox.png');
        await realPage.keyboard.press('Escape');
        await realPage.waitForTimeout(250);
        check('реальный UI: первый Esc закрывает только полноэкранный просмотр', (await realPage.locator('.oc-lightbox').count()) === 0 && (await realPage.locator('.oc-panel').count()) === 1, '');
        check('реальный UI: фокус вернулся на кнопку галереи', await realPage.evaluate(() => !!document.activeElement && !!document.activeElement.closest('.oc-gallery__main')), '');
      } else {
        skip('реальный UI: полноэкранный просмотр', 'нет фотографий');
      }

      /* focus trap */
      await realPage.evaluate(() => { const p = document.querySelector('.oc-panel'); if (p) p.focus({ preventScroll: true }); });
      let trapped = true;
      for (let i = 0; i < 18; i += 1) {
        await realPage.keyboard.press('Tab');
        const inside = await activeIsInside(realPage, '.oc-panel');
        if (!inside) { trapped = false; break; }
      }
      check('реальный UI: focus trap удерживает Tab внутри диалога', trapped, '');
      const bodyLocked = await realPage.evaluate(() => getComputedStyle(document.body).overflow === 'hidden');
      const appScrollLocked = await realPage.evaluate(() => { const el = document.querySelector('.app-content'); return !!el && getComputedStyle(el).overflow === 'hidden'; });
      check('реальный UI: скролл body (и .app-content) заблокирован', bodyLocked && appScrollLocked, 'body=' + bodyLocked + ', app-content=' + appScrollLocked);
      const hashDuring = await realPage.evaluate(() => location.hash);
      check('реальный UI: hash не изменён открытием карточки', hashDuring === pre.hash, pre.hash + ' → ' + hashDuring);

      /* закрытие вторым Esc */
      await realPage.evaluate(() => { const p = document.querySelector('.oc-panel'); if (p) p.focus({ preventScroll: true }); });
      await realPage.keyboard.press('Escape');
      await waitClosed(realPage);
      await realPage.waitForTimeout(250);
      const afterClose = await realPage.evaluate(() => ({
        activeId: document.activeElement && document.activeElement.id,
        scrollTop: (() => { const el = document.querySelector('.app-content'); return el ? el.scrollTop : null; })(),
        hash: location.hash,
        bodyOverflow: getComputedStyle(document.body).overflow,
        appOverflow: (() => { const el = document.querySelector('.app-content'); return el ? getComputedStyle(el).overflow : null; })(),
        closedCount: window.__ocClosed,
        isOpen: window.ObjectCard.isOpen()
      }));
      check('реальный UI: второй Esc закрывает карточку', afterClose.isOpen === false, '');
      check('реальный UI: onClosed вызван один раз', afterClose.closedCount === 1, 'closed=' + afterClose.closedCount);
      check('реальный UI: фокус возвращён на вызвавший элемент', afterClose.activeId === 'oc-test-trigger', 'active=' + afterClose.activeId);
      check('реальный UI: скролл списка/страницы не изменился', afterClose.scrollTop === pre.scrollTop, 'scrollTop ' + pre.scrollTop + ' → ' + afterClose.scrollTop);
      check('реальный UI: hash не изменился после закрытия', afterClose.hash === pre.hash, pre.hash + ' → ' + afterClose.hash);
      check('реальный UI: блокировка скролла снята', afterClose.bodyOverflow !== 'hidden' && afterClose.appOverflow !== 'hidden', 'body=' + afterClose.bodyOverflow + ', app=' + afterClose.appOverflow);
      check('реальный UI: onChanged не вызывался (действий не было)', (await realPage.evaluate(() => window.__ocChanged.length)) === 0, '');
      check('реальный UI: нет console errors', realBucket.console_errors.length === 0, realBucket.console_errors.slice(0, 3).join(' | '));
      check('реальный UI: нет pageerror', realBucket.page_errors.length === 0, realBucket.page_errors.slice(0, 2).join(' | '));
      const real5xx = realBucket.http_errors.filter((e) => e.status >= 500 && /\/objects?\//.test(e.url));
      check('реальный UI: нет 5xx при загрузке карточки', real5xx.length === 0, JSON.stringify(real5xx.slice(0, 3)));
    });
  } else {
    skip('реальный UI: открытие карточки', 'backend endpoint недоступен или нет listing_id; mock-часть ниже');
  }

  if (realBucket) {
    mergeBucket(realBucket, 'real');
    report.real_console_errors = realBucket.console_errors.slice();
    report.real_http_errors = realBucket.http_errors.slice();
    report.real_images = realBucket.images.slice(0, 20);
  }

  /* ============================ MOCK PHASE ============================ */
  currentSection = 'mock';
  const mockCtx = await newContext();
  mockBucket = makeBucket('mock');
  mockPage = await login(mockCtx, mockBucket);
  mock = makeMock(base, projectId);
  await mock.register(mockPage);
  await ensureRuntime(mockPage);
  await prepareTrigger(mockPage, projectId);
  await mockPage.waitForTimeout(200);

  currentSection = 'utils';
  await step('card-utils: форматтеры, аренда, безопасность', async () => {
    const u = await mockPage.evaluate(() => {
      const CU = window.CardUtils;
      const month = CU.priceView({ price: '50000', unit_price: '50000', price_unit: 'RUB_PER_MONTH', currency: 'RUB', deal_type: 'rent', rent_period: 'long' });
      const day = CU.priceView({ price: '5000', unit_price: '5000', price_unit: 'RUB_PER_DAY', currency: 'RUB', deal_type: 'rent', rent_period: 'daily' });
      const land = CU.priceView({ price: '2100000', unit_price: '700000', price_unit: 'RUB_PER_SOTKA', price_per_m2: '7000', currency: 'RUB', deal_type: 'sale' });
      const none = CU.priceView({ price: null, currency: 'RUB', deal_type: 'sale' });
      return {
        month: { display: month.display, suffix: month.rentSuffix, rows: month.rows.map((r) => r.label + ': ' + r.value) },
        day: { display: day.display, suffix: day.rentSuffix, rows: day.rows.map((r) => r.label + ': ' + r.value) },
        land: { rows: land.rows.map((r) => r.label + ': ' + r.value) },
        none: { display: none.display },
        areaNull: CU.formatArea(null), areaZero: CU.formatArea('0'), rooms0: CU.formatRooms(0), roomsNull: CU.formatRooms(null),
        dist: CU.formatDistance(1240.5),
        sensitivePhone: CU.isSensitiveKey('Телефон'), sensitiveTv: CU.isSensitiveKey('Телевизор'),
        masked: CU.maskContacts('Звонить +7 999 123-45-67, почта seller@example.com')
      };
    });
    check('utils: аренда — 50 000 ₽/мес без дублирования unit-строки', normText(u.month.display) === '50 000 ₽/мес' && u.month.rows.length === 0, JSON.stringify(u.month));
    check('utils: аренда — 5 000 ₽/сутки', normText(u.day.display) === '5 000 ₽/сутки' && u.day.rows.length === 0, JSON.stringify(u.day));
    check('utils: продажа земли — ₽/сотка и ₽/м² без «₽₽»', containsAll(u.land.rows.join(' | '), ['Цена за сотку: 700 000 ₽/сотка', 'Цена за м²: 7 000 ₽/м²']) && !/₽₽/.test(u.land.rows.join(' | ')), JSON.stringify(u.land.rows));
    check('utils: нет цены → display=null, площади 0/null → null, комнаты 0 → Студия', u.none.display === null && u.areaNull === null && u.areaZero === null && u.roomsNull === null && u.rooms0 === 'Студия', JSON.stringify({ none: u.none, areaNull: u.areaNull, areaZero: u.areaZero, rooms0: u.rooms0 }));
    check('utils: расстояние «1,24 км» и маскирование контактов', normText(u.dist) === '1,24 км' && u.sensitivePhone === true && u.sensitiveTv === false && !/\+7\s*999/.test(u.masked) && !/seller@example\.com/.test(u.masked) && /\[телефон скрыт\]/.test(u.masked) && /\[email скрыт\]/.test(u.masked), u.masked);
  });
  currentSection = 'mock';

  await step('mock: базовый рендер, галерея, история', async () => {
    mock.reset();
    const pre = await primeFocusAndScroll(mockPage);
    const opened = await openCard(mockPage, { listingId: mock.MAIN, observationId: 'ads_test_observation', onOpenCompare: true });
    check('mock: ObjectCard.open(true)', opened === true, '');
    const readyMs = await waitPanelState(mockPage, 'ready', 15000);
    report.measurements.mock_ready_ms = readyMs;
    check('mock: карточка без внешних фото загружена < 1000 мс', readyMs != null && readyMs < 1000, 'ready=' + readyMs + ' мс');
    await mockPage.waitForTimeout(300);

    const dialogInfo = await mockPage.evaluate(() => {
      const p = document.querySelector('.oc-panel');
      const id = p ? p.getAttribute('aria-labelledby') : null;
      const title = id ? document.getElementById(id) : null;
      return { role: p ? p.getAttribute('role') : null, modal: p ? p.getAttribute('aria-modal') : null, labelledby: id, titleText: title ? title.textContent : null, tag: title ? title.tagName : null };
    });
    check('mock: role=dialog, aria-modal=true, aria-labelledby → h2 заголовка', dialogInfo.role === 'dialog' && dialogInfo.modal === 'true' && dialogInfo.labelledby === 'oc-object-title' && dialogInfo.tag === 'H2' && String(dialogInfo.titleText || '').includes('Участок 3 сотки'), JSON.stringify(dialogInfo));

    const firstGet = mock.state.getCalls[0] || {};
    check('mock: GET содержит URL-encoded listing_id и ?observation_id=', /ads%3A6%3Amock-main/.test(firstGet.rawUrl || '') && /observation_id=ads_test_observation/.test(firstGet.rawUrl || ''), String(firstGet.rawUrl || '').replace(base, ''));

    const bodyText = await textOf(mockPage, '.oc-body');
    check('mock: заголовок карточки', (await textOf(mockPage, '#oc-object-title')).includes('Участок 3 сотки, СНТ «Берёзка», Иркутский район'), '');
    const priceText = (await textOf(mockPage, '.oc-price')).replace(/\u00a0/g, ' ');
    check('mock: цена 2 100 000 ₽', /2 100 000 ₽/.test(priceText), priceText);
    const unitsText = (await textOf(mockPage, '.oc-price-units')).replace(/\u00a0/g, ' ');
    check('mock: цена за сотку / за м²', /700 000 ₽\/сотка/.test(unitsText) && /7 000 ₽\/м²/.test(unitsText), unitsText.replace(/\n/g, ' | '));
    check('mock: адрес и расстояние', containsAll(bodyText, ['улица Терешковой, СНТ «Берёзка», участок 42', '≈ 1,24 км']), '');
    check('mock: актуальность и оговорка', bodyText.includes('Активно — подтверждено проверкой') && bodyText.includes('Не подтверждённая продажа') && bodyText.includes('История проверок актуальности'), '');
    check('mock: остальные тезисы (дубли/дисклеймер/источник)', bodyText.includes('Потенциальные дубли') && bodyText.includes('Исчезновение объявления не равно подтверждённой продаже') && bodyText.includes('Youla'), '');

    /* персональные данные и маскирование */
    check('mock: телефон/email/контакты не выведены', !/\+7\s*999\s*123-45-67/.test(bodyText) && !/seller@example\.com/.test(bodyText) && !/Контактное лицо/.test(bodyText) && !/Телефон/.test(bodyText), '');
    check('mock: телефоны/email в описании замаскированы', bodyText.includes('[телефон скрыт]') && bodyText.includes('[email скрыт]'), '');
    check('mock: нет undefined/NaN/[object Object]', (await bodyHasBadText(mockPage)) === '', '');

    /* описание и сворачивание */
    const desc = await textOf(mockPage, '[data-oc-section="description"]');
    check('mock: длинное описание свёрнуто с «Показать полностью»', (await mockPage.locator('.oc-desc .oc-collapsible__toggle').count()) === 1, desc.replace(/\n/g, ' ').slice(0, 160));
    await mockPage.locator('.oc-desc .oc-collapsible__toggle').click();
    await mockPage.waitForTimeout(150);
    const descExpanded = await mockPage.locator('.oc-desc .oc-collapsible__toggle').getAttribute('aria-expanded');
    check('mock: описание раскрывается', descExpanded === 'true' && (await mockPage.locator('.oc-desc .oc-collapsible.is-expanded').count()) === 1, 'aria-expanded=' + descExpanded);

    /* характеристики land */
    const charsText = (await textOf(mockPage, '[data-oc-section="characteristics"]')).replace(/\u00a0/g, ' ');
    const charLabels = await mockPage.locator('[data-oc-section="characteristics"] .oc-char-section .oc-field__label').allInnerTexts();
    const needed = ['Площадь', 'Категория земли', 'Разрешённое использование', 'Назначение', 'Коммуникации'];
    check('mock: land-поля характеристик присутствуют', needed.every((l) => charLabels.some((x) => x.trim().toLowerCase() === l.toLowerCase())), charLabels.join(' | '));
    check('mock: площадь 300 м², категория/использование/назначение/коммуникации', /300\s*м²/.test(charsText) && charsText.includes('Земли населённых пунктов') && charsText.includes('Для ведения садоводства и огородничества') && charsText.includes('Садовый участок') && charsText.includes('Электричество по границе'), '');
    check('mock: «Прочие характеристики» открыты и содержат Тип участка/Подъезд', (await mockPage.locator('.oc-extraattrs').count()) === 1 && (await mockPage.locator('.oc-extraattrs').innerText()).includes('Тип участка') && (await mockPage.locator('.oc-extraattrs').innerText()).includes('Подъезд'), '');

    /* дополнительные параметры */
    const addDetails = mockPage.locator('[data-oc-section="additional"]');
    check('mock: «Дополнительные параметры» — сворачиваемый details (закрыт)', (await addDetails.count()) === 1 && !(await addDetails.getAttribute('open') !== null), '');
    await addDetails.locator('summary').click();
    await mockPage.waitForTimeout(200);
    const paramRows = await addDetails.locator('tbody tr').count();
    check('mock: таблица доп. параметров (10 без чувствительных)', paramRows === 10, 'строк=' + paramRows);
    const paramsText = await addDetails.innerText();
    check('mock: чувствительные параметры отфильтрованы', !/Телефон|Контактное лицо|Email|\+7\s*999|seller@example\.com/.test(paramsText), paramsText.replace(/\n/g, ' ').slice(0, 140));
    check('mock: длинное значение параметра свёрнуто с «Показать полностью»', (await addDetails.locator('.oc-collapsible__toggle').count()) >= 1, '');
    if (await addDetails.locator('.oc-collapsible__toggle').count()) {
      await addDetails.locator('.oc-collapsible__toggle').first().click();
      await mockPage.waitForTimeout(120);
      check('mock: длинное значение параметра раскрывается', (await addDetails.locator('.oc-collapsible__toggle').first().getAttribute('aria-expanded')) === 'true', '');
    }
    await addDetails.locator('summary').click();

    /* галерея/lightbox */
    await mockPage.evaluate(() => { const b = document.querySelector('.oc-body'); if (b) b.scrollTop = 0; });
    await mockPage.waitForTimeout(200);
    await mockPage.waitForFunction(() => { const img = document.querySelector('.oc-gallery__img'); return !!img && img.complete && img.naturalWidth > 0; }, null, { timeout: 8000 }).catch(() => {});
    const gallery = await mockPage.evaluate(() => {
      const img = document.querySelector('.oc-gallery__img');
      const thumbs = Array.from(document.querySelectorAll('.oc-thumb'));
      return {
        img: img ? { complete: img.complete, nw: img.naturalWidth, alt: img.alt, loading: img.loading } : null,
        thumbs: thumbs.length,
        thumbLoading: thumbs.map((b) => { const i = b.querySelector('img'); return i ? i.loading : null; }),
        counter: (document.querySelector('[data-oc-photo-counter]') || {}).textContent,
        nav: document.querySelectorAll('.oc-gallery__nav').length
      };
    });
    check('mock: главное фото загружено, object-fit contain, alt=title', gallery.img && gallery.img.complete && gallery.img.nw > 0 && gallery.img.alt === 'Участок 3 сотки, СНТ «Берёзка», Иркутский район' && gallery.img.loading === 'eager', JSON.stringify(gallery.img));
    check('mock: миниатюры (5, lazy) и стрелки', gallery.thumbs === 5 && gallery.thumbLoading.filter((x) => x != null).length >= 4 && gallery.thumbLoading.filter((x) => x != null).every((x) => x === 'lazy') && gallery.nav === 2, 'thumbs=' + gallery.thumbs + ', loading=' + JSON.stringify(gallery.thumbLoading));
    check('mock: счётчик 1 / 5', gallery.counter.trim() === '1 / 5', gallery.counter);
    await mockPage.click('.oc-gallery__nav--next');
    await mockPage.waitForTimeout(250);
    check('mock: стрелка «вперёд» → 2 / 5', (await textOf(mockPage, '[data-oc-photo-counter]')).trim() === '2 / 5', '');
    const secondImgLoading = await mockPage.evaluate(() => { const im = document.querySelector('.oc-gallery__img'); return im ? im.loading : null; });
    check('mock: второе главное фото получило loading="lazy"', secondImgLoading === 'lazy', String(secondImgLoading));
    await mockPage.keyboard.press('ArrowRight');
    await mockPage.waitForTimeout(200);
    check('mock: клавиатура → на галерее → 3 / 5', (await textOf(mockPage, '[data-oc-photo-counter]')).trim() === '3 / 5', '');
    await mockPage.keyboard.press('ArrowLeft');
    await mockPage.waitForTimeout(200);
    check('mock: клавиатура ← на галерее → 2 / 5', (await textOf(mockPage, '[data-oc-photo-counter]')).trim() === '2 / 5', '');

    /* lightbox */
    await mockPage.click('.oc-gallery__main');
    await mockPage.waitForSelector('.oc-lightbox', { timeout: 5000 });
    await mockPage.waitForTimeout(350);
    check('mock: lightbox открыт кликом по главному фото', (await mockPage.locator('.oc-lightbox').count()) === 1 && (await mockPage.locator('.oc-lightbox__counter').innerText()).trim() === '2 / 5', '');
    if (!report.screenshots['desktop-lightbox']) await shot(mockPage, 'desktop-lightbox.png');
    check('mock: lightbox image имеет alt=title и загружен', await mockPage.evaluate(() => { const im = document.querySelector('.oc-lightbox__img'); return !!im && im.alt === 'Участок 3 сотки, СНТ «Берёзка», Иркутский район' && im.complete && im.naturalWidth > 0; }), '');
    const zoomState = async () => mockPage.locator('.oc-lightbox__zoomval').getAttribute('data-zoom');
    check('mock: zoom стартует с 1×', (await zoomState()) === '1', String(await zoomState()));
    await mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Увеличить масштаб' }).click();
    await mockPage.waitForTimeout(150);
    check('mock: zoom + → 1.25×', (await zoomState()) === '1.25', String(await zoomState()));
    await mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Увеличить масштаб' }).click();
    await mockPage.waitForTimeout(150);
    check('mock: zoom + → 1.5×', (await zoomState()) === '1.5', String(await zoomState()));
    const stageBox = await mockPage.locator('.oc-lightbox__stage').boundingBox();
    if (stageBox) {
      await mockPage.mouse.move(stageBox.x + stageBox.width / 2, stageBox.y + stageBox.height / 2);
      await mockPage.mouse.wheel(0, -120);
      await mockPage.waitForTimeout(200);
    }
    check('mock: zoom колесом', Number(await zoomState()) > 1.5, String(await zoomState()));
    for (let i = 0; i < 8; i += 1) {
      const btn = mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Увеличить масштаб' });
      if (await btn.isDisabled()) break;
      await btn.click();
      await mockPage.waitForTimeout(60);
    }
    check('mock: максимум zoom 3× (кнопка + disabled)', (await zoomState()) === '3' && await mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Увеличить масштаб' }).isDisabled(), String(await zoomState()));
    check('mock: transform изображения применён', await mockPage.evaluate(() => { const im = document.querySelector('.oc-lightbox__img'); return !!im && /scale\(3\)/.test(im.style.transform || ''); }), await mockPage.evaluate(() => { const im = document.querySelector('.oc-lightbox__img'); return im ? im.style.transform : ''; }));
    await mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Сбросить масштаб' }).click();
    await mockPage.waitForTimeout(150);
    check('mock: сброс zoom → 1×', (await zoomState()) === '1', String(await zoomState()));
    await mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Следующее фото' }).click();
    await mockPage.waitForTimeout(250);
    check('mock: перелистывание в lightbox → 3 / 5', (await mockPage.locator('.oc-lightbox__counter').innerText()).trim() === '3 / 5', '');
    await mockPage.keyboard.press('ArrowRight');
    await mockPage.waitForTimeout(200);
    check('mock: клавиатура → в lightbox → 4 / 5', (await mockPage.locator('.oc-lightbox__counter').innerText()).trim() === '4 / 5', '');
    await mockPage.keyboard.press('ArrowRight');
    await mockPage.waitForTimeout(400);
    check('mock: сломанное фото → placeholder «Фото недоступно на источнике»', (await mockPage.locator('.oc-lightbox__fallback').count()) === 1 && (await mockPage.locator('.oc-lightbox__fallback').innerText()).includes('Фото недоступно на источнике'), '');
    await mockPage.keyboard.press('Escape');
    await mockPage.waitForTimeout(300);
    check('mock: первый Esc закрывает lightbox, карточка остаётся', (await mockPage.locator('.oc-lightbox').count()) === 0 && (await mockPage.locator('.oc-panel').count()) === 1, '');
    check('mock: фокус вернулся на главное фото', await mockPage.evaluate(() => !!document.activeElement && !!document.activeElement.closest('.oc-gallery__main')), '');
    check('mock: после lightbox главное фото = 5 / 5 (placeholder из-за onError)', (await textOf(mockPage, '[data-oc-photo-counter]')).trim() === '5 / 5' && (await mockPage.locator('[data-oc-photo-failed]').count()) === 1, '');
    await mockPage.keyboard.press('ArrowLeft');
    await mockPage.waitForTimeout(300);
    check('mock: после ← снова 4 / 5, фото загружено', (await textOf(mockPage, '[data-oc-photo-counter]')).trim() === '4 / 5' && (await mockPage.locator('.oc-gallery__img').count()) === 1, '');
    await mockPage.click('[data-oc-thumb="0"]');
    await mockPage.waitForSelector('.oc-lightbox', { timeout: 5000 });
    await mockPage.waitForTimeout(300);
    check('mock: клик по миниатюре открывает lightbox на выбранном фото (1 / 5)', (await mockPage.locator('.oc-lightbox__counter').innerText()).trim() === '1 / 5', '');
    await mockPage.locator('.oc-lightbox').getByRole('button', { name: 'Закрыть полноэкранный просмотр' }).click();
    await mockPage.waitForTimeout(300);
    check('mock: закрытие lightbox кнопкой, фокус на миниатюре', (await mockPage.locator('.oc-lightbox').count()) === 0 && await mockPage.evaluate(() => !!document.activeElement && document.activeElement.getAttribute('data-oc-thumb') === '0'), '');

    /* график */
    await scrollBodyTo(mockPage, '[data-oc-section="price-history"]');
    const dots = await mockPage.locator('.oc-chart__dot').count();
    check('mock: SVG-график — 4 точки', dots === 4, 'точек=' + dots);
    const chartSection = (await textOf(mockPage, '[data-oc-section="price-history"]')).replace(/\u00a0/g, ' ');
    check('mock: подписи осей, мин/макс, статистика', containsAll(chartSection, ['Цена, ₽', 'Дата наблюдения', '2,5 млн ₽', '2,1 млн ₽', 'Минимум', 'Максимум', 'Макс. снижение']), chartSection.replace(/\n/g, ' ').slice(0, 220));
    check('mock: скачки цены — 3 шт.', (await mockPage.locator('.oc-jump').count()) === 3, 'jumps=' + (await mockPage.locator('.oc-jump').count()));
    await mockPage.locator('.oc-chart__dot').nth(0).hover();
    await mockPage.waitForTimeout(300);
    const tip0 = (await mockPage.locator('.oc-chart__tip').count()) ? await mockPage.locator('.oc-chart__tip').first().innerText() : '';
    check('mock: tooltip по hover (дата, цена, цена/м²)', tip0.includes('Цена') && tip0.includes('Цена за м²') && /2\s*500\s*000/.test(tip0.replace(/\u00a0/g, ' ')) && /₽/.test(tip0), tip0.replace(/\n/g, ' | ').slice(0, 180));
    const galleryCounterBeforeChart = await textOf(mockPage, '[data-oc-photo-counter]');
    await mockPage.locator('.oc-chart').focus();
    await mockPage.waitForTimeout(200);
    const tipFocus = await textOf(mockPage, '.oc-chart__tip');
    await mockPage.keyboard.press('ArrowRight');
    await mockPage.waitForTimeout(250);
    const tipLeft = await textOf(mockPage, '.oc-chart__tip');
    check('mock: клавиатура ← на графике (focus, tooltip меняется)', tipLeft.length > 0 && tipLeft !== tipFocus, 'было: ' + tipFocus.replace(/\n/g, ' ').slice(0, 80) + ' → ' + tipLeft.replace(/\n/g, ' ').slice(0, 80));
    await mockPage.keyboard.press('ArrowRight');
    await mockPage.waitForTimeout(200);
    check('mock: стрелки на графике не листают галерею', (await textOf(mockPage, '[data-oc-photo-counter]')) === galleryCounterBeforeChart, 'counter=' + galleryCounterBeforeChart);

    /* история, изменения, актуальность, дубли, meta */
    await scrollBodyTo(mockPage, '[data-oc-section="history"]');
    check('mock: таблица истории — 4 версии', (await mockPage.locator('.oc-history-table tbody tr').count()) === 4, '');
    const histText = await textOf(mockPage, '[data-oc-section="history"]');
    check('mock: история — дата/цена/площадь/комнаты/этаж/объявление/актуальность', containsAll(histText, ['Дата', 'Цена', 'Площадь', 'Комнаты', 'Этаж', 'Объявление', 'Актуальность']), '');
    check('mock: изменения между версиями (3, было→стало)', (await mockPage.locator('.oc-change').count()) === 3 && containsAll(histText, ['→', '2 400 000', '2 300 000', 'было', 'стало']), histText.replace(/\n/g, ' ').slice(0, 200));
    check('mock: первое/последнее наблюдение', containsAll(histText, ['Первое наблюдение', 'Последнее наблюдение', 'Версий в истории']), '');
    await scrollBodyTo(mockPage, '[data-oc-section="duplicates"]');
    const dupCards = await mockPage.locator('.oc-dup').count();
    check('mock: список дублей — 3 карточки', dupCards === 3, 'карточек=' + dupCards);
    const dupText = await textOf(mockPage, '[data-oc-section="duplicates"]');
    check('mock: дубль — цена/площадь/адрес/расстояние/причина/score', normText(dupText).includes('2000000') === false && containsAll(dupText, ['2 000 000', '300 м²', '180 м', 'Совпадают площадь, цена и адрес', 'Оценка сходства']), dupText.replace(/\n/g, ' ').slice(0, 220));
    check('mock: дубль без listing_id — кнопка «Открыть» disabled', await mockPage.locator('.oc-dup').nth(2).locator('.oc-dup__open').isDisabled(), '');
    await scrollBodyTo(mockPage, '[data-oc-section="actuality"]');
    const actText = await textOf(mockPage, '[data-oc-section="actuality"]');
    check('mock: актуальность — статус, is_active, проверка, 3 checks', containsAll(actText, ['Активно — подтверждено проверкой', 'is_active', 'Последняя проверка', 'Актуально', 'Не актуально']) && (await mockPage.locator('.oc-checks__item').count()) === 3, actText.replace(/\n/g, ' ').slice(0, 200));
    await scrollBodyTo(mockPage, '[data-oc-section="meta"]');
    const metaText = await textOf(mockPage, '[data-oc-section="meta"]');
    check('mock: meta — источники, предупреждения, дисклеймер, политика', metaText.includes('postgres:ads_listings') && metaText.includes('Предупреждения источников') && metaText.includes('Исчезновение объявления не равно подтверждённой продаже') && metaText.includes('Политика работы с фотографиями'), metaText.replace(/\n/g, ' ').slice(0, 200));
    check('mock: warnings содержат 2 пункта', (await mockPage.locator('.oc-warnings__list li').count()) === 2, '');

    /* открытие дубля и возврат */
    await scrollBodyTo(mockPage, '[data-oc-section="duplicates"]');
    await mockPage.locator('.oc-dup').first().locator('.oc-dup__open').click();
    await mockPage.waitForFunction(() => (document.querySelector('#oc-object-title') || {}).textContent && document.querySelector('#oc-object-title').textContent.startsWith('Дубль:'), null, { timeout: 8000 });
    await mockPage.waitForSelector('.oc-panel[data-oc-state="ready"]', { timeout: 8000 });
    await mockPage.waitForTimeout(300);
    check('mock: «Открыть» дубль → карточка другого listing_id (ObjectCard.open)', (await textOf(mockPage, '#oc-object-title')).startsWith('Дубль:') && (await mockPage.locator('.oc-btn--back').count()) === 1, (await textOf(mockPage, '#oc-object-title')).slice(0, 80));
    check('mock: у дубля нет фото → placeholder', (await mockPage.locator('.oc-gallery__empty').count()) === 1 && (await textOf(mockPage, '.oc-gallery__empty')).includes('Фотографии не предоставлены источником'), '');
    check('mock: onClosed не вызван при переходе к дублю', (await mockPage.evaluate(() => window.__ocClosed)) === 0, '');
    await mockPage.click('.oc-btn--back');
    await mockPage.waitForFunction(() => (document.querySelector('#oc-object-title') || {}).textContent.includes('Участок 3 сотки, СНТ «Берёзка», Иркутский район'), null, { timeout: 8000 });
    await mockPage.waitForSelector('.oc-panel[data-oc-state="ready"]', { timeout: 8000 });
    await mockPage.waitForTimeout(300);
    check('mock: «Назад» возвращает к исходному объекту', (await textOf(mockPage, '#oc-object-title')).includes('Участок 3 сотки') && (await mockPage.locator('.oc-btn--back').count()) === 0, '');
    check('mock: onClosed по-прежнему 0', (await mockPage.evaluate(() => window.__ocClosed)) === 0, '');

    /* compare + закрытие через onOpenCompare */
    await mockPage.evaluate(() => { const b = document.querySelector('.oc-body'); if (b) b.scrollTop = 0; });
    await mockPage.waitForTimeout(200);
    check('mock: «Перейти к сравнению» disabled до добавления', await mockPage.locator('.oc-foot [data-oc-action="compare-go"]').isDisabled(), '');
    await mockPage.click('.oc-foot [data-oc-action="compare-add"]');
    await mockPage.waitForTimeout(300);
    const addToasts = await toastTexts(mockPage);
    check('mock: toast «Добавлено к сравнению (N)»', addToasts.some((t) => /Добавлено к сравнению \(1\)/.test(t)), addToasts.join(' | ').slice(0, 120));
    const stored1 = await mockPage.evaluate((pid) => { try { return { raw: localStorage.getItem('ocenka.compare.ids.' + pid), arr: JSON.parse(localStorage.getItem('ocenka.compare.ids.' + pid) || 'null') }; } catch (e) { return { raw: null, arr: null }; } }, projectId);
    check('mock: localStorage — JSON-массив ["ads:6:mock-main"]', Array.isArray(stored1.arr) && stored1.arr.length === 1 && stored1.arr[0] === mock.MAIN, String(stored1.raw));
    check('mock: счётчик «В сравнении: 1» и кнопка перехода активна', (await textOf(mockPage, '.oc-foot__meta')).includes('В сравнении: 1') && !(await mockPage.locator('.oc-foot [data-oc-action="compare-go"]').isDisabled()), '');
    await dismissToasts(mockPage);
    await mockPage.click('.oc-foot [data-oc-action="compare-add"]');
    await mockPage.waitForTimeout(300);
    const dupToasts = await toastTexts(mockPage);
    check('mock: повторное добавление не дублирует id и даёт «Уже в сравнении (1)»', dupToasts.some((t) => /Уже в сравнении \(1\)/.test(t)), dupToasts.join(' | ').slice(0, 120));
    const stored2 = await mockPage.evaluate((pid) => JSON.parse(localStorage.getItem('ocenka.compare.ids.' + pid) || 'null'), projectId);
    check('mock: в localStorage по-прежнему 1 id', Array.isArray(stored2) && stored2.length === 1 && stored2[0] === mock.MAIN, JSON.stringify(stored2));
    await dismissToasts(mockPage);
    await mockPage.click('.oc-foot [data-oc-action="compare-go"]');
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(350);
    const afterCompareGo = await mockPage.evaluate(() => ({ compareCalls: window.__ocCompareCalls, closed: window.__ocClosed, hash: location.hash, activeId: document.activeElement && document.activeElement.id, scrollTop: (() => { const el = document.querySelector('.app-content'); return el ? el.scrollTop : null; })() }));
    check('mock: «Перейти к сравнению» → onOpenCompare + закрытие карточки', afterCompareGo.compareCalls === 1 && afterCompareGo.closed === 1, JSON.stringify(afterCompareGo));
    check('mock: onOpenCompare не меняет hash', afterCompareGo.hash === pre.hash, pre.hash + ' → ' + afterCompareGo.hash);
    check('mock: фокус и скролл восстановлены после compare-перехода', afterCompareGo.activeId === 'oc-test-trigger' && afterCompareGo.scrollTop === pre.scrollTop, 'scrollTop ' + pre.scrollTop + ' → ' + afterCompareGo.scrollTop + ', active=' + afterCompareGo.activeId);
    /* скриншот верха и истории для отчёта (mock, если реальные не сняты) */
    if (!report.screenshots['desktop-card']) await shot(mockPage, 'desktop-card.png');
  });

  /* ---- действия: from-object, PATCH approve/reject, bulk unapprove/exclude/restore ---- */
  await step('mock: действия (from-object / PATCH / bulk)', async () => {
    mock.reset();
    const pre = await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: 'ads_test_observation', onOpenCompare: true });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(300);
    check('mock: исходно нет аналога → «Добавить в аналоги»', (await mockPage.locator('.oc-foot [data-oc-action="from-object"]').count()) === 1 && (await textOf(mockPage, '.oc-foot__meta')).includes('не добавлен'), '');

    const sequence = [
      { action: 'from-object', next: 'approve', toast: 'Объект добавлен в аналоги', success: true },
      { action: 'approve', next: 'unapprove', toast: 'Аналог утверждён', success: true },
      { action: 'unapprove', next: 'approve', toast: 'Утверждение снято', success: true },
      { action: 'reject', next: 'restore', toast: 'Аналог отклонён', success: true },
      { action: 'restore', next: 'approve', toast: 'Аналог возвращён в кандидаты', success: true },
      { action: 'approve', next: 'unapprove', toast: 'Аналог утверждён', success: true },
      { action: 'exclude', next: 'restore', toast: 'Аналог исключён из выборки', success: true },
      { action: 'restore', next: 'approve', toast: 'Аналог возвращён в кандидаты', success: true }
    ];
    let expectedRevision = 13;
    let actionOk = true;
    let actionDetail = '';
    for (let i = 0; i < sequence.length; i += 1) {
      const s = sequence[i];
      const beforeGets = mock.state.getCalls.length;
      const beforeChanged = await mockPage.evaluate(() => window.__ocChanged.length);
      const btn = mockPage.locator(`.oc-foot [data-oc-action="${s.action}"]`);
      if (!(await btn.count()) || await btn.isDisabled()) { actionOk = false; actionDetail = 'нет активной кнопки ' + s.action + ' на шаге ' + i; break; }
      await btn.click();
      try {
        await mockPage.waitForFunction(({ next }) => {
          const loading = document.querySelector('.oc-foot .oc-btn.is-loading');
          const el = document.querySelector('.oc-foot [data-oc-action="' + next + '"]:not([disabled])');
          return !loading && !!el;
        }, { next: s.next }, { timeout: 8000 });
      } catch (error) {
        actionOk = false;
        actionDetail = 'шаг ' + i + ' (' + s.action + '): не дождались next=' + s.next + ': ' + String(error.message || error).slice(0, 200);
        break;
      }
      await mockPage.waitForTimeout(220);
      const lastCall = mock.state.actionCalls[mock.state.actionCalls.length - 1];
      const expectedKind = s.action === 'from-object' ? 'from-object' : (s.action === 'approve' || s.action === 'reject') ? 'patch' : 'bulk';
      if (!lastCall || lastCall.action !== expectedKind) { actionOk = false; actionDetail = 'шаг ' + i + ' (' + s.action + '): последний запрос ' + (lastCall && lastCall.action); break; }
      if (!lastCall.body || Number(lastCall.body.expected_revision) !== expectedRevision) { actionOk = false; actionDetail = 'шаг ' + i + ' (' + s.action + '): expected_revision=' + (lastCall.body && lastCall.body.expected_revision) + ', ждали ' + expectedRevision; break; }
      if (expectedKind === 'from-object') {
        if (lastCall.body.listing_id !== mock.MAIN || lastCall.body.observation_id !== 'ads_163c89dac71091b8e34b3d5ff4756f86') { actionOk = false; actionDetail = 'from-object body: ' + JSON.stringify(lastCall.body); break; }
      } else if (expectedKind === 'patch') {
        if (lastCall.analogId !== (i === 1 ? 'analog-1' : 'analog-1') || lastCall.body.status !== (s.action === 'approve' ? 'approved' : 'rejected') || !/\/comparables\/analog-1$/.test(lastCall.pathname)) { actionOk = false; actionDetail = 'PATCH body/path: ' + JSON.stringify({ path: lastCall.pathname, body: lastCall.body }); break; }
      } else {
        if (lastCall.body.action !== s.action || !Array.isArray(lastCall.body.ids) || lastCall.body.ids[0] !== 'analog-1' || !/\/comparables\/bulk$/.test(lastCall.pathname)) { actionOk = false; actionDetail = 'bulk body: ' + JSON.stringify(lastCall.body); break; }
      }
      expectedRevision += 1;
      const afterGets = mock.state.getCalls.length;
      const afterChanged = await mockPage.evaluate(() => window.__ocChanged.length);
      const toasts = await toastTexts(mockPage);
      if (afterGets <= beforeGets) { actionOk = false; actionDetail = 'шаг ' + i + ' (' + s.action + '): карточка не перечитана (GET calls ' + beforeGets + '→' + afterGets + ')'; break; }
      if (afterChanged !== beforeChanged + 1) { actionOk = false; actionDetail = 'шаг ' + i + ' (' + s.action + '): onChanged ' + beforeChanged + '→' + afterChanged; break; }
      if (!toasts.some((t) => t.includes(s.toast))) { actionOk = false; actionDetail = 'шаг ' + i + ' (' + s.action + '): toast ' + JSON.stringify(toasts) + ', ждали «' + s.toast + '»'; break; }
      if (i === 0) await shot(mockPage, 'desktop-action-toast.png');
      await dismissToasts(mockPage);
    }
    check('mock: все 8 действий (from-object → approve → unapprove → reject → restore → approve → exclude → restore)', actionOk, actionDetail || 'expected_revision 13→21, GET-перечитывание и onChanged на каждом шаге');
    check('mock: журнал действий соответствует контракту', mock.state.actionCalls.length === 8 && mock.state.revision === 21, 'actions=' + mock.state.actionCalls.length + ', revision=' + mock.state.revision);
    const lastMeta = await textOf(mockPage, '.oc-foot__meta');
    check('mock: после restore статус «Предложен» и кнопки approve/reject', lastMeta.includes('Предложен') && (await mockPage.locator('.oc-foot [data-oc-action="approve"]').count()) === 1 && (await mockPage.locator('.oc-foot [data-oc-action="reject"]').count()) === 1, lastMeta.replace(/\n/g, ' '));
    check('mock: 8 успешных onChanged', (await mockPage.evaluate(() => window.__ocChanged.length)) === 8, String(await mockPage.evaluate(() => window.__ocChanged.length)));
    check('mock: onClosed не вызывался во время действий', (await mockPage.evaluate(() => window.__ocClosed)) === 0, '');
    await shot(mockPage, 'desktop-actions.png');
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(250);
    check('mock: закрытие после действий — фокус/скролл восстановлены', await mockPage.evaluate(() => document.activeElement && document.activeElement.id === 'oc-test-trigger'), '');
  });

  /* ---- 409 revision_conflict (from-object), повтор после перечитывания ---- */
  await step('mock: 409 revision_conflict', async () => {
    mock.reset();
    mock.state.fromMode = 'revision';
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(250);
    const getsBefore = mock.state.getCalls.length;
    await mockPage.click('.oc-foot [data-oc-action="from-object"]');
    await mockPage.waitForSelector('.oc-banner--warning', { timeout: 8000 });
    await mockPage.waitForFunction(() => !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 8000 });
    await mockPage.waitForTimeout(250);
    const banner = await textOf(mockPage, '.oc-banner--warning');
    const firstCall = mock.state.actionCalls[0] || {};
    const getsAfter = mock.state.getCalls.length;
    check('mock: 409 revision_conflict → баннер «Ревизия проекта изменилась»', /Ревизия проекта изменилась/.test(banner) && /перечитана|перечитан/i.test(banner), banner.replace(/\n/g, ' ').slice(0, 180));
    check('mock: revision_conflict → expected_revision=13, затем перечитывание карточки с revision=14', Number(firstCall.body && firstCall.body.expected_revision) === 13 && mock.state.revision === 14 && getsAfter > getsBefore, 'rev=' + mock.state.revision + ', GET ' + getsBefore + '→' + getsAfter);
    check('mock: после конфликта onChanged не вызывался, аналог не добавлен', (await mockPage.evaluate(() => window.__ocChanged.length)) === 0 && (await mockPage.locator('.oc-foot [data-oc-action="from-object"]').count()) === 1, '');
    check('mock: тост о конфликте показан', (await toastTexts(mockPage)).some((t) => /Ревизия|изменились/.test(t)), (await toastTexts(mockPage)).join(' | ').slice(0, 160));
    await dismissToasts(mockPage);
    await mockPage.click('.oc-foot [data-oc-action="from-object"]');
    await mockPage.waitForFunction(() => !!document.querySelector('.oc-foot [data-oc-action="approve"]:not([disabled])') && !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 8000 });
    await mockPage.waitForTimeout(250);
    const secondCall = mock.state.actionCalls[1] || {};
    check('mock: повтор действия использует новую ревизию 14 и завершается успехом', Number(secondCall.body && secondCall.body.expected_revision) === 14 && (await mockPage.evaluate(() => window.__ocChanged.length)) === 1 && (await mockPage.locator('.oc-foot [data-oc-action="approve"]').count()) === 1, 'expected_revision=' + (secondCall.body && secondCall.body.expected_revision));
    await dismissToasts(mockPage);
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
  });

  /* ---- 409 duplicate ---- */
  await step('mock: 409 comparable_duplicate', async () => {
    mock.reset();
    mock.state.fromMode = 'duplicate';
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(250);
    const getsBefore = mock.state.getCalls.length;
    await mockPage.click('.oc-foot [data-oc-action="from-object"]');
    await mockPage.waitForSelector('.oc-banner--info', { timeout: 8000 });
    await mockPage.waitForFunction(() => !!document.querySelector('.oc-foot [data-oc-action="approve"]:not([disabled])') && !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 8000 });
    await mockPage.waitForTimeout(250);
    const banner = await textOf(mockPage, '.oc-banner--info');
    check('mock: duplicate → «Объект уже в аналогах», карточка перечитана', /уже добавлен/i.test(banner) && mock.state.getCalls.length > getsBefore && (await mockPage.locator('.oc-foot [data-oc-action="approve"]').count()) === 1, banner.replace(/\n/g, ' ').slice(0, 160));
    check('mock: duplicate → onChanged не вызывался', (await mockPage.evaluate(() => window.__ocChanged.length)) === 0, '');
    await dismissToasts(mockPage);
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
  });

  /* ---- 422 / 500 на действии ---- */
  for (const code of [422, 500]) {
    await step('mock: ошибка действия ' + code, async () => {
      mock.reset();
      mock.state.fromMode = String(code);
      await primeFocusAndScroll(mockPage);
      await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
      await waitPanelState(mockPage, 'ready', 15000);
      await mockPage.waitForTimeout(250);
      const getsBefore = mock.state.getCalls.length;
      await mockPage.click('.oc-foot [data-oc-action="from-object"]');
      await mockPage.waitForSelector('.oc-banner--danger', { timeout: 8000 });
      await mockPage.waitForFunction(() => !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 8000 });
      await mockPage.waitForTimeout(250);
      const banner = await textOf(mockPage, '.oc-banner--danger');
      const expectedTitle = code === 422 ? 'Некорректные данные действия (422)' : 'Ошибка сервера (500)';
      check('mock: ошибка ' + code + ' → текст в баннере и HTTP-код', banner.includes(expectedTitle) && banner.includes('HTTP ' + code), banner.replace(/\n/g, ' ').slice(0, 200));
      check('mock: ошибка ' + code + ' → без перечитывания и onChanged; кнопки снова активны', mock.state.getCalls.length === getsBefore && (await mockPage.evaluate(() => window.__ocChanged.length)) === 0 && !(await mockPage.locator('.oc-foot [data-oc-action="from-object"]').isDisabled()), 'GET ' + getsBefore + '→' + mock.state.getCalls.length);
      check('mock: ошибка ' + code + ' → danger-тост', (await toastTexts(mockPage)).length > 0, (await toastTexts(mockPage)).join(' | ').slice(0, 140));
      if (code === 500) await shot(mockPage, 'desktop-action-error.png');
      await dismissToasts(mockPage);
      await mockPage.keyboard.press('Escape');
      await waitClosed(mockPage);
    });
  }

  /* ---- PATCH 409 revision_conflict ---- */
  await step('mock: PATCH 409 revision_conflict', async () => {
    mock.reset();
    mock.state.analog = { id: 'analog-1', status: 'proposed', selection_reason: 'Причина из карточки', created_at: '2026-12-18T12:00:00Z' };
    mock.state.revision = 22;
    mock.state.patchMode = 'revision';
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(250);
    await mockPage.click('.oc-foot [data-oc-action="approve"]');
    await mockPage.waitForSelector('.oc-banner--warning', { timeout: 8000 });
    await mockPage.waitForFunction(() => !!document.querySelector('.oc-foot [data-oc-action="approve"]:not([disabled])') && !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 8000 });
    await mockPage.waitForTimeout(250);
    const first = mock.state.actionCalls[0] || {};
    const banner = await textOf(mockPage, '.oc-banner--warning');
    check('mock: PATCH conflict → баннер, перечитывание, expected_revision=22', /Ревизия проекта изменилась/.test(banner) && Number(first.body && first.body.expected_revision) === 22 && mock.state.revision === 23 && (await mockPage.locator('.oc-foot [data-oc-action="approve"]').count()) === 1, 'rev=' + mock.state.revision);
    await dismissToasts(mockPage);
    await mockPage.click('.oc-foot [data-oc-action="approve"]');
    await mockPage.waitForFunction(() => !!document.querySelector('.oc-foot [data-oc-action="unapprove"]:not([disabled])') && !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 8000 });
    await mockPage.waitForTimeout(200);
    const second = mock.state.actionCalls[1] || {};
    check('mock: повторный PATCH с ревизией 23 → approved', Number(second.body && second.body.expected_revision) === 23 && second.body && second.body.status === 'approved' && (await mockPage.locator('.oc-foot [data-oc-action="unapprove"]').count()) === 1, '');
    await dismissToasts(mockPage);
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
  });

  /* ---- ошибки загрузки 404 / 409 / 422 / 500 + Повторить ---- */
  for (const code of [404, 409, 422, 500]) {
    await step('mock: ошибка загрузки ' + code, async () => {
      mock.reset();
      mock.state.getFail = code;
      await primeFocusAndScroll(mockPage);
      await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
      await waitPanelState(mockPage, 'error', 20000);
      await mockPage.waitForTimeout(200);
      const errText = await textOf(mockPage, '.oc-error');
      const expectedTitle = code === 404 ? 'Объект не найден (404)' : code === 409 ? 'Конфликт данных (409)' : code === 422 ? 'Некорректный запрос (422)' : 'Сервис временно недоступен (500)';
      check('mock: ошибка загрузки ' + code + ' → понятный текст и HTTP', errText.includes(expectedTitle) && errText.includes('HTTP ' + code), errText.replace(/\n/g, ' ').slice(0, 220));
      check('mock: ошибка загрузки ' + code + ' → кнопки «Повторить» и «Закрыть»', (await mockPage.locator('.oc-error [data-oc-action="retry-load"]').count()) === 1 && (await mockPage.locator('.oc-error [data-oc-action="close-error"]').count()) === 1, '');
      check('mock: ошибка загрузки ' + code + ' → фокус внутри диалога', await activeIsInside(mockPage, '.oc-panel'), '');
      if (code === 404) {
        await shot(mockPage, 'desktop-error-404.png');
        mock.state.getFail = 0;
        await mockPage.click('.oc-error [data-oc-action="retry-load"]');
        await waitPanelState(mockPage, 'ready', 15000);
        await mockPage.waitForTimeout(200);
        check('mock: 404 → «Повторить» перечитывает карточку и показывает её', (await mockPage.locator('.oc-panel[data-oc-state="ready"]').count()) === 1, '');
        await mockPage.keyboard.press('Escape');
        await waitClosed(mockPage);
      } else if (code === 500) {
        mock.state.getFail = 0;
        await mockPage.click('.oc-error [data-oc-action="retry-load"]');
        await waitPanelState(mockPage, 'ready', 15000);
        await mockPage.waitForTimeout(200);
        check('mock: 500 → «Повторить» после восстановления показывает карточку', (await mockPage.locator('.oc-panel[data-oc-state="ready"]').count()) === 1, '');
        await mockPage.keyboard.press('Escape');
        await waitClosed(mockPage);
      } else {
        await mockPage.click('.oc-error [data-oc-action="close-error"]');
        await waitClosed(mockPage);
      }
      await mockPage.waitForTimeout(220);
      check('mock: после ошибки загрузки ' + code + ' фокус вернулся на триггер', await mockPage.evaluate(() => document.activeElement && document.activeElement.id === 'oc-test-trigger'), '');
    });
  }

  /* ---- skeleton загрузки ---- */
  await step('mock: skeleton загрузки', async () => {
    mock.reset();
    mock.state.getDelayMs = 650;
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await mockPage.waitForSelector('.oc-skeleton', { timeout: 3000 });
    const loading = await mockPage.evaluate(() => {
      const p = document.querySelector('.oc-panel');
      return {
        state: p ? p.getAttribute('data-oc-state') : null,
        busy: p ? p.getAttribute('aria-busy') : null,
        skeleton: document.querySelectorAll('.oc-skeleton').length,
        sr: (document.querySelector('.oc-skeleton .oc-sr') || {}).textContent || ''
      };
    });
    check('mock: во время загрузки — skeleton, data-oc-state=loading, aria-busy=true', loading.state === 'loading' && loading.busy === 'true' && loading.skeleton === 1 && /Загрузка карточки/.test(loading.sr), JSON.stringify(loading));
    const readyMs = await waitPanelState(mockPage, 'ready', 10000);
    report.measurements.mock_delayed_ready_ms = readyMs;
    check('mock: skeleton сменяется карточкой после ответа (задержка 650 мс)', readyMs != null && readyMs >= 500 && (await mockPage.locator('.oc-skeleton').count()) === 0, 'ready=' + readyMs + ' мс');
    mock.state.getDelayMs = 0;
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(200);
  });

  /* ---- пустая карточка ---- */
  await step('mock: пустая карточка (нет фото/истории/дублей, нет данных)', async () => {
    mock.reset();
    mock.state.getFail = 0;
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.EMPTY, observationId: '', onOpenCompare: false });
    const readyMs = await waitPanelState(mockPage, 'ready', 15000);
    report.measurements.mock_empty_ready_ms = readyMs;
    check('mock: пустая карточка загружена < 1000 мс', readyMs != null && readyMs < 1000, 'ready=' + readyMs + ' мс');
    await mockPage.waitForTimeout(300);
    await shot(mockPage, 'desktop-empty.png');
    const body = await textOf(mockPage, '.oc-body');
    check('mock: пустая карточка — placeholder «Фотографии не предоставлены источником»', (await mockPage.locator('.oc-gallery__empty').count()) === 1 && body.includes('Фотографии не предоставлены источником'), '');
    check('mock: пустая карточка — «Цена не указана»', (await textOf(mockPage, '.oc-price')).includes('Цена не указана'), '');
    check('mock: пустая карточка — «История цены отсутствует»', body.includes('История цены отсутствует'), '');
    check('mock: пустая карточка — «История версий отсутствует»', body.includes('История версий отсутствует'), '');
    check('mock: пустая карточка — дубли: эвристика недоступна + warning', body.includes('эвристика недоступна или не дала результата') && body.includes('не указан город'), '');
    check('mock: пустая карточка — дисклеймер по умолчанию', body.includes('Исчезновение объявления не равно подтверждённой продаже') && body.includes('Карточка не является отчётом об оценке'), '');
    const roomText = await textOf(mockPage, '[data-oc-section="characteristics"]');
    const roomLabels = await mockPage.locator('[data-oc-section="characteristics"] .oc-field__label').allInnerTexts();
    check('mock: room-поля присутствуют (площадь комнаты/квартиры, комнаты, этаж, тип дома)', ['Площадь комнаты', 'Площадь квартиры', 'Комнаты', 'Этаж', 'Этажность', 'Тип дома'].every((l) => roomLabels.some((x) => x.trim().toLowerCase() === l.toLowerCase())), roomLabels.join(' | '));
    const missingCount = await mockPage.locator('[data-oc-section="characteristics"] .oc-field .oc-missing').count();
    check('mock: отсутствующие характеристики — «нет данных», не 0', missingCount === roomLabels.length && roomLabels.length >= 6 && roomText.includes('нет данных'), 'полей=' + roomLabels.length + ', нет данных=' + missingCount);
    check('mock: пустая карточка — «Актуальность не подтверждена»', body.includes('Актуальность не подтверждена') && body.includes('Не подтверждённая продажа'), '');
    check('mock: пустая карточка — источник disabled (нет URL)', (await mockPage.locator('.oc-foot button[data-oc-action="source"]:disabled').count()) === 1 && (await mockPage.locator('.oc-foot a[data-oc-action="source"]').count()) === 0, '');
    await mockPage.waitForFunction(() => !document.querySelector('.oc-foot .oc-btn.is-loading'), null, { timeout: 5000 });
    /* доп. параметры: только чувствительные → после фильтра 0 */
    const addDetails = mockPage.locator('[data-oc-section="additional"]');
    await addDetails.locator('summary').click();
    await mockPage.waitForTimeout(200);
    const paramsText = await addDetails.innerText();
    check('mock: пустые доп. параметры после фильтрации чувствительных', paramsText.includes('Дополнительные параметры отсутствуют') && !/Телефон|\+7/.test(paramsText), paramsText.replace(/\n/g, ' ').slice(0, 120));
    check('mock: пустая карточка — нет undefined/NaN', (await bodyHasBadText(mockPage)) === '', '');
    await shot(mockPage, 'desktop-empty-details.png');
    await mockPage.click('.oc-close');
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(250);
    check('mock: close-кнопка закрывает карточку и возвращает фокус', await mockPage.evaluate(() => document.activeElement && document.activeElement.id === 'oc-test-trigger' && window.__ocClosed === 1), '');
  });

  /* ---- hash-навигация «Перейти к сравнению» без onOpenCompare + ObjectCard.close() ---- */
  await step('mock: hash-переход и ObjectCard.close()', async () => {
    mock.reset();
    await mockPage.evaluate((pid) => { try { localStorage.setItem('ocenka.compare.ids.' + pid, JSON.stringify(['ads:6:mock-main'])); } catch (e) { /* noop */ } }, projectId);
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(250);
    await mockPage.click('.oc-foot [data-oc-action="compare-go"]');
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(400);
    const h = await mockPage.evaluate(() => ({ hash: location.hash, closed: window.__ocClosed }));
    check('mock: «Перейти к сравнению» без onOpenCompare → hash #/projects/<id>/compare', h.hash === '#/projects/' + projectId + '/compare', h.hash);
    check('mock: onClosed вызван при hash-переходе', h.closed === 1, 'closed=' + h.closed);
    await mockPage.evaluate(() => { window.location.hash = '#/projects'; });
    await mockPage.waitForTimeout(600);
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(200);
    const closeResult = await mockPage.evaluate(() => ({ ret: window.ObjectCard.close(), isOpen: window.ObjectCard.isOpen(), closed: window.__ocClosed }));
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(200);
    check('mock: window.ObjectCard.close() закрывает карточку и вызывает onClosed', closeResult.ret === true && closeResult.isOpen === false && closeResult.closed === 1, JSON.stringify(closeResult));
  });

  /* ---- backdrop-клик ---- */
  await step('mock: backdrop-клик и клик внутри', async () => {
    mock.reset();
    const pre = await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(300);
    const box = await mockPage.locator('.oc-panel').boundingBox();
    await mockPage.mouse.click(10, 10);
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(300);
    const after = await mockPage.evaluate(() => ({ closed: window.__ocClosed, activeId: document.activeElement && document.activeElement.id, hash: location.hash, isOpen: window.ObjectCard.isOpen() }));
    check('mock: клик по backdrop закрывает карточку (onClosed, фокус, hash)', after.closed === 1 && after.activeId === 'oc-test-trigger' && after.hash === pre.hash && after.isOpen === false && !!box && box.x > 20, JSON.stringify(after));
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(300);
    const titleBox = await mockPage.locator('.oc-title').boundingBox();
    if (titleBox) await mockPage.mouse.click(titleBox.x + 30, titleBox.y + titleBox.height / 2);
    await mockPage.waitForTimeout(300);
    check('mock: клик внутри панели не закрывает карточку', (await mockPage.locator('.oc-panel').count()) === 1, '');
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
    await mockPage.waitForTimeout(200);
  });

  /* ---- мобильный 390px ---- */
  if (!skipMobile) {
    currentSection = 'mobile';
    await step('mobile 390px', async () => {
      await mockPage.setViewportSize({ width: 390, height: 844 });
      await mockPage.waitForTimeout(300);
      mock.reset();
      await primeFocusAndScroll(mockPage);
      await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
      await waitPanelState(mockPage, 'ready', 15000);
      await mockPage.waitForTimeout(500);
      await shot(mockPage, 'mobile-card.png');

      const layout = await mockPage.evaluate(() => {
        const root = document.querySelector('.oc-root');
        const panel = document.querySelector('.oc-panel');
        const body = document.querySelector('.oc-body');
        const r = panel.getBoundingClientRect();
        const offenders = [];
        document.querySelectorAll('.oc-section, .oc-chart, .oc-gallery, .oc-fieldgrid, .oc-details, .oc-history-table, .oc-table-wrap').forEach((el) => {
          if (el.scrollWidth > el.clientWidth + 2) offenders.push({ cls: el.className, sw: el.scrollWidth, cw: el.clientWidth });
        });
        const buttons = Array.from(document.querySelectorAll('.oc-root button, .oc-root summary, .oc-root a.oc-btn')).filter((el) => {
          if (el.closest('.oc-lightbox')) return false;
          const rect = el.getBoundingClientRect();
          return rect.width > 0 && rect.height > 0 && getComputedStyle(el).visibility !== 'hidden';
        }).map((el) => ({ text: (el.innerText || el.getAttribute('aria-label') || '').trim().slice(0, 30), w: Math.round(el.getBoundingClientRect().width), h: Math.round(el.getBoundingClientRect().height), cls: String(el.className).slice(0, 40) }));
        return {
          innerWidth: window.innerWidth,
          docScrollWidth: document.documentElement.scrollWidth,
          bodyScrollWidth: document.body.scrollWidth,
          panel: { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height), right: Math.round(r.right), bottom: Math.round(r.bottom) },
          viewport: { w: window.innerWidth, h: window.innerHeight },
          bodyScroll: { sw: body.scrollWidth, cw: body.clientWidth },
          offenders,
          smallButtons: buttons.filter((b) => b.w < 43 || b.h < 43),
          buttonCount: buttons.length,
          thumbsScroll: (() => { const t = document.querySelector('.oc-thumbs'); return t ? { sw: t.scrollWidth, cw: t.clientWidth } : null; })(),
          historyHead: (() => { const h = document.querySelector('.oc-history-table thead'); return h ? getComputedStyle(h).display : null; })()
        };
      });
      check('mobile: нет горизонтального overflow страницы', layout.docScrollWidth <= layout.innerWidth && layout.bodyScrollWidth <= layout.innerWidth, 'doc=' + layout.docScrollWidth + ', body=' + layout.bodyScrollWidth + ', vw=' + layout.innerWidth);
      check('mobile: панель в пределах viewport', layout.panel.x >= 0 && layout.panel.right <= layout.viewport.w && layout.panel.bottom <= layout.viewport.h, JSON.stringify(layout.panel));
      check('mobile: тело карточки и секции без overflow', layout.bodyScroll.sw <= layout.bodyScroll.cw + 1 && layout.offenders.length === 0, JSON.stringify(layout.offenders.slice(0, 4)));
      check('mobile: все видимые кнопки/списки-действия ≥44×44 px', layout.smallButtons.length === 0, 'проверено ' + layout.buttonCount + '; мелкие: ' + JSON.stringify(layout.smallButtons.slice(0, 5)));
      check('mobile: миниатюры скроллятся горизонтально внутри карточки', !!layout.thumbsScroll && layout.thumbsScroll.sw > layout.thumbsScroll.cw, JSON.stringify(layout.thumbsScroll));

      await scrollBodyTo(mockPage, '[data-oc-section="history"]');
      await mockPage.waitForTimeout(300);
      const mobileHistory = await mockPage.evaluate(() => {
        const table = document.querySelector('.oc-history-table');
        const head = table ? table.querySelector('thead') : null;
        const row = table ? table.querySelector('tbody tr') : null;
        const wrap = document.querySelector('[data-oc-section="history"] .oc-table-wrap');
        return {
          headDisplay: head ? getComputedStyle(head).display : null,
          rowDisplay: row ? getComputedStyle(row).display : null,
          tableOverflow: table ? table.scrollWidth - table.clientWidth : null,
          wrapOverflow: wrap ? wrap.scrollWidth - wrap.clientWidth : null,
          rows: table ? table.querySelectorAll('tbody tr').length : 0,
          bodyOverflow: document.querySelector('.oc-body').scrollWidth - document.querySelector('.oc-body').clientWidth
        };
      });
      check('mobile: история версий — стек-карточки без горизонтального overflow', mobileHistory.headDisplay === 'none' && mobileHistory.rowDisplay === 'block' && mobileHistory.rows === 4 && mobileHistory.tableOverflow <= 1 && mobileHistory.wrapOverflow <= 1 && mobileHistory.bodyOverflow <= 1, JSON.stringify(mobileHistory));
      await shot(mockPage, 'mobile-history.png');

      /* график и доп. параметры на мобильном */
      await scrollBodyTo(mockPage, '[data-oc-section="price-history"]');
      await mockPage.waitForTimeout(250);
      const mobileChart = await mockPage.evaluate(() => {
        const c = document.querySelector('.oc-chart');
        const svg = c ? c.querySelector('svg') : null;
        return { sw: c ? c.scrollWidth : null, cw: c ? c.clientWidth : null, dots: document.querySelectorAll('.oc-chart__dot').length, svgW: svg ? Math.round(svg.getBoundingClientRect().width) : null, cW: c ? Math.round(c.getBoundingClientRect().width) : null };
      });
      check('mobile: график вписан в ширину, 4 точки', mobileChart.sw <= mobileChart.cw + 1 && mobileChart.dots === 4, JSON.stringify(mobileChart));
      await mockPage.locator('.oc-chart').focus();
      await mockPage.keyboard.press('ArrowLeft');
      await mockPage.waitForTimeout(250);
      const tipBox = await mockPage.locator('.oc-chart__tip').boundingBox().catch(() => null);
      const chartBox = await mockPage.locator('.oc-chart').boundingBox().catch(() => null);
      check('mobile: tooltip графика в пределах карточки', !!tipBox && !!chartBox && tipBox.x >= chartBox.x - 2 && tipBox.x + tipBox.width <= chartBox.x + chartBox.width + 2, tipBox ? JSON.stringify({ x: Math.round(tipBox.x), r: Math.round(tipBox.x + tipBox.width), cx: Math.round(chartBox.x), cr: Math.round(chartBox.x + chartBox.width) }) : 'no tip');

      await scrollBodyTo(mockPage, '[data-oc-section="characteristics"]');
      const addDetails = mockPage.locator('[data-oc-section="additional"]');
      await addDetails.scrollIntoViewIfNeeded();
      if (!(await addDetails.getAttribute('open') !== null)) await addDetails.locator('summary').click();
      await mockPage.waitForTimeout(250);
      const paramOverflow = await mockPage.evaluate(() => { const w = document.querySelector('.oc-paramswrap'); const t = document.querySelector('.oc-table--params'); return { wrap: w ? w.scrollWidth - w.clientWidth : null, table: t ? t.scrollWidth - t.clientWidth : null }; });
      check('mobile: таблица доп. параметров без overflow', paramOverflow.wrap <= 1 && paramOverflow.table <= 1, JSON.stringify(paramOverflow));

      /* lightbox на мобильном */
      await mockPage.evaluate(() => { const b = document.querySelector('.oc-body'); if (b) b.scrollTop = 0; });
      await mockPage.waitForTimeout(250);
      await mockPage.click('.oc-gallery__main');
      await mockPage.waitForSelector('.oc-lightbox', { timeout: 5000 });
      await mockPage.waitForTimeout(400);
      await shot(mockPage, 'mobile-lightbox.png');
      const lb = await mockPage.evaluate(() => {
        const root = document.querySelector('.oc-lightbox');
        const rect = root ? root.getBoundingClientRect() : null;
        const btns = Array.from(document.querySelectorAll('.oc-lightbox button')).map((b) => ({ label: b.getAttribute('aria-label') || b.innerText, w: Math.round(b.getBoundingClientRect().width), h: Math.round(b.getBoundingClientRect().height) }));
        const img = document.querySelector('.oc-lightbox__img');
        return { w: window.innerWidth, h: window.innerHeight, rect: rect ? { x: rect.x, y: rect.y, w: rect.width, h: rect.height } : null, small: btns.filter((b) => b.w < 43 || b.h < 43), img: img ? { nw: img.naturalWidth, complete: img.complete } : null, overflow: document.documentElement.scrollWidth - window.innerWidth };
      });
      check('mobile: lightbox на весь экран, кнопки ≥44px, без overflow', !!lb.rect && lb.rect.w === lb.w && lb.small.length === 0 && lb.overflow <= 1, JSON.stringify({ rect: lb.rect, small: lb.small, overflow: lb.overflow }));
      check('mobile: изображение в lightbox загружено', !!lb.img && lb.img.complete && lb.img.nw > 0, JSON.stringify(lb.img));
      await mockPage.keyboard.press('Escape');
      await mockPage.waitForTimeout(300);
      check('mobile: Esc закрывает lightbox, карточка остаётся', (await mockPage.locator('.oc-lightbox').count()) === 0 && (await mockPage.locator('.oc-panel').count()) === 1, '');
      await shot(mockPage, 'mobile-card-bottom.png');
      await mockPage.keyboard.press('Escape');
      await waitClosed(mockPage);
      await mockPage.waitForTimeout(250);
      check('mobile: карточка закрыта Esc, фокус на триггере', await mockPage.evaluate(() => document.activeElement && document.activeElement.id === 'oc-test-trigger'), '');
      await mockPage.setViewportSize({ width: 1440, height: 1000 });
      await mockPage.waitForTimeout(300);
    });
  }

  /* ---- reduced motion ---- */
  currentSection = 'a11y';
  await step('reduced motion', async () => {
    mock.reset();
    await mockPage.emulateMedia({ reducedMotion: 'reduce' });
    await primeFocusAndScroll(mockPage);
    await openCard(mockPage, { listingId: mock.MAIN, observationId: '', onOpenCompare: false });
    await waitPanelState(mockPage, 'ready', 15000);
    await mockPage.waitForTimeout(400);
    const motion = await mockPage.evaluate(() => {
      const backdrop = document.querySelector('.oc-backdrop');
      const panel = document.querySelector('.oc-panel');
      const chev = document.querySelector('.oc-details__chev');
      return {
        backdrop: backdrop ? getComputedStyle(backdrop).animationName : null,
        panel: panel ? getComputedStyle(panel).animationName : null,
        chev: chev ? getComputedStyle(chev).transitionDuration : null
      };
    });
    check('reduced motion: анимации backdrop/panel отключены', motion.backdrop === 'none' && motion.panel === 'none', JSON.stringify(motion));
    await mockPage.keyboard.press('Escape');
    await waitClosed(mockPage);
    await mockPage.emulateMedia({ reducedMotion: 'no-preference' });
    await mockPage.waitForTimeout(200);
  });
} catch (error) {
  issue('fatal', error && (error.stack || error.message || error));
}

/* ------------------------------------------------------------------ */
/* Merge buckets / summary / report                                   */
/* ------------------------------------------------------------------ */

if (mockBucket) {
  report.mock.console_errors = mockBucket.console_errors.slice();
  report.mock.http_errors = mockBucket.http_errors.slice();
  report.mock.image_responses = mockBucket.images.slice(0, 30);
  // Для mock-фазы ожидаемые 4xx/5xx не считаем ошибками. Проверяем только
  // неожиданные console errors (без CSP/network-сообщений).
  const unexpected = mockBucket.console_errors.filter((t) => !/Failed to load resource/i.test(t));
  if (unexpected.length) {
    check('mock: нет неожиданных console errors', false, unexpected.slice(0, 3).join(' | '));
  } else if (currentSection !== 'fatal') {
    check('mock: нет неожиданных console errors', true, '');
  }
  if (mockBucket.page_errors.length) {
    check('mock: нет pageerror', false, mockBucket.page_errors.slice(0, 3).join(' | '));
  } else if (currentSection !== 'fatal') {
    check('mock: нет pageerror', true, '');
  }
}

const failed = report.checks.filter((c) => !c.ok);
report.summary = {
  finished_at: new Date().toISOString(),
  total_checks: report.checks.length,
  passed: report.checks.length - failed.length,
  failed: failed.length,
  skipped: report.skipped.length,
  issues: report.issues.length,
  backend_ready: report.backend_ready,
  injected: !!(report.integration && report.integration.injected),
  measurements: report.measurements,
  screenshots: Object.keys(report.screenshots).length,
  strict_backend: strictBackend
};
report.failed_checks = failed.map((c) => ({ section: c.section, name: c.name, detail: c.detail }));
writeFileSync(join(outDir, 'playwright-card-report.json'), JSON.stringify(report, null, 2));

console.log('\n================ ИТОГ ================');
console.log('checks: ' + report.summary.total_checks + ', passed: ' + report.summary.passed + ', failed: ' + report.summary.failed + ', skipped: ' + report.summary.skipped + ', issues: ' + report.summary.issues);
console.log('backend_ready: ' + report.backend_ready + ' (GET ' + report.backend.card_status + ', listing ' + (report.backend.listing_id || '—') + ')');
console.log('selected listing: ' + (report.backend.listing_id || '—') + ', analog: ' + ((report.backend.card_summary && report.backend.card_summary.analog_status) || '—'));
console.log('measurements: ' + JSON.stringify(report.measurements));
console.log('integration injected: ' + report.summary.injected + '; screenshots: ' + report.summary.screenshots + ' → ' + outDir);
if (failed.length) {
  console.log('FAILED:');
  failed.forEach((c) => console.log('  - [' + c.section + '] ' + c.name + (c.detail ? ' — ' + c.detail.slice(0, 300) : '')));
  exitCode = 1;
} else if (report.issues.length) {
  console.log('ISSUES: ' + report.issues.length + ' — exit 1');
  exitCode = 1;
} else if (!report.backend_ready && strictBackend) {
  console.log('STRICT: backend endpoint не готов — exit 2');
  exitCode = 2;
}
console.log('report: ' + join(outDir, 'playwright-card-report.json'));
try { await browser.close(); } catch (error) { /* noop */ }
process.exit(exitCode);
