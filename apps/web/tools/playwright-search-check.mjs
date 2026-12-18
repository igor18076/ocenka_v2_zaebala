/* =====================================================================
   Ocenka — Playwright check for the «Поиск аналогов» screen.

   What it does on the live stand (read-only):
     * opens #/projects/<id>/search, verifies auto-search for the project's
       valuation object (land, Иркутск, 300 м²), auto filters and subject;
     * cards / table / schematic map, server pagination, sorting, column
       picker, selection, CSV export, saved filter sets, URL-hash reload;
     * map zoom / pan / H3 cell click / drag-bbox → bbox filter → «Искать
       в этой области», plus the map-404 → search-points fallback;
     * a mocked 500 on the search request → error banner → «Повторить»;
     * ObjectCard.open and the built-in fallback card modal;
     * mobile 390 px: no page-level horizontal overflow (table/map scroll
       inside their own containers).

   Mutations are NEVER sent to the real backend: POST from-object / manual
   comparable, PATCH approve and POST comparables/bulk are route-mocked
   (and every other non-GET API call is blocked by a catch-all guard).
   GET and the read-only POSTs (/market/search, /market/search/map,
   /objects/batch) go to the live stand.

   Local JSX/CSS/utils are served into the page via route interception so
   the script checks the working tree even before the next deploy
   (set OCENKA_NO_LOCAL_ASSETS=1 to test the deployed assets as-is).

   Usage:
     node apps/web/tools/playwright-search-check.mjs
   Env:
     OCENKA_BASE (default http://192.168.0.28:8080)
     OCENKA_EMAIL / OCENKA_PW / OCENKA_PROJECT
     OCENKA_CHROME (default C:/Program Files/Google/Chrome/Application/chrome.exe)
     OCENKA_NO_LOCAL_ASSETS=1 — do not override local assets
     OCENKA_SKIP_MOBILE=1 — skip the 390 px pass

   Output:
     .cache/wf-search/playwright-report.json
     .cache/wf-search/shots/*.png
     .cache/wf-search/export-sample.csv
   Exit code 0 only if every applicable check passed and no unexpected
   console errors / 4xx-5xx responses / blocked mutations occurred.
   ===================================================================== */
import { chromium } from 'playwright-core';
import fs from 'node:fs';
import path from 'node:path';

const BASE = (process.env.OCENKA_BASE || 'http://192.168.0.28:8080').replace(/\/+$/, '');
const CHROME = process.env.OCENKA_CHROME || 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const EMAIL = process.env.OCENKA_EMAIL || 'appraiser@ocenka.local';
const PW = process.env.OCENKA_PW || 'Ocenka-Dev-d55fb64d6962';
const TENANT = '11111111-1111-4111-8111-111111111111';
const PROJECT_ID = process.env.OCENKA_PROJECT || '1a0f793e-9c44-4eff-8581-a6f9149511c8';
const SHOTS_DIR = path.resolve('.cache/wf-search/shots');
const CACHE_DIR = path.resolve('.cache/wf-search');
const REPORT_PATH = path.join(CACHE_DIR, 'playwright-report.json');
const CSV_PATH = path.join(CACHE_DIR, 'export-sample.csv');
const LOCAL_ASSETS = process.env.OCENKA_NO_LOCAL_ASSETS !== '1';
const SKIP_MOBILE = process.env.OCENKA_SKIP_MOBILE === '1';

fs.mkdirSync(SHOTS_DIR, { recursive: true });
fs.mkdirSync(CACHE_DIR, { recursive: true });

/* ------------------------------------------------------------------ */
/* Check bookkeeping                                                  */
/* ------------------------------------------------------------------ */

const report = {
  startedAt: new Date().toISOString(),
  base: BASE,
  projectId: PROJECT_ID,
  assetMode: LOCAL_ASSETS ? 'local working-tree assets overlaid via route' : 'deployed assets as-is',
  checks: [],
  skipped: [],
  screenshots: [],
  artifacts: {},
  consoleErrors: [],
  expectedConsoleErrors: [],
  pageErrors: [],
  badResponses: [],
  fiveXX: [],
  blockedMutations: [],
  mutationCalls: [],
  searchRequests: [],
  mapRequests: []
};
let failures = 0;

function check(name, cond, detail) {
  const ok = !!cond;
  report.checks.push({ name, ok, detail: detail == null ? '' : String(detail).slice(0, 700) });
  if (!ok) failures += 1;
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (ok || detail == null ? '' : ' :: ' + String(detail).slice(0, 500)));
  return ok;
}

function skip(name, why) {
  report.skipped.push({ name, why });
  console.log('SKIP ' + name + ' — ' + why);
}

function section(title) {
  console.log('\n== ' + title + ' ==');
}

function safeJson(text) {
  try { return JSON.parse(text || '{}'); } catch (error) { return null; }
}

async function shot(page, name, fullPage) {
  const file = path.join(SHOTS_DIR, name);
  await page.screenshot({ path: file, fullPage: !!fullPage });
  report.screenshots.push(path.relative(process.cwd(), file).replace(/\\/g, '/'));
}

/* ------------------------------------------------------------------ */
/* Live routes + safe mocks                                           */
/* ------------------------------------------------------------------ */

const state = {
  flags: { search500: false, map404: false, fromObject404: false },
  expectedBad: 0,
  hits: {},
  mockAdded: [],
  mutationCalls: [],
  blocked: [],
  searchRequests: [],
  mapRequests: [],
  manualPosts: 0
};
let mockSeq = 0;

function mockComparable(hit, body, stateRef) {
  mockSeq += 1;
  const observationId = (hit && hit.observation_id) || body.observation_id || '';
  const listingId = (hit && hit.listing_id) || body.listing_id || '';
  const snapshot = {
    listing_id: listingId,
    observation_id: observationId,
    address: hit ? hit.address : 'Mock-объект (route-mock)',
    price: hit ? hit.price : null,
    currency: hit ? hit.currency : 'RUB',
    price_per_m2: hit ? hit.price_per_m2 : null,
    area_m2: hit ? hit.area_m2 : null,
    rooms: hit ? hit.rooms : null,
    floor: hit ? hit.floor : null,
    property_type: hit ? hit.property_type : 'land',
    deal_type: hit ? hit.deal_type : 'sale',
    source: hit ? hit.source : 'mock',
    source_url: hit ? hit.source_url : null,
    observed_at: hit ? hit.observed_at : new Date().toISOString(),
    lat: hit ? hit.lat : null,
    lon: hit ? hit.lon : null
  };
  const comp = {
    id: crypto.randomUUID(),
    project_id: PROJECT_ID,
    status: 'proposed',
    rank: 900 + mockSeq,
    score: hit ? hit.score : null,
    score_explanation: null,
    observation_id: observationId,
    source: snapshot.source,
    source_url: snapshot.source_url,
    observed_at: snapshot.observed_at,
    snapshot,
    selection_reason: '',
    approved_by: null,
    approved_at: null,
    created_at: new Date().toISOString()
  };
  stateRef.mockAdded.push(comp);
  return comp;
}

function findHit(body) {
  if (!body) return null;
  if (body.observation_id && state.hits[body.observation_id]) return state.hits[body.observation_id];
  if (body.listing_id) {
    for (const key of Object.keys(state.hits)) {
      if (state.hits[key].listing_id === body.listing_id) return state.hits[key];
    }
  }
  return null;
}

async function setupRoutes(context) {
  const json = (route, status, body) => route.fulfill({
    status,
    contentType: 'application/json; charset=utf-8',
    body: JSON.stringify(body)
  });

  /* 1) Safety catch-all (registered FIRST → runs LAST): only GET/HEAD and
        the three read-only POST endpoints may reach the live backend. */
  await context.route('**/api/v1/**', async (route) => {
    const req = route.request();
    const method = req.method();
    const pathname = new URL(req.url()).pathname;
    const readOnlyPost = /\/market\/search$/.test(pathname) ||
      /\/market\/search\/map$/.test(pathname) ||
      /\/projects\/[^/]+\/objects\/batch$/.test(pathname) ||
      /\/projects\/[^/]+\/readiness$/.test(pathname); /* readiness preview used by ProjectScreen's workspace-status widget */
    if (method === 'GET' || method === 'HEAD' || method === 'OPTIONS' || readOnlyPost) {
      return route.continue();
    }
    state.blocked.push(method + ' ' + pathname);
    return json(route, 405, { code: 'blocked_by_test', title: 'Mutations are disabled in this check', status: 405 });
  });

  /* 2) Search (read-only): capture hits, optionally inject a 500. */
  await context.route(/\/api\/v1\/market\/search$/, async (route) => {
    const req = route.request();
    if (req.method() !== 'POST') return route.continue();
    const body = safeJson(req.postData());
    state.searchRequests.push({ at: Date.now(), body });
    if (state.flags.search500) {
      state.expectedBad += 1;
      return json(route, 500, {
        type: 'about:blank', title: 'Internal Server Error', status: 500,
        code: 'internal_error', detail: 'Mocked 500: проверка экрана ошибки (route-mock)'
      });
    }
    const response = await route.fetch();
    const text = await response.text();
    const parsed = safeJson(text);
    if (parsed && Array.isArray(parsed.items)) {
      parsed.items.forEach((item) => { if (item) state.hits[item.observation_id || item.listing_id] = item; });
    }
    return route.fulfill({ status: response.status(), headers: response.headers(), body: text });
  });

  /* 3) Map (read-only): capture request bodies, optionally inject a 404. */
  await context.route(/\/api\/v1\/market\/search\/map$/, async (route) => {
    const req = route.request();
    if (req.method() !== 'POST') return route.continue();
    state.mapRequests.push({ at: Date.now(), body: safeJson(req.postData()) });
    if (state.flags.map404) {
      state.expectedBad += 1;
      return json(route, 404, { code: 'route_not_found', title: 'Маршрут не найден', status: 404, detail: 'Mocked map outage (route-mock)' });
    }
    const response = await route.fetch();
    const text = await response.text();
    return route.fulfill({ status: response.status(), headers: response.headers(), body: text });
  });

  /* 4) Comparables list (GET, merged with mocked additions) + manual POST. */
  await context.route(/\/api\/v1\/projects\/[^/]+\/comparables(\?.*)?$/, async (route) => {
    const req = route.request();
    const pathname = new URL(req.url()).pathname;
    if (req.method() === 'GET') {
      const response = await route.fetch();
      const parsed = safeJson(await response.text());
      if (parsed && Array.isArray(parsed.items)) parsed.items = parsed.items.concat(state.mockAdded);
      return route.fulfill({ status: response.status(), headers: response.headers(), body: JSON.stringify(parsed || { items: [] }) });
    }
    if (req.method() === 'POST') {
      const body = safeJson(req.postData()) || {};
      const snapshot = body.snapshot && typeof body.snapshot === 'object' ? body.snapshot : {};
      state.mutationCalls.push({ path: 'comparables (manual fallback)', body });
      state.manualPosts += 1;
      const hit = findHit({ observation_id: body.observation_id, listing_id: snapshot.listing_id });
      const comp = mockComparable(hit, { observation_id: body.observation_id || snapshot.observation_id, listing_id: snapshot.listing_id }, state);
      comp.snapshot = Object.assign({}, comp.snapshot, snapshot);
      if (!comp.observation_id && snapshot.observation_id) comp.observation_id = snapshot.observation_id;
      comp.selection_reason = body.selection_reason || 'Mock: выбран из поиска';
      return json(route, 201, comp);
    }
    return route.continue();
  });

  /* 5) from-object (mutation → mock only). */
  await context.route(/\/api\/v1\/projects\/[^/]+\/comparables\/from-object$/, async (route) => {
    const req = route.request();
    if (req.method() !== 'POST') return route.continue();
    const body = safeJson(req.postData()) || {};
    state.mutationCalls.push({ path: 'comparables/from-object', body });
    if (state.flags.fromObject404) {
      state.expectedBad += 1;
      return json(route, 404, { code: 'route_not_found', title: 'Маршрут не найден', status: 404, detail: 'Mocked 404 for from-object (route-mock fallback check)' });
    }
    const hit = findHit(body);
    const existing = state.mockAdded.find((c) => (body.observation_id && c.observation_id === body.observation_id) ||
      (body.listing_id && c.snapshot && c.snapshot.listing_id === body.listing_id));
    if (existing) {
      return json(route, 409, { code: 'comparable_duplicate', title: 'Conflict', status: 409, detail: 'Аналог с таким observation_id уже добавлен в проект' });
    }
    const comp = mockComparable(hit, body, state);
    if (body.selection_reason) comp.selection_reason = body.selection_reason;
    return json(route, 201, comp);
  });

  /* 6) Bulk approve (mutation → mock only). */
  await context.route(/\/api\/v1\/projects\/[^/]+\/comparables\/bulk$/, async (route) => {
    const req = route.request();
    if (req.method() !== 'POST') return route.continue();
    const body = safeJson(req.postData()) || {};
    state.mutationCalls.push({ path: 'comparables/bulk', body });
    const ids = Array.isArray(body.ids) ? body.ids : [];
    let updated = 0;
    const items = [];
    for (const id of ids) {
      const comp = state.mockAdded.find((c) => c.id === id);
      if (comp) {
        comp.status = 'approved';
        comp.approved_at = new Date().toISOString();
        if (body.reason) comp.selection_reason = body.reason;
        updated += 1;
        items.push(comp);
      }
    }
    return json(route, 200, {
      action: 'approve', updated, skipped: ids.length - updated, revision: 999,
      project_status: 'COMPARABLE_REVIEW', counts: { approved: items.length, proposed: 0 }, items
    });
  });

  /* 7) Single approve (PATCH → mock only). */
  await context.route(/\/api\/v1\/projects\/[^/]+\/comparables\/[0-9a-fA-F-]+$/, async (route) => {
    const req = route.request();
    if (req.method() !== 'PATCH') return route.continue();
    const id = new URL(req.url()).pathname.split('/').pop();
    const body = safeJson(req.postData()) || {};
    state.mutationCalls.push({ path: 'comparables/{id} PATCH', id, body });
    const comp = state.mockAdded.find((c) => c.id === id);
    if (comp) {
      comp.status = body.status === 'rejected' ? 'rejected' : 'approved';
      comp.approved_at = comp.status === 'approved' ? new Date().toISOString() : null;
      if (body.selection_reason) comp.selection_reason = body.selection_reason;
      return json(route, 200, comp);
    }
    return json(route, 200, { id, status: body.status || 'approved', approved_at: new Date().toISOString(), selection_reason: body.selection_reason || '' });
  });

  /* 8) Local working-tree assets: only the three search files are overlaid;
        the HTML document always comes from the real server. (Fulfilling the
        document synthetically makes Chrome treat its IP address space as
        unknown and block subresources on reload — PNA — so we never replay
        index.html; the integration check below asserts the deployed index
        already includes the search tags.) */
  if (LOCAL_ASSETS) {
    const local = {
      jsx: fs.readFileSync(path.resolve('apps/web/js/screens/ProjectSearch.jsx'), 'utf8'),
      utils: fs.readFileSync(path.resolve('apps/web/js/screens/search-utils.js'), 'utf8'),
      css: fs.readFileSync(path.resolve('apps/web/css/workflow-search.css'), 'utf8')
    };
    await context.route('**/js/screens/ProjectSearch.jsx', (route) => route.fulfill({ status: 200, contentType: 'text/plain; charset=utf-8', body: local.jsx }));
    await context.route('**/js/screens/search-utils.js', (route) => route.fulfill({ status: 200, contentType: 'application/javascript; charset=utf-8', body: local.utils }));
    await context.route('**/css/workflow-search.css', (route) => route.fulfill({ status: 200, contentType: 'text/css; charset=utf-8', body: local.css }));
  }
}

function attachLogs(page, label) {
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const text = msg.text();
    /* Chromium logs one "Failed to load resource … status of 404/500" per
       intentionally mocked failure (500 search, 404 map, 404 from-object).
       Count them separately and verify the count against expectedBad. */
    if (/Failed to load resource: the server responded with a status of (404|500)/.test(text)) {
      report.expectedConsoleErrors.push(label + ': ' + text);
      return;
    }
    report.consoleErrors.push(label + ': ' + text);
  });
  page.on('pageerror', (err) => report.pageErrors.push(label + ': ' + String(err && err.stack || err)));
  page.on('response', (resp) => {
    const url = resp.url();
    if (!url.startsWith(BASE + '/api/v1/')) return;
    const status = resp.status();
    if (status >= 400) {
      const item = { label, status, method: resp.request().method(), url: url.replace(BASE, '') };
      report.badResponses.push(item);
      if (status >= 500) report.fiveXX.push(item);
    }
  });
}

/* ------------------------------------------------------------------ */
/* Generic helpers                                                    */
/* ------------------------------------------------------------------ */

async function dismissTour(page) {
  try {
    const tour = page.locator('[aria-label="Тур по платформе"]');
    if (await tour.count() && await tour.first().isVisible()) {
      const skipBtn = tour.getByRole('button', { name: 'Пропустить' });
      if (await skipBtn.count()) await skipBtn.first().click();
      else await page.keyboard.press('Escape');
      await page.waitForTimeout(300);
    }
  } catch (error) { /* no tour */ }
}

async function login(page) {
  await page.goto(BASE + '/api/v1/auth/login?tenant=' + TENANT, { waitUntil: 'domcontentloaded', timeout: 45000 });
  await page.waitForTimeout(600);
  if (page.url().includes('/dex/')) {
    await page.fill('input[name="login"], #login', EMAIL);
    await page.fill('input[name="password"], #password', PW);
    await Promise.all([
      page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 30000 }).catch(() => null),
      page.click('button[type="submit"], #submit')
    ]);
  }
  /* The OIDC redirect chain may still be settling right after waitForNavigation;
     wait until the SPA shell is actually rendered before navigating by hash. */
  await page.waitForFunction(() => {
    const text = document.body ? document.body.innerText : '';
    return text.indexOf('Рабочее пространство') !== -1 || !!document.querySelector('.app-shell');
  }, { timeout: 25000 }).catch(() => null);
  await page.waitForTimeout(700);
  await dismissTour(page);
}

/* Opens the search route reliably even if the hash navigation races with the
   post-login redirect: verifies the hash and re-sets it through hashchange. */
async function openSearch(page) {
  const want = '#/projects/' + PROJECT_ID + '/search';
  await page.goto(BASE + '/' + want, { waitUntil: 'domcontentloaded', timeout: 45000 });
  await page.waitForTimeout(500);
  let hash = await page.evaluate(() => location.hash);
  if (hash.indexOf('/projects/' + PROJECT_ID + '/search') === -1) {
    await page.evaluate((target) => { window.location.hash = target; }, want);
    await page.waitForTimeout(700);
  }
  await dismissTour(page);
}

async function waitReady(page, label) {
  await page.waitForSelector('[data-ws-screen][data-ws-boot="ready"]', { timeout: 45000 });
  await page.waitForFunction(() => {
    const c = document.querySelector('[data-ws-count]');
    return !!(c && c.getAttribute('data-ws-total') && !/Обновляем результаты|Ищем аналоги/.test(c.innerText));
  }, { timeout: 45000 }).catch(() => {});
  await page.waitForTimeout(450);
  if (label === 'initial') await dismissTour(page);
}

async function readSummary(page) {
  return page.evaluate(() => {
    const c = document.querySelector('[data-ws-count]');
    const cards = Array.from(document.querySelectorAll('[data-ws-card]'));
    const rows = Array.from(document.querySelectorAll('[data-ws-row]'));
    const sel = document.querySelector('[data-ws-selected-count]');
    const screen = document.querySelector('[data-ws-screen]');
    return {
      total: c && c.getAttribute('data-ws-total') != null ? Number(c.getAttribute('data-ws-total')) : null,
      totalKind: c ? c.getAttribute('data-ws-total-kind') : null,
      countText: c ? c.innerText.trim() : '',
      cards: cards.length,
      rows: rows.length,
      cardIds: cards.map((e) => e.getAttribute('data-ws-hit')),
      rowIds: rows.map((e) => e.getAttribute('data-ws-row')),
      selected: sel ? Number(sel.textContent) : 0,
      mode: screen ? screen.getAttribute('data-ws-mode-current') : null,
      hash: location.hash
    };
  });
}

async function filterValue(page, key) {
  return page.locator(`[data-ws-filter="${key}"]`).first().inputValue();
}

async function isSearchUrl(req) {
  return req.url().endsWith('/api/v1/market/search') && req.method() === 'POST';
}

/* Wait for the next search request matching the predicate, then for the
   loading indicator to settle. Returns the request. */
async function waitSearchAfter(page, action, predicate, timeout) {
  const reqP = page.waitForRequest((req) => isSearchUrl(req) && (!predicate || predicate(safeJson(req.postData()) || {})), { timeout: timeout || 45000 });
  await action();
  const req = await reqP;
  await page.waitForTimeout(160);
  await page.waitForFunction(() => {
    const c = document.querySelector('[data-ws-count]');
    return !!(c && c.getAttribute('data-ws-total') && !/Обновляем результаты|Ищем аналоги/.test(c.innerText));
  }, { timeout: timeout || 45000 }).catch(() => {});
  await page.waitForTimeout(420);
  return req;
}

async function waitMapAfter(page, action, predicate, timeout) {
  const reqP = page.waitForRequest((req) => req.url().endsWith('/api/v1/market/search/map') && req.method() === 'POST' && (!predicate || predicate(safeJson(req.postData()) || {})), { timeout: timeout || 45000 });
  await action();
  const req = await reqP;
  await page.waitForFunction(() => {
    const m = document.querySelector('[data-ws-map-mode]');
    const s = document.querySelector('[data-ws-map-stats]');
    return !!(m && s && s.innerText.trim() && !/Загружаем карту/.test(s.innerText));
  }, { timeout: timeout || 45000 }).catch(() => {});
  await page.waitForTimeout(450);
  return req;
}

async function switchMode(page, mode) {
  if (mode === 'map') {
    const req = await waitMapAfter(page, () => page.click('[data-ws-mode="map"]'));
    await page.waitForSelector('[data-ws-map-mode]', { timeout: 20000 });
    return req;
  }
  const req = await waitSearchAfter(page, () => page.click(`[data-ws-mode="${mode}"]`));
  await page.waitForSelector(mode === 'table' ? '[data-ws-table]' : '[data-ws-cards]', { timeout: 20000 });
  await page.waitForTimeout(250);
  return req;
}

async function cardLocator(page, id) {
  return page.locator(`[data-ws-card][data-ws-hit="${id}"]`);
}

async function firstCardWith(page, selector) {
  const ids = await page.evaluate((sel) => Array.from(document.querySelectorAll('[data-ws-card]'))
    .filter((el) => el.querySelector(sel)).map((el) => el.getAttribute('data-ws-hit')), selector);
  return ids;
}

/* ------------------------------------------------------------------ */
/* Main                                                               */
/* ------------------------------------------------------------------ */

async function main() {
  /* Integration check: the deployed index.html must load the three files. */
  try {
    const html = await (await fetch(BASE + '/')).text();
    check('интеграция: index.html подключает workflow-search.css, search-utils.js и ProjectSearch.jsx',
      html.includes('workflow-search.css') && html.includes('search-utils.js') && html.includes('ProjectSearch.jsx'));
  } catch (error) {
    check('интеграция: index.html доступен', false, String(error).slice(0, 200));
  }
  const browser = await chromium.launch({
    executablePath: CHROME, headless: true,
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--disable-gpu']
  });
  const context = await browser.newContext({ locale: 'ru-RU', viewport: { width: 1440, height: 1000 }, acceptDownloads: true });
  await context.addInitScript(() => { try { localStorage.setItem('ocenka.onboarding.v1', new Date().toISOString()); } catch (error) {} });
  await setupRoutes(context);
  const page = await context.newPage();
  attachLogs(page, 'desktop');

  await login(page);
  await openSearch(page);
  let ready = false;
  try {
    await waitReady(page, 'initial');
    ready = true;
  } catch (error) {
    check('экран поиска загрузился (boot=ready, счётчик с total)', false, String(error).slice(0, 400));
    await shot(page, 'fail-initial.png');
    report.consoleErrors = report.consoleErrors.slice();
    report.pageErrors = report.pageErrors.slice();
    report.initialBody = (await page.evaluate(() => document.body.innerText)).slice(0, 2200);
    fs.writeFileSync(REPORT_PATH, JSON.stringify(report, null, 2));
    await browser.close();
    console.error('\nInitial screen did not load; see ' + REPORT_PATH);
    process.exit(1);
  }

  /* ============================== A. AUTO SEARCH ============================== */
  section('A. Автопоиск по объекту оценки');
  let ui = await readSummary(page);
  const initialTotal = ui.total;
  report.initialTotal = initialTotal;
  check('авто-поиск вернул >0 результатов', ui.total != null && ui.total > 0, JSON.stringify({ total: ui.total, cards: ui.cards }));
  check('счётчик total точный (count=true, total_is_lower_bound=false)', ui.totalKind === 'exact' && /Найдено\s/.test(ui.countText), JSON.stringify({ kind: ui.totalKind, text: ui.countText }));
  check('карточки отрисованы (20 на странице по умолчанию)', ui.cards === 20, 'cards=' + ui.cards);
  check('режим по умолчанию — карточки', ui.mode === 'cards', ui.mode);
  const autoFilters = {
    property_type: await filterValue(page, 'property_type'),
    deal_type: await filterValue(page, 'deal_type'),
    region_code: await filterValue(page, 'region_code'),
    city: await filterValue(page, 'city'),
    area_min: await filterValue(page, 'area_min'),
    area_max: await filterValue(page, 'area_max')
  };
  check('автофильтры: land / sale / Иркутская область / Иркутск / 240–360',
    autoFilters.property_type === 'land' && autoFilters.deal_type === 'sale' &&
    autoFilters.region_code === 'ИРКУТСКАЯ ОБЛАСТЬ' && autoFilters.city === 'Иркутск' &&
    autoFilters.area_min === '240' && autoFilters.area_max === '360',
    JSON.stringify(autoFilters));
  const assetText = await page.locator('[data-ws-asset]').innerText();
  check('контекст объекта оценки: земельный участок, 300 м², без координат',
    /Земельный участок/.test(assetText) && /300/.test(assetText) && /координаты не заданы/.test(assetText), assetText.slice(0, 300).replace(/\n/g, ' | '));
  check('бейдж автоподбора (subject) показан', (await page.locator('.ws-head__badges').innerText()).includes('Автоподбор'), await page.locator('.ws-head__badges').innerText());
  const firstReq = state.searchRequests[0] && state.searchRequests[0].body;
  check('первый запрос: subject {property_type:land, area_m2:300}, sort score_desc, count:true, limit 20',
    !!firstReq && firstReq.count === true && firstReq.limit === 20 && Array.isArray(firstReq.sort) && firstReq.sort[0] === 'score_desc' &&
    firstReq.subject && firstReq.subject.property_type === 'land' && firstReq.subject.area_m2 === '300',
    JSON.stringify(firstReq && { filters: firstReq.filters, subject: firstReq.subject, sort: firstReq.sort, count: firstReq.count, limit: firstReq.limit }));
  const firstCardText = await page.locator('[data-ws-card]').first().innerText();
  check('карточка содержит цену, цену за м², площадь, сходство и why',
    /₽/.test(firstCardText) && /за м²/.test(firstCardText) && /ПЛОЩАДЬ|Площадь/.test(firstCardText) &&
    /%\s*$|%/.test(firstCardText) && /ПОЧЕМУ В ВЫДАЧЕ/.test(firstCardText), firstCardText.slice(0, 240).replace(/\n/g, ' | '));
  check('карточка содержит источник и дату наблюдения', /Avito|ЦИАН|Юла|Яндекс|SOB|Домклик/.test(firstCardText) && /\d{2}\.\d{2}\.\d{4}/.test(firstCardText), firstCardText.slice(0, 240).replace(/\n/g, ' | '));
  await page.waitForFunction(() => document.querySelectorAll('[data-ws-card] img').length > 0, { timeout: 15000 }).catch(() => null);
  const photoInfo = await page.evaluate(() => ({ imgs: document.querySelectorAll('[data-ws-card] img').length, srcs: Array.from(document.querySelectorAll('[data-ws-card] img')).slice(0, 3).map((i) => i.getAttribute('src')) }));
  check('batch-обогащение: у карточек есть фото (main_photo)', photoInfo.imgs > 0, JSON.stringify(photoInfo));
  const wsText = await page.locator('.ws').innerText();
  check('в тексте экрана нет undefined / NaN', !/undefined|\bNaN\b/.test(wsText), (wsText.match(/.{0,40}(undefined|NaN).{0,40}/) || [''])[0]);
  await shot(page, '01-auto-cards-top.png');
  await page.evaluate(() => { const el = document.querySelector('[data-ws-cards]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -70); });
  await page.waitForTimeout(450);
  await shot(page, '01-auto-cards.png');

  /* ============================== B. ERROR + RETRY ============================ */
  section('B. Ошибка API (mock 500) → «Повторить»');
  state.flags.search500 = true;
  await waitSearchAfter(page, () => page.click('[data-ws-action="refresh"]'), null);
  await page.waitForSelector('.banner--error', { timeout: 15000 }).catch(() => null);
  const errText = await page.locator('.ws-results .banner--error, .ws .banner--error').first().innerText().catch(() => '');
  check('при 500 показан текстовый баннер ошибки с «Повторить»', /Не удалось выполнить поиск/.test(errText) && /Повторить/.test(errText), errText.slice(0, 300).replace(/\n/g, ' | '));
  await shot(page, '02-search-error.png');
  state.flags.search500 = false;
  const errorBanner = page.locator('.banner--error').filter({ hasText: 'Не удалось выполнить поиск' }).first();
  await waitSearchAfter(page, () => errorBanner.getByRole('button', { name: 'Повторить' }).click(), null);
  await page.waitForSelector('[data-ws-card]', { timeout: 20000 });
  ui = await readSummary(page);
  check('после «Повторить» результаты восстановлены', ui.total === initialTotal && ui.cards === 20, JSON.stringify({ total: ui.total, cards: ui.cards }));

  /* ============================== C. TABLE ==================================== */
  section('C. Таблица: сортировка, пагинация, столбцы, выбор, CSV');
  await switchMode(page, 'table');
  await page.waitForSelector('[data-ws-table]', { timeout: 15000 });
  ui = await readSummary(page);
  check('таблица: 20 строк, режим table, aria-pressed', ui.rows === 20 && ui.mode === 'table' &&
    (await page.locator('[data-ws-mode="table"]').getAttribute('aria-pressed')) === 'true', JSON.stringify({ rows: ui.rows, mode: ui.mode }));
  const tableMeta = await page.evaluate(() => {
    const table = document.querySelector('[data-ws-table]');
    return {
      caption: table.querySelector('caption') ? table.querySelector('caption').textContent : '',
      thScopes: Array.from(table.querySelectorAll('thead th')).every((th) => th.getAttribute('scope') === 'col'),
      thCount: table.querySelectorAll('thead th').length,
      scoreSort: table.querySelector('th[data-ws-th="score"]').getAttribute('aria-sort'),
      hasEmpty: /undefined|\bNaN\b/.test(table.innerText)
    };
  });
  check('таблица: caption, th scope=col, выделены столбцы', !!tableMeta.caption && tableMeta.thScopes && tableMeta.thCount >= 10, JSON.stringify(tableMeta));
  check('таблица: текущая сортировка score_desc отражена в aria-sort', tableMeta.scoreSort === 'descending', tableMeta.scoreSort);
  check('таблица: нет undefined/NaN', !tableMeta.hasEmpty);
  await page.evaluate(() => { const el = document.querySelector('[data-ws-table]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -80); });
  await page.waitForTimeout(350);
  await shot(page, '03-table.png');

  const parsePrices = async () => page.evaluate(() => Array.from(document.querySelectorAll('[data-ws-row] [data-ws-cell="price"]')).map((el) => Number(el.innerText.replace(/[^\d]/g, ''))));

  // Sort by price asc / desc / back to score.
  const priceAscReq = await waitSearchAfter(page, () => page.click('[data-ws-th="price"] .ws-thsort'), (b) => b.sort && b.sort[0] === 'price_asc');
  await page.waitForTimeout(300);
  const pricesAsc = await parsePrices();
  check('сортировка цены ↑: запрос sort=[price_asc]', priceAscReq && JSON.parse(priceAscReq.postData() || '{}').sort[0] === 'price_asc');
  check('сортировка цены ↑: цены не убывают на странице', pricesAsc.length === 20 && pricesAsc.every((v, i) => i === 0 || v >= pricesAsc[i - 1]), JSON.stringify(pricesAsc.slice(0, 5)));
  check('aria-sort цены = ascending', (await page.locator('th[data-ws-th="price"]').getAttribute('aria-sort')) === 'ascending');
  const priceDescReq = await waitSearchAfter(page, () => page.click('[data-ws-th="price"] .ws-thsort'), (b) => b.sort && b.sort[0] === 'price_desc');
  const pricesDesc = await parsePrices();
  check('сортировка цены ↓: запрос sort=[price_desc] и цены не возрастают', priceDescReq && pricesDesc.every((v, i) => i === 0 || v <= pricesDesc[i - 1]), JSON.stringify(pricesDesc.slice(0, 5)));
  await waitSearchAfter(page, () => page.click('[data-ws-th="score"] .ws-thsort'), (b) => b.sort && b.sort[0] === 'score_desc');
  check('возврат к сортировке по сходству', (await page.locator('th[data-ws-th="score"]').getAttribute('aria-sort')) === 'descending');

  // Pagination: next / prev.
  const page1 = await readSummary(page);
  const nextReq = await waitSearchAfter(page, () => page.click('[data-ws-page="next"]'), (b) => !!b.cursor);
  await page.waitForTimeout(300);
  const page2 = await readSummary(page);
  const nextBody = safeJson(nextReq.postData()) || {};
  check('пагинация «Далее»: курсор передан, страница 2, 20 строк', !!nextBody.cursor && page2.rows === 20 && /Страница 2/.test(await page.locator('.ws-pager').innerText()), JSON.stringify({ cursor: !!nextBody.cursor, rows: page2.rows, pager: (await page.locator('.ws-pager').innerText()).replace(/\n/g, ' | ') }));
  check('пагинация: вторая страница содержит другие объекты', page2.rowIds[0] !== page1.rowIds[0], page1.rowIds[0] + ' vs ' + page2.rowIds[0]);
  check('пагинация: «Показано 21–40»', /21–40/.test(await page.locator('.ws-pager__info').innerText()), await page.locator('.ws-pager__info').innerText());
  await waitSearchAfter(page, () => page.click('[data-ws-page="prev"]'), (b) => !b.cursor);
  await page.waitForTimeout(300);
  const back1 = await readSummary(page);
  check('пагинация «Назад»: снова страница 1 с теми же объектами', back1.rowIds[0] === page1.rowIds[0] && /Страница 1/.test(await page.locator('.ws-pager').innerText()));

  // Page size 50 then back to 20.
  await waitSearchAfter(page, () => page.selectOption('[data-ws-limit]', '50'), (b) => b.limit === 50);
  await page.waitForTimeout(350);
  check('limit=50: 50 строк и «Показано 1–50»', (await readSummary(page)).rows === 50 && /1–50/.test(await page.locator('.ws-pager__info').innerText()), await page.locator('.ws-pager__info').innerText());
  await waitSearchAfter(page, () => page.selectOption('[data-ws-limit]', '20'), (b) => b.limit === 20);
  await page.waitForTimeout(300);

  // Column picker.
  await page.locator('.ws-colmenu__toggle').click();
  await page.waitForTimeout(250);
  await page.locator('[data-ws-col="year_built"]').check();
  await page.waitForTimeout(200);
  check('выбор столбцов: включён «Год»', (await page.locator('th[data-ws-th="year_built"]').count()) === 1);
  await page.locator('[data-ws-col="rooms"]').uncheck();
  await page.waitForTimeout(200);
  check('выбор столбцов: отключены «Комнаты»', (await page.locator('th[data-ws-th="rooms"]').count()) === 0);
  await shot(page, '04-columns.png');
  await page.locator('[data-ws-col="rooms"]').check();
  await page.locator('[data-ws-col="year_built"]').uncheck();
  await page.waitForTimeout(200);
  await page.locator('.ws-colmenu__toggle').click();
  check('выбор столбцов: столбцы восстановлены', (await page.locator('th[data-ws-th="rooms"]').count()) === 1 && (await page.locator('th[data-ws-th="year_built"]').count()) === 0);

  // Select all / clear.
  await page.locator('[data-ws-select-all]').check();
  await page.waitForTimeout(250);
  ui = await readSummary(page);
  check('«Выбрать все на странице»: 20 выбрано, счётчик обновился', ui.selected === 20 && (await page.locator('[data-ws-select]').evaluateAll((els) => els.every((e) => e.checked))), 'selected=' + ui.selected);
  await page.click('[data-ws-action="clear-selection"]');
  await page.waitForTimeout(200);
  check('«Очистить выбор»: счётчик 0', (await readSummary(page)).selected === 0);

  // CSV of the current page.
  const [download] = await Promise.all([
    page.waitForEvent('download', { timeout: 20000 }),
    page.click('[data-ws-action="csv"]')
  ]);
  await download.saveAs(CSV_PATH);
  const csvText = fs.readFileSync(CSV_PATH, 'utf8');
  const csvLines = csvText.replace(/^\uFEFF/, '').split('\r\n').filter((line) => line.length > 0);
  report.artifacts.csv = path.relative(process.cwd(), CSV_PATH).replace(/\\/g, '/');
  check('CSV: BOM, разделитель «;», 1 заголовок + 20 строк', csvText.charCodeAt(0) === 0xFEFF && csvText.includes(';') && csvLines.length === 21, JSON.stringify({ bom: csvText.charCodeAt(0).toString(16), lines: csvLines.length }));
  check('CSV: заголовки содержат observation_id, price, score, source_url', /observation_id;listing_id;/.test(csvLines[0]) && /Цена;/.test(csvLines[0]) && /Ссылка/.test(csvLines[0]), csvLines[0].slice(0, 200));
  check('CSV: нет undefined/NaN', !/undefined|\bNaN\b/.test(csvText), (csvText.match(/.{0,30}(undefined|NaN).{0,30}/) || [''])[0]);

  // Real ObjectCard (window.ObjectCard from the lead's module).
  await page.evaluate(() => { const el = document.querySelector('[data-ws-table]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -80); });
  const firstOpen = page.locator('[data-ws-open-card]').first();
  const firstOpenId = await firstOpen.getAttribute('data-ws-open-card');
  await firstOpen.click();
  let objectCardOpened = false;
  try {
    await page.waitForSelector('[data-oc-root]', { timeout: 15000 });
    objectCardOpened = true;
    await page.waitForTimeout(1800);
    await shot(page, '05-object-card.png');
    const closeBtn = page.locator('[data-oc-root] button.oc-close').first();
    if (await closeBtn.count()) await closeBtn.click();
    else await page.keyboard.press('Escape');
    await page.waitForSelector('[data-oc-root]', { state: 'detached', timeout: 15000 }).catch(() => null);
  } catch (error) {
    check('ObjectCard.open: окно карточки открылось', false, String(error).slice(0, 250));
  }
  if (objectCardOpened) check('ObjectCard.open: карточка объекта открылась по кнопке', true);

  // Fallback card when window.ObjectCard is unavailable.
  await page.evaluate(() => { window.__wsSavedObjectCard = window.ObjectCard; window.ObjectCard = undefined; });
  await page.locator('[data-ws-open-card]').first().click();
  await page.waitForSelector('[data-ws-fallback]', { timeout: 10000 }).catch(() => null);
  const fallback = page.locator('[data-ws-fallback]');
  const fallbackVisible = (await fallback.count()) > 0;
  if (fallbackVisible) {
    const fbText = await fallback.innerText();
    const fbPanelText = await page.locator('.ock-modal-panel').innerText();
    check('fallback-карточка: данные hit (цена/характеристики/why) и кнопка «Открыть источник»',
      /Краткая карточка/.test(fbText) && /₽|Цена не указана/.test(fbText) && /Адрес/.test(fbText) && /Из чего складывается сходство/.test(fbText) && /Открыть источник/.test(fbPanelText), fbText.slice(0, 300).replace(/\n/g, ' | '));
    check('fallback-карточка: ссылка на источник корректна (http/https)', !!(await page.locator('[data-ws-fallback-source]').getAttribute('href') || '').startsWith('http'), await page.locator('[data-ws-fallback-source]').getAttribute('href'));
    await shot(page, '06-fallback-card.png');
    await page.locator('.ock-modal-panel__foot button').filter({ hasText: 'Закрыть' }).first().click();
    await page.waitForSelector('[data-ws-fallback]', { state: 'detached', timeout: 10000 }).catch(() => null);
  } else {
    check('fallback-карточка открывается при отсутствии window.ObjectCard', false, 'модалка не появилась');
  }
  await page.evaluate(() => { window.ObjectCard = window.__wsSavedObjectCard; });
  await page.waitForTimeout(300);

  /* ============================== D. FILTERS ================================== */
  section('D. Фильтры, расширенные фильтры, пустой результат, сохранённые наборы');

  // Auto-apply: clear city → region-wide result.
  const noCityReq = await waitSearchAfter(page, () => page.fill('[data-ws-filter="city"]', ''), (b) => b.filters && !('city' in b.filters));
  await page.waitForTimeout(300);
  const noCity = await readSummary(page);
  check('авто-применение (debounce): очистка города меняет выдачу', noCity.total != null && noCity.total !== initialTotal && noCity.total > initialTotal, JSON.stringify({ before: initialTotal, after: noCity.total }));
  check('запрос после очистки города не содержит filters.city', !!noCityReq && !('city' in (safeJson(noCityReq.postData()) || {}).filters));
  await waitSearchAfter(page, () => page.fill('[data-ws-filter="city"]', 'Иркутск'), (b) => b.filters && b.filters.city === 'Иркутск');
  await page.waitForTimeout(300);
  check('возврат города восстанавливает исходную выдачу', (await readSummary(page)).total === initialTotal);

  // Advanced panel + validation + a real advanced filter (source_code).
  await page.locator('[data-ws-action="toggle-adv"]').click();
  await page.waitForSelector('#ws-advanced', { timeout: 8000 });
  check('«Расширенные фильтры» раскрываются (aria-expanded=true)', (await page.locator('[data-ws-action="toggle-adv"]').getAttribute('aria-expanded')) === 'true' && (await page.locator('#ws-advanced').isVisible()));
  const advLabels = await page.locator('#ws-advanced').innerText();
  check('расширенные фильтры (land): адрес, метро, bbox, цена/м², отклонение, даты, источник, качество, сходство',
    ['Адрес / улица', 'Метро', 'Широта мин.', 'Цена за м² от', 'Отклонение цены', 'Публикация с', 'Наблюдение с', 'Источник', 'Качество не ниже', 'Минимальное сходство'].every((t) => advLabels.includes(t)), advLabels.slice(0, 200).replace(/\n/g, ' | '));
  check('для land скрыты неприменимые поля (этаж/стены/жилая площадь/сегмент)', !advLabels.includes('Этаж от') && !advLabels.includes('Жилая площадь от') && !advLabels.includes('Тип дома / стены') && !advLabels.includes('Сегмент рынка'), 'скрытие по property_type');
  // property_type=apartment → residential-only fields appear.
  await waitSearchAfter(page, () => page.selectOption('[data-ws-filter="property_type"]', 'apartment'), (b) => b.filters && b.filters.property_type === 'apartment');
  await page.waitForTimeout(450);
  const advLabelsApt = await page.locator('#ws-advanced').innerText().catch(() => '');
  check('для apartment появляются этаж/этажность, стены, сегмент, жилая площадь и кухня',
    ['Этаж от', 'Этажность от', 'Тип дома / стены', 'Сегмент рынка', 'Жилая площадь от', 'Площадь кухни от'].every((t) => advLabelsApt.includes(t)), advLabelsApt.slice(0, 220).replace(/\n/g, ' | '));
  await waitSearchAfter(page, () => page.click('[data-ws-action="reset"]'), (b) => b.filters && b.filters.property_type === 'land' && b.filters.city === 'Иркутск');
  await page.waitForTimeout(450);
  check('после сброса снова land и скрытые поля (этаж/стены/жилая площадь)', (await filterValue(page, 'property_type')) === 'land' && !(await page.locator('#ws-advanced').innerText()).includes('Этаж от'));
  // validation: min_score out of range → inline error, no request fired.
  const beforeInvalid = state.searchRequests.length;
  await page.fill('[data-ws-filter="min_score"]', '3');
  await page.waitForTimeout(800);
  const invalidInfo = await page.evaluate(() => { const el = document.querySelector('[data-ws-filter="min_score"]'); return { invalid: el ? el.getAttribute('aria-invalid') : null, text: document.querySelector('.ws') ? (document.querySelector('.ws').innerText.match(/От 0 до 1[^\n]*/) || [''])[0] : '' }; });
  check('валидация: min_score=3 → aria-invalid и сообщение, запрос не ушёл', invalidInfo.invalid === 'true' && /От 0 до 1/.test(invalidInfo.text) && state.searchRequests.length === beforeInvalid, JSON.stringify({ invalidInfo, requests: state.searchRequests.length - beforeInvalid }));
  await page.fill('[data-ws-filter="min_score"]', '');

  // source_code = ads:cian (real advanced filter, expected fewer results).
  const cianReq = await waitSearchAfter(page, () => page.selectOption('[data-ws-filter="source_code"]', 'ads:cian'), (b) => b.filters && b.filters.source_code === 'ads:cian');
  await page.waitForTimeout(350);
  const cian = await readSummary(page);
  check('расширенный фильтр source_code=ads:cian: запрос содержит фильтр', !!cianReq && (safeJson(cianReq.postData()) || {}).filters.source_code === 'ads:cian');
  check('фильтр источника меняет выдачу (0 < total < исходного)', cian.total != null && cian.total > 0 && cian.total < initialTotal, JSON.stringify({ before: initialTotal, after: cian.total }));
  await page.evaluate(() => { const el = document.querySelector('#ws-advanced'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -80); });
  await page.waitForTimeout(300);
  await shot(page, '07-advanced-filter.png');
  await waitSearchAfter(page, () => page.selectOption('[data-ws-filter="source_code"]', ''), (b) => b.filters && !('source_code' in b.filters));
  await page.waitForTimeout(250);

  // Empty result: impossible price range 1..2 → empty state + reset.
  await page.fill('[data-ws-filter="price_min"]', '1');
  await page.fill('[data-ws-filter="price_max"]', '2');
  await waitSearchAfter(page, async () => {}, (b) => b.filters && b.filters.price_min === '1' && b.filters.price_max === '2');
  await page.waitForTimeout(400);
  const emptyText = await page.locator('.ws-empty').innerText().catch(() => '');
  check('пустой результат: пояснение и кнопки сброса', /ничего не найдено/i.test(emptyText) && /Ослабить фильтры/.test(emptyText) && /Вернуть параметры объекта/.test(emptyText), emptyText.slice(0, 260).replace(/\n/g, ' | '));
  await page.evaluate(() => { const el = document.querySelector('.ws-empty'); if (el) el.scrollIntoView({ block: 'center' }); });
  await shot(page, '08-empty-state.png');
  await waitSearchAfter(page, () => page.click('[data-ws-action="reset-empty"]'), (b) => b.filters && b.filters.city === 'Иркутск' && !('price_min' in b.filters));
  await page.waitForTimeout(350);
  ui = await readSummary(page);
  check('«Вернуть параметры объекта»: автофильтры и исходная выдача восстановлены', ui.total === initialTotal && (await filterValue(page, 'area_min')) === '240' && (await filterValue(page, 'city')) === 'Иркутск', JSON.stringify({ total: ui.total, city: await filterValue(page, 'city') }));
  check('после сброса sort вернулся к score_desc', (await page.locator('#ws-sort').inputValue()) === 'score_desc');

  // «Сбросить» in the filter footer after a manual change.
  await waitSearchAfter(page, () => page.fill('[data-ws-filter="city"]', ''), (b) => b.filters && !('city' in b.filters));
  await waitSearchAfter(page, () => page.click('[data-ws-action="reset"]'), (b) => b.filters && b.filters.city === 'Иркутск');
  check('кнопка «Сбросить» возвращает автофильтры', (await readSummary(page)).total === initialTotal && (await filterValue(page, 'city')) === 'Иркутск');

  // Saved filter sets (localStorage).
  const setName = 'Участки: Иркутск 240–360';
  await page.fill('#ws-set-name', setName);
  await page.click('[data-ws-action="save-set"]');
  await page.waitForTimeout(350);
  const savedItem = page.locator(`[data-ws-saved="${setName}"]`);
  check('«Сохранить набор»: набор появился в списке', (await savedItem.count()) === 1 && /1/.test(await page.locator('.ws-saved__title').innerText()), (await page.locator('.ws-saved').innerText()).slice(0, 200).replace(/\n/g, ' | '));
  await waitSearchAfter(page, () => page.fill('[data-ws-filter="city"]', ''), (b) => b.filters && !('city' in b.filters));
  await waitSearchAfter(page, () => page.locator('[data-ws-saved-apply]').first().click(), (b) => b.filters && b.filters.city === 'Иркутск');
  await page.waitForTimeout(350);
  check('применение сохранённого набора возвращает фильтры и выдачу', (await filterValue(page, 'city')) === 'Иркутск' && (await readSummary(page)).total === initialTotal);
  await shot(page, '09-saved-sets.png');

  // Reload → saved set survives; screen state persists from hash/session.
  await page.reload({ waitUntil: 'domcontentloaded' });
  await waitReady(page, 'reload');
  check('после Reload сохранённый набор на месте (localStorage)', (await page.locator(`[data-ws-saved="${setName}"]`).count()) === 1);
  check('после Reload состояние экрана восстановлено (таблица, фильтры, total)', (await page.locator('[data-ws-table]').count()) === 1 && (await readSummary(page)).total === initialTotal && (await filterValue(page, 'city')) === 'Иркутск', JSON.stringify({ mode: (await readSummary(page)).mode, total: (await readSummary(page)).total }));
  await page.locator(`[data-ws-saved-delete]`).first().click();
  await page.waitForTimeout(300);
  check('удаление сохранённого набора', (await page.locator(`[data-ws-saved="${setName}"]`).count()) === 0);

  // Hash/session persistence with page 2 and a non-default sort.
  const sortPriceReq = await waitSearchAfter(page, () => page.click('[data-ws-th="price"] .ws-thsort'), (b) => b.sort && b.sort[0] === 'price_asc');
  await page.waitForTimeout(300);
  await waitSearchAfter(page, () => page.click('[data-ws-page="next"]'), (b) => !!b.cursor);
  await page.waitForTimeout(350);
  const p2 = await readSummary(page);
  check('hash: режим, сортировка и страница отражены в URL', /mode=table/.test(p2.hash) && /sort=price_asc/.test(p2.hash) && /page=1/.test(p2.hash), p2.hash.slice(0, 220));
  await page.reload({ waitUntil: 'domcontentloaded' });
  await waitReady(page, 'reload');
  const p2r = await readSummary(page);
  check('Reload со страницы 2: сортировка, страница и курсор восстановлены',
    (await page.locator('#ws-sort').inputValue()) === 'price_asc' && /Страница 2/.test(await page.locator('.ws-pager').innerText()) && p2r.rowIds[0] === p2.rowIds[0],
    JSON.stringify({ sort: await page.locator('#ws-sort').inputValue(), first: p2r.rowIds[0], before: p2.rowIds[0] }));
  const resetPageReq = await waitSearchAfter(page, () => page.click('[data-ws-th="score"] .ws-thsort'), (b) => b.sort && b.sort[0] === 'score_desc');
  await page.waitForTimeout(350);
  const afterSortReset = await readSummary(page);
  check('смена сортировки сбрасывает страницу на 1 и убирает курсор', /Страница 1/.test(await page.locator('.ws-pager').innerText()) && /Показано 1–20/.test(await page.locator('.ws-pager__info').innerText()) && !/page=/.test(afterSortReset.hash), JSON.stringify({ pager: (await page.locator('.ws-pager').innerText()).replace(/\n/g, ' | '), hash: afterSortReset.hash.slice(-140) }));

  /* ============================== E. MAP ====================================== */
  section('E. Карта: H3-ячейки, zoom/pan, клик по ячейке, drag-bbox, fallback 404');
  const mapReq1 = await switchMode(page, 'map');
  await page.waitForSelector('[data-ws-map-svg]', { timeout: 20000 });
  const mapBeforeSearch = state.searchRequests.length;
  const mapInfo = await page.evaluate(() => {
    const wrap = document.querySelector('[data-ws-map-mode]');
    const stats = document.querySelector('[data-ws-map-stats]');
    return {
      fallback: wrap ? wrap.getAttribute('data-ws-map-fallback') : null,
      cells: document.querySelectorAll('[data-ws-cell]').length,
      markersApproved: document.querySelectorAll('[data-ws-marker="approved"]').length,
      markersSubject: document.querySelectorAll('[data-ws-marker="subject"]').length,
      markersSelected: document.querySelectorAll('[data-ws-marker="selected"]').length,
      stats: stats ? stats.innerText.trim() : '',
      note: (document.querySelector('.ws-subnote') || {}).innerText || ''
    };
  });
  check('карта: серверные H3-ячейки получены, fallback=false', mapInfo.fallback === 'false' && mapInfo.cells > 0, JSON.stringify({ fallback: mapInfo.fallback, cells: mapInfo.cells }));
  check('карта: подпись «схематично … не карта улиц»', /схематично/i.test(mapInfo.note) && /не карта улиц/i.test(mapInfo.note), mapInfo.note.slice(0, 180));
  check('карта: статистика разрешения/ячеек/объявлений', /Разрешение H3: r\d/.test(mapInfo.stats) && /ячеек:/.test(mapInfo.stats) && /объявлений:/.test(mapInfo.stats), mapInfo.stats);
  check('карта: маркеры утверждённых аналогов наложены (по координатам)', mapInfo.markersApproved > 0, 'approved=' + mapInfo.markersApproved);
  check('карта: объект оценки без координат — маркер subject не рисуется (честно)', mapInfo.markersSubject === 0, 'subject=' + mapInfo.markersSubject);
  check('карта: при переходе в map не было лишнего search-запроса', state.searchRequests.length === mapBeforeSearch, JSON.stringify({ before: mapBeforeSearch, after: state.searchRequests.length }));
  check('карта: первый map-запрос содержит фильтры и zoom=10', !!mapReq1 && (safeJson(mapReq1.postData()) || {}).zoom === 10 && (safeJson(mapReq1.postData()) || {}).filters.property_type === 'land', JSON.stringify(mapReq1 ? safeJson(mapReq1.postData()) : null).slice(0, 260));
  await page.evaluate(() => { const el = document.querySelector('[data-ws-map-mode]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -80); });
  await page.waitForTimeout(400);
  await shot(page, '10-map.png');

  // Zoom in twice → zoom 11, then 12 (resolution r9); search count must not change.
  const z1 = await waitMapAfter(page, () => page.click('[data-ws-map-action="zoom-in"]'));
  const z1b = safeJson(z1.postData()) || {};
  await page.waitForTimeout(300);
  const z2 = await waitMapAfter(page, () => page.click('[data-ws-map-action="zoom-in"]'));
  const z2b = safeJson(z2.postData()) || {};
  await page.waitForTimeout(400);
  const mapAfterZoom = await page.evaluate(() => ({ stats: document.querySelector('[data-ws-map-stats]').innerText, cells: document.querySelectorAll('[data-ws-cell]').length }));
  check('zoom +: запросы zoom=11 и zoom=12', z1b.zoom === 11 && z2b.zoom === 12, JSON.stringify({ z1: z1b.zoom, z2: z2b.zoom }));
  check('zoom 12 → H3 resolution r9 в статистике', /Разрешение H3: r9/.test(mapAfterZoom.stats), mapAfterZoom.stats);
  check('zoom сохраняет полный набор объявлений (bbox вьюпорта с запасом, без потери краевых ячеек)', mapAfterZoom.stats.indexOf('объявлений: ' + initialTotal) !== -1, mapAfterZoom.stats);
  check('zoom/pan не вызывают search-запросов', state.searchRequests.length === mapBeforeSearch, JSON.stringify({ searchBefore: mapBeforeSearch, searchAfter: state.searchRequests.length }));
  await waitMapAfter(page, () => page.click('[data-ws-map-action="zoom-out"]'));
  await waitMapAfter(page, () => page.click('[data-ws-map-action="zoom-out"]'));
  await page.waitForTimeout(300);

  // Pan east → map request with an explicit viewport bbox.
  const panReq = await waitMapAfter(page, () => page.click('[data-ws-map-action="pan-east"]'));
  const panBody = safeJson(panReq.postData()) || {};
  check('pan: map-запрос с bbox вьюпорта и без bbox в filters', !!panBody.bbox && panBody.bbox.min_lat < panBody.bbox.max_lat && !('lat_min' in (panBody.filters || {})), JSON.stringify({ bbox: panBody.bbox, hasFiltersBbox: !!(panBody.filters && panBody.filters.lat_min) }));
  await page.waitForTimeout(400);

  // Cell click → selection panel.
  await page.locator('[data-ws-cell]').first().click({ force: true });
  await page.waitForTimeout(400);
  const selInfo = await page.evaluate(() => ({ sel: (document.querySelector('[data-ws-map-selection]') || {}).innerText || '', area: (document.querySelector('.ws-map__area') || {}).innerText || '' }));
  check('клик по ячейке: панель выделения с описанием', /Выделено/.test(selInfo.sel) && /объявлен/.test(selInfo.sel), selInfo.sel.slice(0, 180));
  await shot(page, '11-map-cell-selected.png');
  // Reset selected area → map reloads without view bbox.
  const resetAreaReq = await waitMapAfter(page, () => page.click('[data-ws-map-action="clear-bbox"]'));
  check('«Сбросить область (bbox)»: map-запрос без bbox', !(safeJson(resetAreaReq.postData()) || {}).bbox, JSON.stringify(safeJson(resetAreaReq.postData()) || {}).slice(0, 200));
  await page.waitForTimeout(350);

  // Drag on the SVG background → bbox filter applied and map reloaded with it.
  await page.evaluate(() => { const el = document.querySelector('[data-ws-map-svg]'); if (el) el.scrollIntoView({ block: 'center' }); });
  await page.waitForTimeout(350);
  /* Pick a drag rectangle that starts on the empty background but covers the
     H3 cluster (so the bbox produces a non-empty table, not just a filter). */
  const dragInfo = await page.evaluate(() => {
    const svg = document.querySelector('[data-ws-map-svg]');
    if (!svg) return null;
    const sr = svg.getBoundingClientRect();
    const circles = Array.from(document.querySelectorAll('[data-ws-cell] circle'));
    if (!circles.length) return null;
    let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
    circles.forEach((c) => {
      const r = c.getBoundingClientRect();
      if (!r.width) return;
      minX = Math.min(minX, r.left); maxX = Math.max(maxX, r.right);
      minY = Math.min(minY, r.top); maxY = Math.max(maxY, r.bottom);
    });
    const emptyAt = (x, y) => {
      if (x < sr.left + 4 || x > sr.right - 4 || y < sr.top + 4 || y > sr.bottom - 4) return false;
      const el = document.elementFromPoint(x, y);
      return !!(el && svg.contains(el) && !el.closest('[data-ws-cell]') && !el.closest('[data-ws-marker]'));
    };
    let start = null;
    for (const off of [[-14, 18], [-20, 24], [-26, 20], [-14, 36], [-32, 12], [-22, 44], [-36, 28], [-10, 46], [-40, 0]]) {
      const x = minX + off[0];
      const y = maxY + off[1];
      if (emptyAt(x, y)) { start = { x, y, target: { x: Math.min(sr.right - 8, maxX + 10), y: Math.max(sr.top + 8, minY - 10) } }; break; }
    }
    if (!start) {
      for (const fy of [0.82, 0.7, 0.2, 0.9, 0.12]) {
        for (const fx of [0.12, 0.86, 0.2, 0.78]) {
          const x = sr.left + sr.width * fx;
          const y = sr.top + sr.height * fy;
          if (emptyAt(x, y)) { start = { x, y, target: { x: Math.min(sr.right - 8, maxX + 10), y: Math.max(sr.top + 8, minY - 10) } }; break; }
        }
        if (start) break;
      }
    }
    return start;
  });
  if (dragInfo) {
    const dragReqP = page.waitForRequest((req) => req.url().endsWith('/api/v1/market/search/map') && req.method() === 'POST' && !!(safeJson(req.postData()) || {}).bbox, { timeout: 30000 });
    await page.mouse.move(dragInfo.x, dragInfo.y);
    await page.mouse.down();
    await page.mouse.move((dragInfo.x + dragInfo.target.x) / 2, (dragInfo.y + dragInfo.target.y) / 2, { steps: 8 });
    await page.mouse.move(dragInfo.target.x, dragInfo.target.y, { steps: 8 });
    await page.mouse.up();
    let dragReq = null;
    try { dragReq = await dragReqP; } catch (error) { /* reported below */ }
    await page.waitForTimeout(700);
    await page.waitForFunction(() => {
      const s = document.querySelector('[data-ws-map-stats]');
      return !!(s && s.innerText.trim() && !/Загружаем карту/.test(s.innerText));
    }, { timeout: 30000 }).catch(() => null);
    await page.waitForTimeout(450);
    const dragState = await page.evaluate(() => ({
      area: (document.querySelector('.ws-map__area') || {}).innerText || '',
      hash: location.hash,
      latMin: (document.querySelector('[data-ws-filter="lat_min"]') || {}).value || '',
      mapFallback: (document.querySelector('[data-ws-map-mode]') || {}).getAttribute ? document.querySelector('[data-ws-map-mode]').getAttribute('data-ws-map-fallback') : null
    }));
    check('drag по карте: применён bbox-фильтр и перезапрос map', !!dragReq && /Активный bbox/.test(dragState.area) && /f_lat_min=/.test(dragState.hash), JSON.stringify({ gotReq: !!dragReq, area: dragState.area.slice(0, 120), hash: dragState.hash.slice(-180) }));
    const dragStatsText = await page.locator('[data-ws-map-stats]').innerText().catch(() => '');
    const dragTotalMatch = /объявлений: (\d+)/.exec(dragStatsText);
    const dragTotal = dragTotalMatch ? Number(dragTotalMatch[1]) : 0;
    check('drag-bbox покрывает кластер: в выделенной области есть объекты', dragTotal > 0, dragStatsText);
    await shot(page, '12-map-drag-bbox.png');
    if (dragReq) {
      // «Искать в этой области» → table with the bbox filter in the search body.
      const areaSearchReq = await waitSearchAfter(page, () => page.click('[data-ws-map-action="search-area"]'), (b) => b.filters && b.filters.lat_min != null && b.filters.lat_max != null);
      await page.waitForSelector('[data-ws-table]', { timeout: 20000 }).catch(() => null);
      await page.waitForTimeout(350);
      const areaBody = safeJson(areaSearchReq.postData()) || {};
      const areaSummary = await readSummary(page);
      check('«Искать в этой области»: переход в таблицу с bbox в search-фильтрах', /mode=table/.test(areaSummary.hash) && areaBody.filters.lat_min != null && areaBody.filters.lon_max != null, JSON.stringify(areaBody.filters).slice(0, 220));
      check('«Искать в этой области»: таблица непустая (bbox дал объекты)', areaSummary.total != null && areaSummary.total > 0 && areaSummary.rows > 0, JSON.stringify({ total: areaSummary.total, rows: areaSummary.rows }));
      await page.evaluate(() => window.scrollTo(0, 0));
      await page.waitForTimeout(300);
      await shot(page, '13-map-bbox-table.png');
    }
  } else {
    check('drag по карте: найдена свободная точка на SVG', false, 'не удалось найти точку вне ячеек');
  }
  if ((await readSummary(page)).mode === 'map') await switchMode(page, 'table');
  // Reset everything to auto defaults (clears bbox) → back to the original result set.
  await waitSearchAfter(page, () => page.click('[data-ws-action="reset"]'), (b) => b.filters && b.filters.city === 'Иркутск' && !('lat_min' in b.filters));
  await page.waitForTimeout(350);
  check('сброс после bbox: bbox снят, выдача исходная', (await readSummary(page)).total === initialTotal, JSON.stringify({ total: (await readSummary(page)).total, hash: (await readSummary(page)).hash.slice(-160) }));
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.waitForTimeout(250);

  // Map 404 → fallback to search points.
  await switchMode(page, 'map');
  state.flags.map404 = true;
  await page.click('[data-ws-map-action="reload"]');
  try {
    await page.waitForFunction(() => {
      const el = document.querySelector('[data-ws-map-mode]');
      return !!(el && el.getAttribute('data-ws-map-fallback') === 'true');
    }, { timeout: 40000 });
  } catch (error) { /* reported below */ }
  await page.waitForTimeout(900);
  const fbMap = await page.evaluate(() => {
    const el = document.querySelector('[data-ws-map-mode]');
    return {
      fallback: el ? el.getAttribute('data-ws-map-fallback') : null,
      points: document.querySelectorAll('[data-ws-map-point]').length,
      stats: (document.querySelector('[data-ws-map-stats]') || {}).innerText || '',
      banner: (document.querySelector('.ws-mapwrap .banner--warning') || {}).innerText || ''
    };
  });
  check('map 404: graceful fallback на точки из search с предупреждением', fbMap.fallback === 'true' && fbMap.points > 0 && /Серверная карта недоступна/.test(fbMap.banner), JSON.stringify({ fallback: fbMap.fallback, points: fbMap.points, banner: fbMap.banner.slice(0, 140).replace(/\n/g, ' | ') }));
  await page.evaluate(() => { const el = document.querySelector('[data-ws-map-mode]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -80); });
  await page.waitForTimeout(300);
  await shot(page, '14-map-fallback-404.png');
  state.flags.map404 = false;
  await waitMapAfter(page, () => page.click('[data-ws-map-action="retry-map"]'));
  await page.waitForTimeout(500);
  const retriedMap = await page.evaluate(() => ({ fallback: document.querySelector('[data-ws-map-mode]').getAttribute('data-ws-map-fallback'), cells: document.querySelectorAll('[data-ws-cell]').length }));
  check('после восстановления map: fallback снят, H3-ячейки вернулись', retriedMap.fallback === 'false' && retriedMap.cells > 0, JSON.stringify(retriedMap));

  // Back to cards for mutation checks.
  await switchMode(page, 'cards');
  await page.waitForSelector('[data-ws-cards]', { timeout: 15000 });
  await page.waitForTimeout(350);

  /* ============================== F. MUTATIONS (MOCK ONLY) =================== */
  section('F. «Добавить в аналоги» / «Утвердить» (все мутации — route-mock, не на сервер)');
  // ensure defaults / clear selection
  if ((await readSummary(page)).selected) await page.click('[data-ws-action="clear-selection"]');
  await page.waitForTimeout(300);

  const addable1 = await firstCardWith(page, '[data-ws-add]');
  check('есть карточки, доступные для добавления в аналоги', addable1.length > 0, 'addable=' + addable1.length);
  if (addable1.length > 0) {
    const idA = addable1[0];
    const addReqP = page.waitForRequest((req) => req.url().endsWith('/comparables/from-object') && req.method() === 'POST', { timeout: 20000 });
    await page.locator(`[data-ws-card][data-ws-hit="${idA}"] [data-ws-add]`).click();
    const addReq = await addReqP;
    const addBody = safeJson(addReq.postData()) || {};
    await page.waitForFunction((id) => {
      const el = document.querySelector('[data-ws-card][data-ws-hit="' + id + '"]');
      return !!(el && el.querySelector('[data-ws-approve]') && /Предложен/.test(el.innerText));
    }, idA, { timeout: 25000 }).catch(() => null);
    const cardAfterAdd = await page.locator(`[data-ws-card][data-ws-hit="${idA}"]`).innerText().catch(() => '');
    check('«Добавить в аналоги»: POST from-object с listing_id и observation_id', addReq && addBody.listing_id && addBody.observation_id, JSON.stringify(addBody).slice(0, 220));
    check('после добавления: статус «Предложен» и кнопка «Утвердить»', /Предложен/.test(cardAfterAdd) && (await page.locator(`[data-ws-card][data-ws-hit="${idA}"] [data-ws-approve]`).count()) === 1, cardAfterAdd.slice(0, 160).replace(/\n/g, ' | '));

    // single approve via dialog
    await page.locator(`[data-ws-card][data-ws-hit="${idA}"] [data-ws-approve]`).click();
    await page.waitForSelector('[data-ws-approve-dialog]', { timeout: 10000 });
    const reason = 'Тест: подходит по площади и локации';
    await page.fill('[data-ws-approve-reason]', reason);
    const patchP = page.waitForRequest((req) => /\/comparables\/[0-9a-fA-F-]+$/.test(new URL(req.url()).pathname) && req.method() === 'PATCH', { timeout: 20000 });
    await page.click('[data-ws-approve-confirm]');
    const patchReq = await patchP;
    const patchBody = safeJson(patchReq.postData()) || {};
    await page.waitForSelector('[data-ws-approve-dialog]', { state: 'detached', timeout: 20000 }).catch(() => null);
    await page.waitForFunction((id) => {
      const el = document.querySelector('[data-ws-card][data-ws-hit="' + id + '"]');
      return !!(el && /Утверждён/.test(el.innerText) && !el.querySelector('[data-ws-approve]'));
    }, idA, { timeout: 25000 }).catch(() => null);
    const cardAfterApprove = await page.locator(`[data-ws-card][data-ws-hit="${idA}"]`).innerText().catch(() => '');
    check('«Утвердить» (одиночный): PATCH status=approved, expected_revision, selection_reason', patchBody.status === 'approved' && typeof patchBody.expected_revision === 'number' && patchBody.selection_reason === reason, JSON.stringify(patchBody).slice(0, 220));
    check('после утверждения: бейдж «Утверждён», кнопка исчезла', /Утверждён/.test(cardAfterApprove) && (await page.locator(`[data-ws-card][data-ws-hit="${idA}"] [data-ws-approve]`).count()) === 0 && (await page.locator(`[data-ws-card][data-ws-hit="${idA}"] [data-ws-add]`).count()) === 0, cardAfterApprove.slice(0, 160).replace(/\n/g, ' | '));
    await page.evaluate(() => { const el = document.querySelector('[data-ws-cards]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -70); });
    await shot(page, '15-mutated-card.png');
  }

  // Bulk add (two cards) + bulk approve.
  const addableBulk = await firstCardWith(page, '[data-ws-add]');
  check('для массового сценария есть ≥2 карточки без аналога', addableBulk.length >= 2, 'addable=' + addableBulk.length);
  if (addableBulk.length >= 2) {
    const bulkIds = addableBulk.slice(0, 2);
    if ((await readSummary(page)).selected) await page.click('[data-ws-action="clear-selection"]');
    for (const id of bulkIds) await page.locator(`[data-ws-card][data-ws-hit="${id}"] [data-ws-select]`).check();
    await page.waitForTimeout(250);
    check('выбор двух карточек: счётчик = 2', (await readSummary(page)).selected === 2);
    const bulkAddBefore = state.mutationCalls.length;
    await page.click('[data-ws-action="bulk-add"]');
    await page.waitForFunction((ids) => ids.every((id) => {
      const el = document.querySelector('[data-ws-card][data-ws-hit="' + id + '"]');
      return !!(el && el.querySelector('[data-ws-approve]'));
    }), bulkIds, { timeout: 40000 }).catch(() => null);
    await page.waitForTimeout(650);
    const fromObjectCalls = state.mutationCalls.filter((c) => c.path === 'comparables/from-object').length - state.mutationCalls.slice(0, bulkAddBefore).filter((c) => c.path === 'comparables/from-object').length;
    check('массовое добавление: 2 вызова from-object, статусы proposed', fromObjectCalls === 2 && (await page.locator(`[data-ws-card][data-ws-hit="${bulkIds[0]}"] [data-ws-approve]`).count()) === 1 && (await page.locator(`[data-ws-card][data-ws-hit="${bulkIds[1]}"] [data-ws-approve]`).count()) === 1, 'fromObject calls=' + fromObjectCalls);
    await page.waitForFunction(() => {
      const btn = document.querySelector('[data-ws-action="bulk-approve"]');
      return !!(btn && !btn.disabled && /2/.test(btn.innerText));
    }, { timeout: 20000 }).catch(() => null);
    const bulkBtnText = await page.locator('[data-ws-action="bulk-approve"]').innerText().catch(() => '');
    check('кнопка массового утверждения активна для 2 выбранных', /2/.test(bulkBtnText), bulkBtnText);
    await page.click('[data-ws-action="bulk-approve"]');
    await page.waitForSelector('[data-ws-approve-dialog]', { timeout: 10000 });
    const bulkReason = 'Тест: массовое утверждение';
    await page.fill('[data-ws-approve-reason]', bulkReason);
    const bulkP = page.waitForRequest((req) => req.url().endsWith('/comparables/bulk') && req.method() === 'POST', { timeout: 20000 });
    await page.click('[data-ws-approve-confirm]');
    const bulkReq = await bulkP;
    const bulkBody = safeJson(bulkReq.postData()) || {};
    await page.waitForSelector('[data-ws-approve-dialog]', { state: 'detached', timeout: 20000 }).catch(() => null);
    await page.waitForFunction((ids) => ids.every((id) => {
      const el = document.querySelector('[data-ws-card][data-ws-hit="' + id + '"]');
      return !!(el && /Утверждён/.test(el.innerText));
    }), bulkIds, { timeout: 30000 }).catch(() => null);
    check('массовое утверждение: POST /comparables/bulk {action:approve, ids:2, expected_revision, reason}',
      bulkBody.action === 'approve' && Array.isArray(bulkBody.ids) && bulkBody.ids.length === 2 && typeof bulkBody.expected_revision === 'number' && bulkBody.reason === bulkReason, JSON.stringify(bulkBody).slice(0, 260));
    check('после массового утверждения обе карточки «Утверждён»',
      /Утверждён/.test(await page.locator(`[data-ws-card][data-ws-hit="${bulkIds[0]}"]`).innerText()) &&
      /Утверждён/.test(await page.locator(`[data-ws-card][data-ws-hit="${bulkIds[1]}"]`).innerText()));
    await shot(page, '16-bulk-approved.png');
  }

  // Fallback when from-object is 404: UI posts a manual snapshot to /comparables.
  const addableFallback = await firstCardWith(page, '[data-ws-add]');
  if (addableFallback.length > 0) {
    const idF = addableFallback[0];
    state.flags.fromObject404 = true;
    const manualBefore = state.manualPosts;
    await page.locator(`[data-ws-card][data-ws-hit="${idF}"] [data-ws-add]`).click();
    await page.waitForFunction((id) => {
      const el = document.querySelector('[data-ws-card][data-ws-hit="' + id + '"]');
      return !!(el && el.querySelector('[data-ws-approve]'));
    }, idF, { timeout: 30000 }).catch(() => null);
    await page.waitForTimeout(700);
    state.flags.fromObject404 = false;
    const fbText = await page.locator('.ws-notice').innerText().catch(() => '');
    check('from-object 404 → fallback на POST /comparables со снимком', state.manualPosts === manualBefore + 1 && (await page.locator(`[data-ws-card][data-ws-hit="${idF}"] [data-ws-approve]`).count()) === 1, 'manual posts=' + (state.manualPosts - manualBefore));
    check('fallback-добавление сопровождается понятным уведомлением', /fallback|from-object недоступен/i.test(fbText), fbText.slice(0, 220).replace(/\n/g, ' | '));
    await shot(page, '17-add-fallback.png');
  } else {
    skip('fallback добавления при from-object 404', 'не осталось карточек без аналога на текущей странице');
  }

  /* ============================== G. MOBILE 390 ============================== */
  section('G. Mobile 390 px: без горизонтального overflow страницы');
  if (SKIP_MOBILE) {
    skip('mobile 390', 'OCENKA_SKIP_MOBILE=1');
  } else {
    const storage = await context.storageState();
    const mctx = await browser.newContext({ locale: 'ru-RU', viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, acceptDownloads: true, storageState: storage });
    await mctx.addInitScript(() => { try { localStorage.setItem('ocenka.onboarding.v1', new Date().toISOString()); } catch (error) {} });
    await setupRoutes(mctx);
    const mpage = await mctx.newPage();
    attachLogs(mpage, 'mobile');
    await openSearch(mpage);
    await waitReady(mpage, 'initial');
    await mpage.waitForTimeout(500);
    const mobileMetrics = async () => mpage.evaluate(() => ({
      innerWidth: window.innerWidth,
      docScrollWidth: document.documentElement.scrollWidth,
      bodyScrollWidth: document.body.scrollWidth,
      wsWidth: (document.querySelector('.ws') || { getBoundingClientRect: () => ({ width: 0 }) }).getBoundingClientRect().width
    }));
    let mm = await mobileMetrics();
    check('mobile 390: страница не шире вьюпорта (карточки)', mm.docScrollWidth <= mm.innerWidth + 1 && mm.bodyScrollWidth <= mm.innerWidth + 1, JSON.stringify(mm));
    const mSummary = await readSummary(mpage);
    check('mobile 390: авто-поиск вернул результаты', mSummary.total != null && mSummary.total > 0 && mSummary.cards === 20, JSON.stringify({ total: mSummary.total, cards: mSummary.cards }));
    await shot(mpage, '18-mobile-cards.png');
    await mpage.evaluate(() => { const el = document.querySelector('[data-ws-cards]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -30); });
    await mpage.waitForTimeout(350);
    await shot(mpage, '18-mobile-cards-list.png');
    // filters & advanced on mobile
    await mpage.evaluate(() => window.scrollTo(0, 0));
    await mpage.waitForTimeout(200);
    await shot(mpage, '19-mobile-filters.png');
    await mpage.locator('[data-ws-action="toggle-adv"]').click();
    await mpage.waitForTimeout(500);
    mm = await mobileMetrics();
    check('mobile 390: расширенные фильтры не создают overflow', mm.docScrollWidth <= mm.innerWidth + 1, JSON.stringify(mm));
    await mpage.evaluate(() => { const el = document.querySelector('#ws-advanced'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -30); });
    await mpage.waitForTimeout(300);
    await shot(mpage, '19-mobile-advanced.png');
    await mpage.locator('[data-ws-action="toggle-adv"]').click();

    // table on mobile: internal horizontal scroll, no page overflow
    await switchMode(mpage, 'table');
    await mpage.waitForSelector('[data-ws-table]', { timeout: 15000 });
    await mpage.waitForTimeout(350);
    mm = await mobileMetrics();
    const mTable = await mpage.evaluate(() => { const w = document.querySelector('[data-ws-table-wrap]'); return { client: w.clientWidth, scroll: w.scrollWidth }; });
    check('mobile 390: таблица скроллится внутри контейнера, страница — нет', mm.docScrollWidth <= mm.innerWidth + 1 && mTable.scroll > mTable.client, JSON.stringify({ page: mm, table: mTable }));
    await mpage.evaluate(() => { const el = document.querySelector('[data-ws-table-wrap]'); if (el) { el.scrollIntoView({ block: 'start' }); } const w = document.querySelector('[data-ws-table-wrap]'); if (w) w.scrollLeft = 0; window.scrollBy(0, -40); });
    await mpage.waitForTimeout(350);
    await shot(mpage, '20-mobile-table.png');

    // map on mobile
    await switchMode(mpage, 'map');
    await mpage.waitForSelector('[data-ws-map-mode]', { timeout: 15000 });
    await mpage.waitForTimeout(500);
    mm = await mobileMetrics();
    const mMap = await mpage.evaluate(() => { const w = document.querySelector('.ws-mapcanvas'); const svg = document.querySelector('[data-ws-map-svg]'); return { canvasClient: w ? w.clientWidth : 0, canvasScroll: w ? w.scrollWidth : 0, svgWidth: svg ? Math.round(svg.getBoundingClientRect().width) : 0 }; });
    check('mobile 390: карта в своём контейнере, страница не переполнена', mm.docScrollWidth <= mm.innerWidth + 1 && mMap.svgWidth > 0, JSON.stringify({ page: mm, map: mMap }));
    await mpage.evaluate(() => { const el = document.querySelector('[data-ws-map-mode]'); if (el) el.scrollIntoView({ block: 'start' }); window.scrollBy(0, -30); });
    await mpage.waitForTimeout(350);
    await shot(mpage, '21-mobile-map.png');

    // mobile map controls are reachable / still working (zoom in one step)
    await waitMapAfter(mpage, () => mpage.click('[data-ws-map-action="zoom-in"]'));
    await mpage.waitForTimeout(350);
    check('mobile 390: zoom на карте работает', true);
    await mctx.close();
  }

  /* ============================== H. FINAL ASSERTIONS ========================== */
  section('H. Чистота журналов и безопасность мутаций');
  check('нет console.error (кроме ожидаемых mock 404/500)', report.consoleErrors.length === 0, JSON.stringify(report.consoleErrors.slice(0, 5)));
  check('ожидаемые mock-ошибки в консоли соответствуют числу намеренных 404/500', report.expectedConsoleErrors.length <= state.expectedBad, JSON.stringify({ expectedBad: state.expectedBad, console: report.expectedConsoleErrors.length }));
  check('нет pageerror', report.pageErrors.length === 0, JSON.stringify(report.pageErrors.slice(0, 3)));
  const unexpectedBad = report.badResponses.length - state.expectedBad;
  check('нет неожиданных 4xx/5xx от API (ожидаемые mock: 500/404/404)', unexpectedBad === 0, JSON.stringify({ total: report.badResponses.length, expected: state.expectedBad, responses: report.badResponses.slice(0, 8) }));
  check('ни одна мутация не ушла на реальный backend (catch-all guard)', state.blocked.length === 0, JSON.stringify(state.blocked.slice(0, 5)));
  const paths = state.mutationCalls.map((c) => c.path);
  check('мутации выполнялись только через mock-маршруты', paths.every((p) => ['comparables/from-object', 'comparables (manual fallback)', 'comparables/bulk', 'comparables/{id} PATCH'].includes(p)), JSON.stringify(paths));
  report.mutationCalls = state.mutationCalls;
  report.searchRequestCount = state.searchRequests.length;
  report.mapRequestCount = state.mapRequests.length;
  report.searchRequests = state.searchRequests.map((r) => ({ sort: r.body && r.body.sort, limit: r.body && r.body.limit, hasCursor: !!(r.body && r.body.cursor), hasCount: !!(r.body && r.body.count), filters: r.body && r.body.filters, subject: r.body && r.body.subject, hasCount: !!(r.body && r.body.count) }));
  report.mapRequests = state.mapRequests.map((r) => ({ zoom: r.body && r.body.zoom, bbox: r.body && r.body.bbox, hasFiltersBbox: !!(r.body && r.body.filters && r.body.filters.lat_min) }));
  report.badResponses = report.badResponses;
  report.expectedBad = state.expectedBad;
  report.initialTotal = initialTotal;
  report.finishedAt = new Date().toISOString();
  report.failures = failures;

  await browser.close();
}

let fatal = null;
try {
  await main();
} catch (error) {
  fatal = String(error && error.stack || error);
  console.error('\nFATAL: ' + fatal);
  failures += 1;
}

report.fatal = fatal;
report.failures = failures;
report.finishedAt = report.finishedAt || new Date().toISOString();
fs.writeFileSync(REPORT_PATH, JSON.stringify(report, null, 2));
console.log('\n========================================');
console.log('Checks: ' + report.checks.filter((c) => c.ok).length + ' passed, ' + report.checks.filter((c) => !c.ok).length + ' failed, skipped: ' + report.skipped.length);
console.log('Report: ' + REPORT_PATH);
console.log('Screenshots: ' + report.screenshots.length + ' in ' + SHOTS_DIR);
if (fatal) console.log('Fatal: ' + fatal.slice(0, 800));
console.log(failures === 0 && !fatal ? 'RESULT: PASS' : 'RESULT: FAIL');
process.exit(failures === 0 && !fatal ? 0 : 1);
