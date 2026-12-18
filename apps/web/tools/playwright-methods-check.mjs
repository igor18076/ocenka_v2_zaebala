#!/usr/bin/env node
/* =====================================================================
   Ocenka — Playwright check for the «Методики» tab and the reworked
   calculation run window (18.12.2026).

   WHAT IT DOES
   - By default checks the DEPLOYED frontend at --base (the current stand has
     the «Методики» tab, CSS, methods-common.js, ProjectMethods.jsx and the
     reworked ProjectCalculation.jsx) against the REAL backend for auth,
     projects, methods, NCS tables and readiness.
   - --local-assets serves the current working-tree apps/web files instead
     (for pre-deploy verification); the local-assets harness also bypasses
     Chromium Private Network Access checks when a route-fulfilled document
     talks to the LAN API.
   - Read-only against the live project: GET requests + POST /readiness only.
     PUT /projects/{id}/method and POST /projects/{id}/calculations are
     intercepted with route mocks (success, 409 revision_conflict, non-revision
     409, 422 and 202 + job) — no live mutation is ever sent. A safety guard
     records any un-intercepted write attempt.
   - Checks: 4 method cards and their requirements, comparative → ready,
     cost/income → not ready with missing fields, switching methods, dynamic
     fields + NCS picker, save/conflict/error handling (mocked), calculation
     run window readiness gate (comparative enabled, cost disabled), submit
     payload (mocked 202), stale/current history + rich result (mock list),
     a real archived calculation result (read-only), mobile layout, console.

   USAGE (from the repository root; run against the deployed stand or locally)
     node apps/web/tools/playwright-methods-check.mjs
     node apps/web/tools/playwright-methods-check.mjs --local-assets
     node apps/web/tools/playwright-methods-check.mjs --base http://192.168.0.28:8080
     node apps/web/tools/playwright-methods-check.mjs --project <uuid> --result-project <uuid>
     OCENKA_PW=... node apps/web/tools/playwright-methods-check.mjs

   Args: --base, --project, --tenant, --email, --password, --result-project,
         --headed, --out (default .cache/wf-methods).
   Env:  OCENKA_BASE, OCENKA_PROJECT, OCENKA_EMAIL, OCENKA_PW, OCENKA_RESULT_PROJECT,
         CHROME_PATH.
   Screenshots + JSON report are written to .cache/wf-methods/.
   ===================================================================== */
import { chromium } from 'playwright-core';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(HERE, '..', '..', '..');
const WEB_ROOT = path.join(REPO_ROOT, 'apps', 'web');

function parseArgs(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (!arg.startsWith('--')) continue;
    const eq = arg.indexOf('=');
    if (eq !== -1) { out[arg.slice(2, eq)] = arg.slice(eq + 1); continue; }
    const key = arg.slice(2);
    const next = argv[i + 1];
    if (next && !next.startsWith('--')) { out[key] = next; i += 1; } else out[key] = true;
  }
  return out;
}

const ARGS = parseArgs(process.argv.slice(2));
const BASE = String(ARGS.base || process.env.OCENKA_BASE || 'http://192.168.0.28:8080').replace(/\/+$/, '');
const BASE_ORIGIN = new URL(BASE).origin;
const PROJECT_ID = String(ARGS.project || process.env.OCENKA_PROJECT || '1a0f793e-9c44-4eff-8581-a6f9149511c8');
const TENANT_ID = String(ARGS.tenant || '11111111-1111-4111-8111-111111111111');
const EMAIL = String(ARGS.email || process.env.OCENKA_EMAIL || 'appraiser@ocenka.local');
const PASSWORD = String(ARGS.password || process.env.OCENKA_PW || 'Ocenka-Dev-d55fb64d6962');
const OUT_DIR = path.resolve(REPO_ROOT, String(ARGS.out || '.cache/wf-methods'));
const RESULT_PROJECT_ARG = ARGS['result-project'] ? String(ARGS['result-project']) : (process.env.OCENKA_RESULT_PROJECT || '');
const HEADED = ARGS.headed === true;
// By default the tool checks the DEPLOYED frontend at --base (current server
// already contains the methods tab, CSS and scripts). Use --local-assets to
// serve the working-tree apps/web files instead (pre-deploy / local edits).
const USE_LOCAL_ASSETS = ARGS['local-assets'] === true;

fs.mkdirSync(OUT_DIR, { recursive: true });

function chromePath() {
  const candidates = [
    process.env.CHROME_PATH,
    'C:/Program Files/Google/Chrome/Application/chrome.exe',
    'C:/Program Files (x86)/Google/Chrome/Application/chrome.exe',
    'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    'C:/Program Files/Microsoft/Edge/Application/msedge.exe'
  ].filter(Boolean);
  return candidates.find((candidate) => fs.existsSync(candidate)) || undefined;
}

/* ------------------------------------------------------------------ */
/* Local assets + live API harness                                    */
/* ------------------------------------------------------------------ */

function readLocal(rel) {
  const full = path.join(WEB_ROOT, rel);
  return fs.existsSync(full) && fs.statSync(full).isFile() ? fs.readFileSync(full, 'utf8') : null;
}

/*
 * Serve the local index.html (current integration: methods tab, CSS link,
 * methods-common.js, ProjectMethods.jsx). The patches below are no-ops once
 * the integration is present; they only make the tool resilient if the lead
 * has not wired a piece yet.
 */
function localIndex() {
  let html = fs.readFileSync(path.join(WEB_ROOT, 'index.html'), 'utf8');
  if (!html.includes('workflow-methods.css')) {
    html = html.replace('</head>', '  <link rel="stylesheet" href="css/workflow-methods.css">\n</head>');
  }
  if (!html.includes('methods-common.js')) {
    html = html.replace(/(<script[^>]*src="js\/screens\/ProjectCalculation\.jsx"[^>]*><\/script>)/,
      '<script src="js/screens/methods-common.js"></script>\n  $1');
  }
  if (!html.includes('ProjectMethods.jsx')) {
    html = html.replace(/(<script[^>]*src="js\/screens\/ProjectCalculation\.jsx"[^>]*><\/script>)/,
      '<script type="text/babel" data-presets="react" src="js/screens/ProjectMethods.jsx"></script>\n  $1');
  }
  return html;
}

function patchProjectScreen(source) {
  let code = source;
  if (!/methods\s*:\s*['"]ProjectMethods['"]/.test(code)) {
    code = code.replace(/(calculation\s*:\s*['"]ProjectCalculation['"],?)/, "methods: 'ProjectMethods',\n    $1");
  }
  return code;
}

function patchLayout(source) {
  let code = source;
  if (!/value\s*:\s*['"]methods['"]/.test(code)) {
    code = code.replace(/(\{\s*value\s*:\s*['"]calculation['"][^}]*\},?)/, "{ value: 'methods', label: 'Методики' },\n    $1");
  }
  return code;
}

const assetCache = new Map();
async function fetchAssetFromServer(pathname) {
  if (assetCache.has(pathname)) return assetCache.get(pathname);
  try {
    const response = await fetch(BASE + pathname);
    const buffer = Buffer.from(await response.arrayBuffer());
    const item = { status: response.status, contentType: response.headers.get('content-type') || 'application/octet-stream', buffer };
    assetCache.set(pathname, item);
    return item;
  } catch (error) {
    return null;
  }
}

/* Shared mock state, controlled by the test phases. */
let mockProject = null;                // replacement for GET /projects/{id}
let putMode = 'conflict';              // 'conflict' | 'success' | 'workflow409'
const putBodies = [];                  // every intercepted PUT /method body
let mockCalcList = null;               // replacement for GET /calculations
let calcPostMode = 'passthrough';      // 'passthrough' | 'accept' | 'error422' | 'conflict'
const calcPostBodies = [];             // every intercepted POST /calculations body
let jobReply = null;                   // terminal job for GET /jobs/{id}
const jobRequests = [];
const safetyViolations = [];
const interceptedWrites = [];
let loginRequestCount = 0;

function problem(status, code, title, detail, fieldErrors) {
  return JSON.stringify({
    status,
    code,
    title,
    detail,
    message: title,
    field_errors: fieldErrors || [],
    trace_id: 'mock-' + code
  });
}

async function installHarness(context) {
  await context.route('**/*', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.origin !== BASE_ORIGIN) return route.continue();
    const pathname = decodeURIComponent(url.pathname);
    const method = req.method();

    /* ---- API: live reads + controlled mutation mocks ---- */
    if (pathname.startsWith('/api/')) {
      if (pathname === `/api/v1/projects/${PROJECT_ID}` && method === 'GET' && mockProject) {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockProject) });
      }
      if (pathname === `/api/v1/projects/${PROJECT_ID}/method`) {
        if (method !== 'PUT') return route.continue();
        interceptedWrites.push('PUT ' + pathname);
        const body = JSON.parse(req.postData() || '{}');
        putBodies.push(body);
        if (putMode === 'conflict') {
          const detail = 'Данные проекта изменились: ожидалась ревизия 12, актуальная — 13.';
          return route.fulfill({
            status: 409, contentType: 'application/problem+json',
            body: problem(409, 'revision_conflict', 'Конфликт версий', detail, [{ field: 'expected_revision', code: 'revision_conflict', message: detail }])
          });
        }
        if (putMode === 'workflow409') {
          return route.fulfill({
            status: 409, contentType: 'application/problem+json',
            body: problem(409, 'project_archived', 'Проект в архиве', 'Проект в архиве: изменения методики запрещены.', [])
          });
        }
        // success: echo a project with revision +1 and the submitted selection/parameters
        mockProject = Object.assign({}, mockProjectBase, {
          revision: mockProjectBase.revision + 1,
          selected_method_code: body.method_code,
          selected_method_version: body.method_version,
          method_parameters: body.parameters || {},
          updated_at: new Date().toISOString()
        });
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockProject) });
      }
      if (pathname === `/api/v1/projects/${PROJECT_ID}/calculations`) {
        if (method === 'GET') {
          if (mockCalcList) return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockCalcList) });
          return route.continue();
        }
        if (method === 'POST') {
          interceptedWrites.push('POST ' + pathname);
          const body = JSON.parse(req.postData() || '{}');
          calcPostBodies.push({ mode: calcPostMode, body });
          if (calcPostMode === 'accept') {
            return route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify({ job_id: 'mock-job-0001', status: 'queued', calculation_id: 'mock-calc-0001' }) });
          }
          if (calcPostMode === 'error422') {
            const detail = 'Базовый показатель НЦС, ₽/м²: значение должно быть больше нуля';
            return route.fulfill({
              status: 422, contentType: 'application/problem+json',
              body: problem(422, 'calculation_invalid_input', 'Ошибка входных данных расчёта', detail, [{ field: 'cost.n', code: 'must_be_positive', message: 'значение должно быть больше нуля' }])
            });
          }
          if (calcPostMode === 'conflict') {
            const detail = 'Данные проекта изменились: ожидалась ревизия 12, актуальная — 13.';
            return route.fulfill({
              status: 409, contentType: 'application/problem+json',
              body: problem(409, 'revision_conflict', 'Конфликт версий', detail, [{ field: 'expected_revision', code: 'revision_conflict', message: detail }])
            });
          }
          safetyViolations.push('Unexpected live POST /calculations was about to pass through');
          return route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ title: 'test harness safety stop', status: 500 }) });
        }
      }
      if (pathname.startsWith('/api/v1/jobs/') && method === 'GET') {
        jobRequests.push(pathname);
        if (jobReply) return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(jobReply) });
        return route.continue();
      }
      return route.continue();
    }

    /* ---- Static assets: only in --local-assets mode ---- */
    if (USE_LOCAL_ASSETS) {
      if (pathname.startsWith('/ui_kits/')) {
        const file = path.join(REPO_ROOT, pathname.replace(/^\/+/, ''));
        if (fs.existsSync(file) && fs.statSync(file).isFile()) {
          const type = /\.js$/.test(file) ? 'application/javascript; charset=utf-8' : /\.css$/.test(file) ? 'text/css; charset=utf-8' : 'application/octet-stream';
          return route.fulfill({ status: 200, contentType: type, body: fs.readFileSync(file) });
        }
        return route.continue();
      }
      if (pathname.startsWith('/assets/')) {
        const asset = await fetchAssetFromServer(pathname);
        if (asset) return route.fulfill({ status: asset.status, contentType: asset.contentType, body: asset.buffer });
        return route.continue();
      }
      if (pathname === '/' || pathname === '/index.html') {
        return route.fulfill({ status: 200, contentType: 'text/html; charset=utf-8', body: localIndex() });
      }
      if (/\.(jsx|js|css)$/.test(pathname)) {
        const rel = pathname.replace(/^\/+/, '');
        let content = readLocal(rel);
        if (content == null) return route.continue();
        if (rel === 'js/screens/ProjectScreen.jsx') content = patchProjectScreen(content);
        if (rel === 'js/components/layout.jsx') content = patchLayout(content);
        const type = rel.endsWith('.css') ? 'text/css; charset=utf-8' : 'application/javascript; charset=utf-8';
        return route.fulfill({ status: 200, contentType: type, body: content });
      }
    }
    return route.continue();
  });
}

let urlStamp = 0;
function localUrl(hashPath) {
  // A unique query forces a full document reload for each phase (query is
  // ignored by the hash router). This matters for the mocked history pass:
  // changing only the hash would keep the old in-memory calculations state.
  urlStamp += 1;
  const query = 'wf-check=' + Date.now() + '-' + urlStamp;
  return USE_LOCAL_ASSETS ? BASE + '/?wf-local=1&' + query + '#' + hashPath : BASE + '/?' + query + '#' + hashPath;
}

/* ------------------------------------------------------------------ */
/* Test bookkeeping                                                    */
/* ------------------------------------------------------------------ */

const checks = [];
let passed = 0;
let failed = 0;
const screenshots = [];
const consoleErrors = [];
const pageErrors = [];
const expectedHttpConsole = [];
const networkLog = [];

function assert(condition, message) {
  if (!condition) throw new Error(message || 'Assertion failed');
}
function normalize(value) {
  return String(value == null ? '' : value).replace(/[\u00a0\u202f]/g, ' ').replace(/\s+/g, ' ').trim();
}
function has(text, needle) {
  return normalize(text).toLowerCase().includes(normalize(needle).toLowerCase());
}
async function check(name, fn) {
  try {
    const detail = await fn();
    passed += 1;
    checks.push({ name, ok: true, detail: detail == null ? '' : String(detail) });
    console.log('PASS  ' + name + (detail ? ' — ' + normalize(detail).slice(0, 220) : ''));
    return { ok: true, value: detail };
  } catch (error) {
    failed += 1;
    checks.push({ name, ok: false, error: String(error && error.message ? error.message : error) });
    console.error('FAIL  ' + name + ' — ' + (error && error.stack ? String(error.stack).split('\n').slice(0, 3).join(' | ') : error));
    return { ok: false, error };
  }
}

async function shot(page, name) {
  const file = path.join(OUT_DIR, name);
  await page.screenshot({ path: file, fullPage: false });
  screenshots.push(path.relative(REPO_ROOT, file).replace(/\\/g, '/'));
  return file;
}
async function shotFull(page, name) {
  const file = path.join(OUT_DIR, name);
  await page.screenshot({ path: file, fullPage: true });
  screenshots.push(path.relative(REPO_ROOT, file).replace(/\\/g, '/'));
  return file;
}

/*
 * The app scrolls inside .app-content (not the document), so fullPage screenshots
 * only capture the viewport. Scroll the element of interest into view instead.
 */
async function scrollToTop() {
  await page.evaluate(() => {
    const content = document.querySelector('.app-content');
    if (content) content.scrollTop = 0;
    window.scrollTo(0, 0);
  });
  await page.waitForTimeout(250);
}
async function scrollToSelector(selector) {
  await page.evaluate((sel) => {
    const el = document.querySelector(sel);
    if (el && el.scrollIntoView) el.scrollIntoView({ block: 'start', behavior: 'auto' });
  }, selector);
  await page.waitForTimeout(350);
}
async function scrollLocator(locator) {
  await locator.scrollIntoViewIfNeeded();
  await page.waitForTimeout(300);
}

/* ------------------------------------------------------------------ */
/* Page helpers                                                       */
/* ------------------------------------------------------------------ */

let page;
let context;
let browser;
let consoleErrorsExpectedNow = 0;

const M = '[data-wm-screen="methods"]';
const C = '[data-wm-screen="calculation"]';
const READY_M = M + ' [data-wm-readiness]';
const READY_C = C + ' [data-wm-readiness]';
const DIALOG = '[role="dialog"]';
const READY_D = DIALOG + ' [data-wm-readiness]';

async function getReadiness(selector) {
  return page.evaluate((sel) => {
    const el = document.querySelector(sel);
    if (!el) return null;
    return {
      state: el.getAttribute('data-wm-readiness'),
      ready: el.getAttribute('data-wm-ready'),
      checking: el.getAttribute('data-wm-checking'),
      signature: el.getAttribute('data-wm-signature') || '',
      text: el.textContent || '',
      conditions: Array.from(el.querySelectorAll('[data-wm-condition]')).map((node) => ({
        key: node.getAttribute('data-wm-condition'),
        ok: node.getAttribute('data-wm-ok'),
        text: node.textContent || ''
      }))
    };
  }, selector);
}

async function waitReadinessSettled(selector, expected, oldSignature, timeout) {
  const limit = timeout || 25000;
  await page.waitForFunction(({ sel, expectedReady, oldSig }) => {
    const el = document.querySelector(sel);
    if (!el) return false;
    if (el.getAttribute('data-wm-checking') !== 'false') return false;
    const sig = el.getAttribute('data-wm-signature') || '';
    if (!sig || sig === oldSig) return false;
    const state = el.getAttribute('data-wm-readiness');
    if (expectedReady === 'error') return state === 'error';
    if (state === 'idle') return expectedReady === 'idle';
    return el.getAttribute('data-wm-ready') === expectedReady;
  }, { sel: selector, expectedReady: expected, oldSig: oldSignature || '' }, { timeout: limit });
  return getReadiness(selector);
}

async function waitReadinessCurrent(selector, expected, timeout) {
  const limit = timeout || 25000;
  await page.waitForFunction(({ sel, expectedReady }) => {
    const el = document.querySelector(sel);
    if (!el) return false;
    if (el.getAttribute('data-wm-checking') !== 'false') return false;
    const sig = el.getAttribute('data-wm-signature') || '';
    if (!sig) return false;
    const state = el.getAttribute('data-wm-readiness');
    if (expectedReady === 'error') return state === 'error';
    return el.getAttribute('data-wm-ready') === expectedReady;
  }, { sel: selector, expectedReady: expected }, { timeout: limit });
  return getReadiness(selector);
}

async function waitScreen(name, timeout) {
  await page.waitForSelector(`[data-wm-screen="${name}"]`, { timeout: timeout || 30000 });
}

async function openLocal(hashPath) {
  await page.goto(localUrl(hashPath), { waitUntil: 'domcontentloaded', timeout: 45000 });
}

function bodyText() {
  return page.evaluate(() => document.body.textContent || '');
}

async function closeTourIfPresent() {
  try {
    const tour = page.locator('[aria-label="Тур по платформе"]');
    if (await tour.count()) {
      await page.keyboard.press('Escape').catch(() => {});
      await page.waitForTimeout(200);
      if (await tour.count()) {
        await tour.getByRole('button', { name: /Пропустить|Закрыть|Начать работу|Понятно/ }).last().click().catch(() => {});
        await page.waitForTimeout(300);
      }
    }
  } catch (error) { /* ignore */ }
}

/* ------------------------------------------------------------------ */
/* Mock calculation fixtures                                           */
/* ------------------------------------------------------------------ */

function mockComparativeResult(value, opts) {
  const options = opts || {};
  const valueNum = Number(value);
  const price = 25200000;
  const area = 300;
  const pricePerM2 = Math.round(price / area);
  const subjectArea = 300;
  const valuePerM2 = Math.round(valueNum / subjectArea);
  const steps = [
    { step_no: 1, code: 'comp.rows', label: 'Отбор расчётных строк', formula: 'validRows = rows where price > 0 and area > 0', inputs: { rows_total: '1', rows_used: '1', rows_excluded: '0' }, output: '1', unit: 'rows', note: 'Строки с нулевой ценой или площадью не участвуют.' },
    { step_no: 2, code: 'comp.row_1.price_per_m2', label: 'Цена 1 м² аналога 1', formula: 'P_i / A_i', inputs: { price: String(price), area_m2: String(area), row_id: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', adj_pct: '0' }, output: String(pricePerM2), unit: 'RUB/m2' },
    { step_no: 3, code: 'comp.row_1.adjustment_factor', label: 'Множитель поправок аналога 1', formula: '1 + (adjTorg + adjLoc + adjRep + adjFlr) / 100', inputs: { adj_torg_pct: '0', adj_loc_pct: '0', adj_rep_pct: '0', adj_flr_pct: '0' }, output: '1', unit: 'ratio', note: 'Поправки складываются алгебраически.' },
    { step_no: 4, code: 'comp.row_1.weight_share', label: 'Нормированный вес аналога 1', formula: 'w_i / Σ w⁺', inputs: { weight: '1', weight_sum: '1' }, output: '1', unit: 'ratio' },
    { step_no: 5, code: 'comp.row_1.contribution', label: 'Вклад аналога 1 в цену 1 м²', formula: '(P_i / A_i) × factor × share', inputs: { price: String(price), area_m2: String(area), row_id: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', adj_pct: '0' }, output: String(pricePerM2), unit: 'RUB/m2' },
    { step_no: 6, code: 'comp.weighted_price_per_m2', label: 'Взвешенная скорректированная цена 1 м²', formula: 'Σ [ (P_i / A_i) × factor_i × share_i ]', inputs: { weight_sum: '1', subject_area_m2: String(subjectArea) }, output: String(valuePerM2), unit: 'RUB/m2' },
    { step_no: 7, code: 'comp.value', label: 'Стоимость по сравнительному подходу', formula: 'round(Σ × S)', inputs: { weighted_price_per_m2: String(valuePerM2), subject_area_m2: String(subjectArea) }, output: String(valueNum), unit: 'RUB', note: 'Единственное округление в формуле (Math.round)' }
  ];
  return {
    approach: 'comparative',
    method_code: 'comparative.real_estate.v1',
    method_version: 1,
    currency: 'RUB',
    value: String(valueNum),
    value_per_m2: String(valuePerM2),
    weighted_price_per_m2: String(valuePerM2),
    rows_used: 1,
    rows_excluded: 0,
    intermediates: {
      'row_1.price_per_m2': String(pricePerM2),
      'row_1.adjustment_sum_pct': '0',
      'row_1.adjustment_factor': '1',
      'row_1.weight_share': '1',
      'row_1.contribution': String(pricePerM2),
      rows_used: '1',
      rows_excluded: '0',
      subject_area_m2: String(subjectArea),
      weight_sum: '1',
      weighted_price_per_m2: String(valuePerM2)
    },
    warnings: options.warnings || ['row_excluded: демонстрационное предупреждение (mock)'],
    rounding: {
      mode: 'half_up_ties_towards_positive_infinity',
      scale: 0,
      currency: 'RUB',
      division_precision: 24,
      note: 'Округление до целых единиц валюты в самом конце расчёта; промежуточные шаги показываются с 6 знаками. (mock)'
    },
    steps,
    result_hash: 'mock-result-hash'
  };
}

function makeMockCalculations() {
  const now = '2026-12-18T14:45:00Z';
  return {
    items: [
      {
        id: 'mock-current-calc',
        project_id: PROJECT_ID,
        revision: 13,
        method_code: 'comparative.real_estate.v1',
        method_version: 1,
        input_hash: 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789',
        status: 'computed',
        result: mockComparativeResult(25200000, { warnings: ['weights_info: демонстрационное предупреждение расчёта (mock)'] }),
        created_at: now,
        approved_at: null,
        is_stale: false,
        project_revision: 13
      },
      {
        id: 'mock-stale-calc',
        project_id: PROJECT_ID,
        revision: 12,
        method_code: 'comparative.real_estate.v1',
        method_version: 1,
        input_hash: 'fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210',
        status: 'computed',
        result: {
          approach: 'comparative',
          method_code: 'comparative.real_estate.v1',
          method_version: 1,
          currency: 'RUB',
          value: '24000000',
          value_per_m2: '80000',
          rows_used: 1,
          rows_excluded: 0,
          warnings: [],
          intermediates: { subject_area_m2: '300' },
          steps: []
        },
        created_at: '2026-12-17T10:00:00Z',
        approved_at: null,
        is_stale: true,
        project_revision: 13
      }
    ]
  };
}

/* ------------------------------------------------------------------ */
/* Main                                                               */
/* ------------------------------------------------------------------ */

let realProject = null;
let mockProjectBase = null;
let readinessRequestBodies = [];

async function main() {
  const launched = await chromium.launch({
    executablePath: chromePath(),
    headless: !HEADED,
    // Local assets + live LAN API: a route-fulfilled document is treated as a
    // public address space by Chromium (Private Network Access), so the PNA
    // checks are disabled for this test harness only (not a product setting).
    args: [
      '--no-sandbox',
      '--disable-web-security',
      '--disable-features=PrivateNetworkAccessRespectPreflightResults,PrivateNetworkAccessSendPreflights,BlockInsecurePrivateNetworkRequests'
    ]
  });
  browser = launched;
  context = await browser.newContext({ locale: 'ru-RU', viewport: { width: 1440, height: 1000 } });
  await context.addInitScript(() => {
    try { localStorage.setItem('ocenka.onboarding.v1', '2026-12-18T00:00:00.000Z'); } catch (error) { /* ignore */ }
  });
  await installHarness(context);
  page = await context.newPage();

  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const location = msg.location ? msg.location() : {};
    const entry = { text: msg.text(), url: location.url || '', line: location.lineNumber || 0 };
    // Deliberate mocked 4xx responses are logged by Chromium as "Failed to load resource".
    if (/Failed to load resource: the server responded with a status of (409|422)/.test(entry.text)) {
      entry.expected = consoleErrorsExpectedNow > 0;
      expectedHttpConsole.push(entry);
    } else {
      consoleErrors.push(entry);
    }
  });
  page.on('pageerror', (error) => pageErrors.push(String(error && error.message ? error.message : error)));
  page.on('request', (req) => {
    const u = new URL(req.url());
    if (u.origin !== BASE_ORIGIN) return;
    const pathname = u.pathname;
    networkLog.push({ method: req.method(), path: pathname });
    if (req.method() === 'POST' && pathname === `/api/v1/projects/${PROJECT_ID}/readiness`) {
      try { readinessRequestBodies.push(req.postDataJSON()); } catch (error) { /* ignore */ }
    }
    if (pathname === '/api/v1/auth/login') loginRequestCount += 1;
  });

  /* ---------------- Login (real OIDC) ---------------- */
  await page.goto(`${BASE}/api/v1/auth/login?tenant=${TENANT_ID}`, { waitUntil: 'domcontentloaded', timeout: 45000 });
  await page.waitForTimeout(700);
  if (page.url().includes('/dex/')) {
    await page.fill('input[name="login"], #login', EMAIL);
    await page.fill('input[name="password"], #password', PASSWORD);
    await Promise.all([
      page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 30000 }).catch(() => null),
      page.click('button[type="submit"], #submit')
    ]);
  }
  // OIDC chain: Dex → /api/v1/auth/callback → "/" → "#/projects". Wait until the
  // callback redirect has completed before asking for /api/v1/me (intercepted
  // network can make the hops slightly slower than a plain page).
  const authDeadline = Date.now() + 25000;
  while (Date.now() < authDeadline) {
    const currentUrl = page.url();
    if (!currentUrl.includes('/dex/') && !currentUrl.includes('/api/v1/auth/')) break;
    await page.waitForTimeout(250);
  }
  await page.waitForTimeout(900);

  let meStatus = 0;
  for (let attempt = 0; attempt < 20 && meStatus !== 200; attempt += 1) {
    try {
      meStatus = await page.evaluate(async () => {
        const r = await fetch('/api/v1/me', { credentials: 'include' });
        return r.status;
      });
    } catch (error) { meStatus = 0; }
    if (meStatus !== 200) await page.waitForTimeout(400);
  }
  if (meStatus !== 200) {
    console.error('Login failed: /api/v1/me → ' + meStatus + ' (url: ' + page.url() + ')');
    process.exitCode = 1;
    await finish('login_failed');
    return;
  }
  console.log('Logged in as ' + EMAIL + ' at ' + BASE);

  /* ---------------- Open local «Методики» ---------------- */
  await openLocal(`/projects/${PROJECT_ID}/methods`);
  await page.waitForFunction(() => typeof window.ProjectMethods === 'function' && typeof window.MethodsCommon === 'object', null, { timeout: 30000 }).catch(() => {});
  await page.waitForSelector(M, { timeout: 30000 });
  await page.waitForFunction(() => document.querySelectorAll('[data-wm-method]').length >= 4, null, { timeout: 20000 });
  await closeTourIfPresent();

  realProject = await page.evaluate(async (pid) => (await fetch('/api/v1/projects/' + pid, { credentials: 'include' })).json(), PROJECT_ID);
  mockProjectBase = realProject;
  console.log('Live project: revision r' + realProject.revision + ', status ' + realProject.status + ', selected_method_code=' + JSON.stringify(realProject.selected_method_code || null));

  /* ================================================================ */
  /* PHASE A. Methods screen: cards, default comparative readiness    */
  /* ================================================================ */

  await check('A1. Маршрут /projects/:id/methods открывает экран «Методики»', async () => {
    assert((await page.evaluate(() => location.hash)).indexOf('/methods') !== -1, 'hash does not contain /methods');
    assert(await page.locator(M).count() === 1, 'methods screen root not found');
    const activeTab = await page.getByRole('tab', { name: 'Методики' }).getAttribute('aria-selected').catch(() => null);
    assert(activeTab === 'true', 'tab «Методики» is not selected (aria-selected=' + activeTab + ')');
    return 'экран и вкладка «Методики» активны';
  });

  await check('A2. В каталоге 4 карточки методик (comparative, income, cost, combined)', async () => {
    const codes = await page.evaluate(() => Array.from(document.querySelectorAll('[data-wm-method]')).map((el) => el.getAttribute('data-wm-method')));
    const expected = ['comparative.real_estate.v1', 'income.real_estate.v1', 'cost.real_estate.ncs.v1', 'combined.real_estate.v1'];
    assert(codes.length === 4, 'expected 4 cards, got ' + codes.length + ' (' + codes.join(', ') + ')');
    expected.forEach((code) => assert(codes.indexOf(code) !== -1, 'missing card ' + code));
    return codes.join(', ');
  });

  await check('A3. Карточки показывают требования: cost/income «Аналоги не требуются», comparative — ≥1 утверждённый, нерассмотренные не блокируют', async () => {
    const cards = await page.evaluate(() => {
      const out = {};
      document.querySelectorAll('[data-wm-method]').forEach((el) => { out[el.getAttribute('data-wm-method')] = el.textContent || ''; });
      return out;
    });
    const cost = normalize(cards['cost.real_estate.ncs.v1']);
    const income = normalize(cards['income.real_estate.v1']);
    const comp = normalize(cards['comparative.real_estate.v1']);
    const comb = normalize(cards['combined.real_estate.v1']);
    assert(cost.includes('Аналоги не требуются'), 'cost card does not say «Аналоги не требуются»');
    assert(income.includes('Аналоги не требуются'), 'income card does not say «Аналоги не требуются»');
    assert(comp.includes('Достаточно ≥1 утверждённого аналога'), 'comparative card lacks «Достаточно ≥1 утверждённого аналога»');
    assert(comb.includes('только при включённом сравнительном подходе'), 'combined card lacks conditional comparables wording');
    Object.keys(cards).forEach((code) => {
      assert(has(cards[code], 'нерассмотренные кандидаты не блокируют расчёт'), code + ': no «нерассмотренные кандидаты не блокируют расчёт»');
    });
    assert(comp.includes('Применимость') && comp.includes('Ограничения'), 'comparative card does not show applicability/limitations');
    assert(cost.includes('Применимость') && cost.includes('Ограничения'), 'cost card does not show applicability/limitations');
    return '4/4 карточки: требования, применимость, ограничения, методические тексты';
  });

  await check('A4. Бейдж выбранной по умолчанию: comparative (project.selected_method_code → comparative fallback)', async () => {
    const selected = await page.evaluate(() => Array.from(document.querySelectorAll('[data-wm-method][data-wm-selected="true"]')).map((el) => el.getAttribute('data-wm-method')));
    assert(selected.length === 1 && selected[0] === 'comparative.real_estate.v1', 'selected cards: ' + JSON.stringify(selected));
    const pressed = await page.locator('[data-wm-method="comparative.real_estate.v1"] [data-wm-select-method]').getAttribute('aria-pressed');
    assert(pressed === 'true', 'comparative button aria-pressed=' + pressed);
    const compText = normalize(await page.locator('[data-wm-method="comparative.real_estate.v1"]').evaluate((el) => el.textContent || ''));
    assert(compText.includes('Выбрана'), 'no «Выбрана» badge on comparative card');
    return 'comparative — выбрана; aria-pressed=true';
  });

  let r0 = null;
  await check('A5. Readiness по умолчанию: comparative ready=true (реальный POST /readiness)', async () => {
    r0 = await waitReadinessSettled(READY_M, 'true', '', 30000);
    assert(r0.state === 'ready', 'readiness state=' + r0.state);
    assert(r0.text.includes('Готов к расчёту'), 'no «Готов к расчёту» title');
    assert(r0.text.includes('Проект готов к расчёту по методике «Сравнительный подход (недвижимость)»'), 'server summary missing');
    assert(r0.conditions.length >= 6, 'conditions rendered: ' + r0.conditions.length);
    const cmpCond = r0.conditions.find((c) => c.key === 'comparables_required');
    assert(cmpCond && cmpCond.ok === 'true', 'comparables_required condition is not ok');
    assert(cmpCond.text.includes('Утверждено аналогов: 5') && cmpCond.text.includes('≥1'), 'comparables_required text: ' + cmpCond.text);
    assert(cmpCond.text.includes('Нерассмотренных кандидатов: 45'), 'condition does not mention 45 unconsidered candidates');
    assert(r0.text.includes('Достаточно ≥1 утверждённого аналога'), 'readiness rules lack explicit comparables text');
    assert(r0.text.includes('Ограничение методики:'), 'warnings do not include method limitations');
    return 'ready=true; условий: ' + r0.conditions.length + '; аналогов 5, нерассмотренных 45';
  });

  await shot(page, '01-methods-comparative-ready.png');

  /* ================================================================ */
  /* PHASE B. cost: required fields, missing, readiness, NCS picker   */
  /* ================================================================ */

  let rCostMissing = null;
  await check('B1. Выбор cost: карточка выбрана, поля cost.* показаны, readiness ready=false с missing cost.n', async () => {
    const before = await getReadiness(READY_M);
    await page.locator('[data-wm-method="cost.real_estate.ncs.v1"] [data-wm-select-method]').click();
    await page.waitForSelector('[data-wm-method="cost.real_estate.ncs.v1"][data-wm-selected="true"]', { timeout: 5000 });
    rCostMissing = await waitReadinessSettled(READY_M, 'false', before.signature, 30000);
    assert(rCostMissing.text.includes('Не готов к расчёту'), 'no «Не готов к расчёту» title');
    const missing = normalize(rCostMissing.text);
    assert(missing.includes('Базовый показатель НЦС'), 'missing list does not contain cost.n label');
    assert(missing.includes('Аналоги не требуются'), 'form/readiness does not say «Аналоги не требуются» for cost');
    const cmpCond = rCostMissing.conditions.find((c) => c.key === 'comparables_required');
    assert(cmpCond && cmpCond.ok === 'true' && cmpCond.text.includes('Методика не требует объектов-аналогов'), 'cost comparables condition: ' + (cmpCond ? cmpCond.text : 'missing'));
    for (const id of ['wm-cost-n', 'wm-cost-m', 'wm-cost-k_per', 'wm-cost-k_reg', 'wm-cost-k_zon', 'wm-cost-k_seis', 'wm-cost-k_f', 'wm-cost-zd', 'wm-cost-k_ind', 'wm-cost-vat_pct', 'wm-cost-rate_code']) {
      assert(await page.locator('#' + id).count() === 1, 'missing field #' + id);
    }
    const formText = normalize(await page.locator('#wm-parameters').evaluate((el) => el.textContent || ''));
    assert(formText.includes('Аналоги не требуются'), 'cost form note lacks «Аналоги не требуются»');
    assert(formText.includes('Подбор по таблицам НЦС'), 'NCS picker block not rendered');
    assert(await page.locator(`[data-wm-method="cost.real_estate.ncs.v1"] [data-wm-select-method]`).getAttribute('aria-pressed') === 'true', 'cost button aria-pressed not true');
    return 'ready=false; missing: ' + (rCostMissing.text.match(/Не хватает данных[^\n]*/) || ['—'])[0];
  });

  await check('B2. Площадь объекта (300 м²) подставлена в cost.m; NCS-таблица загружена', async () => {
    await page.waitForFunction(() => { const el = document.querySelector('#wm-cost-m'); return el && String(el.value).trim() !== ''; }, null, { timeout: 12000 });
    const mValue = await page.inputValue('#wm-cost-m');
    assert(mValue === '300', 'cost.m prefilled value = ' + JSON.stringify(mValue) + ' (expected 300 from asset area)');
    await page.waitForSelector('[data-wm-ncs="ready"]', { timeout: 15000 });
    const options = await page.evaluate(() => { const s = document.querySelector('#wm-ncs-base'); return s ? Array.from(s.options).map((o) => o.textContent) : []; });
    assert(options.some((o) => o.includes('01-02-001-01')), 'NCS base-rate select has no row 01-02-001-01');
    const coeffSelects = await page.locator('.wm-ncs__coeffs select').count();
    assert(coeffSelects === 5, 'NCS coefficient pickers rendered: ' + coeffSelects + ' (expected 5)');
    return 'cost.m=300; таблица НЦС 2025 загружена, строк: ' + (options.length - 1) + '; подборщиков коэффициентов: ' + coeffSelects;
  });

  await shot(page, '02-methods-cost-missing.png');

  await check('A6. Доступность: поля имеют label, карточки — aria-labelledby, readiness — aria-live/aria-busy, выбор — aria-pressed', async () => {
    const a11y = await page.evaluate(() => {
      const inputs = Array.from(document.querySelectorAll('#wm-parameters input, #wm-parameters select, #wm-parameters textarea'));
      const unlabeled = inputs.filter((el) => !(el.labels && el.labels.length) && !el.getAttribute('aria-label') && !el.getAttribute('aria-labelledby')).map((el) => el.id || el.name || el.tagName);
      const cards = Array.from(document.querySelectorAll('[data-wm-method]'));
      const cardsWithoutName = cards.filter((card) => {
        const id = card.getAttribute('aria-labelledby');
        return !id || !document.getElementById(id);
      }).length;
      const panel = document.querySelector('[data-wm-readiness]');
      const pressed = Array.from(document.querySelectorAll('[data-wm-select-method]')).map((b) => b.getAttribute('aria-pressed'));
      return {
        inputCount: inputs.length,
        unlabeled,
        cardsWithoutName,
        ariaLive: panel ? panel.getAttribute('aria-live') : null,
        ariaBusy: panel ? panel.getAttribute('aria-busy') : null,
        pressed
      };
    });
    assert(a11y.inputCount >= 10, 'not enough labelled controls found: ' + a11y.inputCount);
    assert(a11y.unlabeled.length === 0, 'controls without label: ' + JSON.stringify(a11y.unlabeled));
    assert(a11y.cardsWithoutName === 0, 'method cards without valid aria-labelledby: ' + a11y.cardsWithoutName);
    assert(a11y.ariaLive === 'polite', 'readiness aria-live=' + a11y.ariaLive);
    assert(a11y.ariaBusy === 'false', 'readiness aria-busy=' + a11y.ariaBusy);
    assert(a11y.pressed.every((value) => value === 'true' || value === 'false'), 'aria-pressed missing on method buttons: ' + JSON.stringify(a11y.pressed));
    return 'полей с label: ' + a11y.inputCount + '; карточек с aria-labelledby: 4; readiness aria-live=polite; aria-pressed у 4 кнопок';
  });

  await check('B3. Ввод cost.n=56820 делает readiness ready=true; числа уходят в readiness числами', async () => {
    const before = await getReadiness(READY_M);
    await page.fill('#wm-cost-n', '56820');
    const ready = await waitReadinessSettled(READY_M, 'true', before.signature, 30000);
    assert(ready.state === 'ready', 'state=' + ready.state);
    assert(ready.text.includes('Проект готов к расчёту по методике «Затратный подход по НЦС»'), 'cost ready summary missing');
    const last = readinessRequestBodies[readinessRequestBodies.length - 1];
    assert(last && last.method_code === 'cost.real_estate.ncs.v1', 'last readiness request is not for cost');
    assert(last.parameters && last.parameters.cost && last.parameters.cost.n === 56820, 'cost.n was not sent as number 56820: ' + JSON.stringify(last.parameters));
    assert(typeof last.parameters.cost.n === 'number' && typeof last.parameters.cost.m === 'number', 'cost.n/m are not numbers');
    assert(last.parameters.cost.k_ind === 1 && last.parameters.cost.vat_pct === 20, 'documented defaults are not numbers');
    assert(!last.parameters.income, 'cost request unexpectedly includes income params');
    return 'ready=true; POST readiness: ' + JSON.stringify(last.parameters.cost);
  });

  let rCostNcs = null;
  await check('B4. Очистка cost.n возвращает ready=false; выбор строки НЦС подставляет N=56820, M=1050, rate_code=01-02-001-01 и снова ready=true', async () => {
    let before = await getReadiness(READY_M);
    await page.fill('#wm-cost-n', '');
    const cleared = await waitReadinessSettled(READY_M, 'false', before.signature, 30000);
    assert(cleared.state === 'not-ready', 'after clearing cost.n state=' + cleared.state);
    before = cleared;
    const optionValue = await page.evaluate(() => {
      const sel = document.querySelector('#wm-ncs-base');
      if (!sel) return null;
      const opt = Array.from(sel.options).find((o) => (o.textContent || '').includes('01-02-001-01'));
      return opt ? opt.value : null;
    });
    assert(optionValue != null, 'NCS option 01-02-001-01 not found');
    await page.selectOption('#wm-ncs-base', optionValue);
    await page.waitForFunction(() => {
      const n = document.querySelector('#wm-cost-n'); const m = document.querySelector('#wm-cost-m'); const rc = document.querySelector('#wm-cost-rate_code');
      return n && m && rc && n.value === '56820' && m.value === '1050' && rc.value === '01-02-001-01';
    }, null, { timeout: 8000 });
    rCostNcs = await waitReadinessSettled(READY_M, 'true', before.signature, 30000);
    assert(rCostNcs.state === 'ready', 'after NCS pick state=' + rCostNcs.state);
    const formText = normalize(await page.locator('#wm-parameters').evaluate((el) => el.textContent || ''));
    assert(formText.includes('Подставлено из строки 01-02-001-01'), 'NCS applied note missing');
    assert(formText.includes('N = 56820') && formText.includes('M = 1050'), 'NCS applied note values: ' + (formText.match(/Подставлено[^.]*\./) || ['—'])[0]);
    return 'N=56820, M=1050, rate_code=01-02-001-01; ready=true';
  });

  await shot(page, '03-methods-cost-ncs-ready.png');

  /* ================================================================ */
  /* PHASE C. income: required fields, missing, no comparables        */
  /* ================================================================ */

  let rIncome = null;
  await check('C1. Выбор income: readiness ready=false, missing income.*, «Аналоги не требуются»', async () => {
    const before = await getReadiness(READY_M);
    await page.locator('[data-wm-method="income.real_estate.v1"] [data-wm-select-method]').click();
    rIncome = await waitReadinessSettled(READY_M, 'false', before.signature, 30000);
    assert(rIncome.text.includes('Не готов к расчёту'), 'income is not shown as not ready');
    const text = normalize(rIncome.text);
    ['Рыночная арендная ставка', 'Недозагрузка', 'Операционные расходы', 'Ставка капитализации'].forEach((needle) => {
      assert(text.includes(needle), 'income missing list lacks «' + needle + '»');
    });
    assert(text.includes('Аналоги не требуются'), 'income readiness does not say «Аналоги не требуются»');
    for (const id of ['wm-income-area_m2', 'wm-income-rent_per_m2_month', 'wm-income-vacancy_pct', 'wm-income-opex_pct', 'wm-income-cap_rate_pct']) {
      assert(await page.locator('#' + id).count() === 1, 'missing income field #' + id);
    }
    assert(await page.locator('#wm-cost-n').count() === 0, 'cost fields must be hidden for income method');
    const formText = normalize(await page.locator('#wm-parameters').evaluate((el) => el.textContent || ''));
    assert(formText.includes('Аналоги не требуются'), 'income form note lacks «Аналоги не требуются»');
    assert(formText.includes('PGI = площадь × ставка × 12'), 'income formula hint missing');
    return 'ready=false; missing: ' + (text.match(/Не хватает данных[^\n]*/) || ['—'])[0];
  });

  await check('C2. income.area_m2 подставлена из площади объекта (300) и отправлена числом', async () => {
    await page.waitForFunction(() => { const el = document.querySelector('#wm-income-area_m2'); return el && String(el.value).trim() !== ''; }, null, { timeout: 12000 });
    const areaValue = await page.inputValue('#wm-income-area_m2');
    assert(areaValue === '300', 'income.area_m2 prefilled value = ' + JSON.stringify(areaValue));
    const last = readinessRequestBodies[readinessRequestBodies.length - 1];
    assert(last && last.method_code === 'income.real_estate.v1', 'last readiness request is not for income');
    assert(last.parameters && last.parameters.income && last.parameters.income.area_m2 === 300, 'income.area_m2 is not sent as number 300: ' + JSON.stringify(last.parameters));
    assert(!Object.prototype.hasOwnProperty.call(last.parameters.income, 'rent_per_m2_month'), 'empty income field must not be sent');
    return 'income.area_m2=300 (number); пустые поля не отправлены';
  });

  await shot(page, '04-methods-income-missing.png');

  /* ================================================================ */
  /* PHASE D. combined: applied/weights + conditional fields          */
  /* ================================================================ */

  let rCombined = null;
  await check('D1. Выбор combined: applied-чекбоксы и weights; поля income/cost условны; readiness ready=false', async () => {
    const before = await getReadiness(READY_M);
    await page.locator('[data-wm-method="combined.real_estate.v1"] [data-wm-select-method]').click();
    rCombined = await waitReadinessSettled(READY_M, 'false', before.signature, 30000);
    for (const id of ['wm-applied-comp', 'wm-applied-income', 'wm-applied-cost', 'wm-weights-comp', 'wm-weights-income', 'wm-weights-cost']) {
      assert(await page.locator('#' + id).count() === 1, 'missing combined control #' + id);
    }
    // Locate by input name (stable also if the combined section uses a prefixed id).
    assert(await page.locator('#wm-parameters [name="income.rent_per_m2_month"]').count() === 1, 'income fields hidden though applied.income=true');
    assert(await page.locator('#wm-parameters [name="cost.n"]').count() === 1, 'cost fields hidden though applied.cost=true');
    const text = normalize(rCombined.text);
    // cost.n=56820 / cost.m=1050 were kept from the cost phase, so only the
    // income parameters are missing here; combined must report them as missing.
    assert(text.includes('Рыночная арендная ставка'), 'combined missing does not include income fields: ' + text.slice(0, 600));
    assert(await page.inputValue('#wm-parameters [name="cost.n"]') === '56820', 'combined cost.n value is not preserved');
    const formText = normalize(await page.locator('#wm-parameters').evaluate((el) => el.textContent || ''));
    assert(formText.includes('Аналоги нужны только при включённом сравнительном подходе'), 'combined note about conditional comparables missing');
    return 'ready=false; applied.comp/income/cost + weights.* присутствуют; income/cost поля видны при applied=true';
  });

  await check('D2. Снятие applied.income и applied.cost скрывает их поля; combined только со сравнительным — ready=true', async () => {
    let before = await getReadiness(READY_M);
    // The native checkbox is visually hidden inside P.Checkbox; click its label.
    await page.locator('label.ock-check:has(#wm-applied-income)').click();
    await page.locator('label.ock-check:has(#wm-applied-cost)').click();
    assert(!(await page.isChecked('#wm-applied-income')), 'applied.income is still checked after click');
    assert(!(await page.isChecked('#wm-applied-cost')), 'applied.cost is still checked after click');
    await page.waitForFunction(() => !document.querySelector('#wm-parameters [name="income.rent_per_m2_month"]') && !document.querySelector('#wm-parameters [name="cost.n"]'), null, { timeout: 6000 });
    const ready = await waitReadinessSettled(READY_M, 'true', before.signature, 30000);
    assert(ready.state === 'ready', 'combined (comparative only) state=' + ready.state + '; text=' + normalize(ready.text).slice(0, 400));
    const last = readinessRequestBodies[readinessRequestBodies.length - 1];
    assert(last && last.method_code === 'combined.real_estate.v1', 'last readiness request is not combined');
    assert(last.parameters.applied && last.parameters.applied.income === false && last.parameters.applied.cost === false && last.parameters.applied.comp === true, 'applied flags: ' + JSON.stringify(last.parameters.applied));
    return 'поля income/cost скрыты; applied=' + JSON.stringify(last.parameters.applied) + '; ready=true';
  });

  await check('D3. Возврат к cost сохраняет введённые значения (N=56820, M=1050) и ready=true', async () => {
    const before = await getReadiness(READY_M);
    await page.locator('[data-wm-method="cost.real_estate.ncs.v1"] [data-wm-select-method]').click();
    const ready = await waitReadinessSettled(READY_M, 'true', before.signature, 30000);
    assert(await page.inputValue('#wm-cost-n') === '56820', 'cost.n lost after switching methods');
    assert(await page.inputValue('#wm-cost-m') === '1050', 'cost.m lost after switching methods');
    assert(ready.state === 'ready', 'cost state after switch=' + ready.state);
    return 'cost.n=56820, cost.m=1050 сохранены; ready=true';
  });

  /* ================================================================ */
  /* PHASE E. Save method: mock PUT (409 conflict, success, 409 text) */
  /* ================================================================ */

  await check('E1. PUT /method: 409 revision_conflict → сообщение, автоперечитывание проекта, введённые параметры не потеряны', async () => {
    putMode = 'conflict';
    consoleErrorsExpectedNow += 1;
    await page.locator('[data-wm-save]').click();
    await page.waitForFunction(() => {
      const el = document.querySelector('.wm-screen');
      return el && /Конфликт версий/.test(document.body.textContent) && /Данные проекта перечитаны/.test(document.body.textContent);
    }, null, { timeout: 15000 });
    assert(putBodies.length === 1, 'PUT count=' + putBodies.length);
    const body = putBodies[0];
    assert(body.method_code === 'cost.real_estate.ncs.v1', 'PUT method_code=' + body.method_code);
    assert(body.method_version === 1, 'PUT method_version=' + body.method_version);
    assert(body.expected_revision === realProject.revision, 'PUT expected_revision=' + body.expected_revision + ', live r' + realProject.revision);
    assert(body.parameters && body.parameters.cost, 'PUT parameters.cost missing');
    assert(body.parameters.cost.n === 56820 && body.parameters.cost.m === 1050, 'PUT cost n/m not numbers: ' + JSON.stringify(body.parameters.cost));
    assert(body.parameters.cost.rate_code === '01-02-001-01', 'PUT rate_code=' + body.parameters.cost.rate_code);
    assert(body.parameters.cost.k_per === 1 && body.parameters.cost.k_ind === 1 && body.parameters.cost.vat_pct === 20, 'PUT defaults not numeric');
    assert(await page.inputValue('#wm-cost-n') === '56820', 'cost.n lost after conflict reload');
    assert(await page.inputValue('#wm-cost-m') === '1050', 'cost.m lost after conflict reload');
    const banner = normalize(await page.locator('.banner--warning').first().evaluate((el) => el.textContent || '').catch(() => ''));
    assert(banner.includes('Конфликт версий'), 'conflict banner missing');
    assert(banner.includes('Данные проекта перечитаны'), 'conflict banner does not confirm reload: ' + banner.slice(0, 300));
    assert(banner.includes('ожидалась ревизия 12, актуальная — 13'), 'server text of revision_conflict is not shown');
    return 'PUT r' + body.expected_revision + ' → 409 revision_conflict; проект перечитан; параметры сохранены в форме';
  });

  await scrollLocator(page.locator('.banner--warning').first());
  await shot(page, '05-save-conflict-mock.png');

  await check('E2. «Повторить сохранение»: PUT r13 → успех (mock r14), UI показывает сохранение и новую ревизию', async () => {
    putMode = 'success';
    consoleErrorsExpectedNow = Math.max(0, consoleErrorsExpectedNow - 1); // the 409 response was already consumed above
    await page.getByRole('button', { name: 'Повторить сохранение' }).click();
    await page.waitForFunction(() => {
      const bar = document.querySelector('[data-wm-save-state]');
      return bar && bar.getAttribute('data-wm-save-state') === 'saved';
    }, null, { timeout: 15000 });
    await page.waitForFunction(() => /Ревизия проекта увеличена до r14/.test(document.body.textContent), null, { timeout: 8000 });
    assert(putBodies.length === 2, 'PUT count=' + putBodies.length);
    assert(putBodies[1].expected_revision === realProject.revision, 'retry expected_revision=' + putBodies[1].expected_revision);
    assert(mockProject && mockProject.revision === 14 && mockProject.selected_method_code === 'cost.real_estate.ncs.v1', 'mock project not updated');
    const heroMeta = normalize(await page.locator('.wm-hero__meta').evaluate((el) => el.textContent || ''));
    assert(heroMeta.includes('r14'), 'hero revision is not r14: ' + heroMeta);
    const savedCard = await page.locator('[data-wm-method="cost.real_estate.ncs.v1"]').getAttribute('data-wm-persisted');
    assert(savedCard === 'true', 'cost card data-wm-persisted=' + savedCard);
    const barText = normalize(await page.locator('.wm-savebar').evaluate((el) => el.textContent || ''));
    assert(barText.includes('Методика и параметры сохранены'), 'savebar missing saved title');
    assert(barText.includes('Прежние расчёты не перезаписаны'), 'savebar missing history-protection wording');
    return 'PUT r13 → 200 (mock r14); «Методика и параметры сохранены», r14, карточка «Сохранена в проекте»';
  });

  await scrollToTop();
  await shot(page, '06-save-success-mock.png');

  await check('E3. Не-revision 409 при сохранении показывается текстом сервера (не «Конфликт версий»)', async () => {
    putMode = 'workflow409';
    consoleErrorsExpectedNow = 1;
    await page.fill('#wm-cost-n', '57000');
    await page.locator('[data-wm-save]').click();
    await page.waitForFunction(() => /Проект в архиве: изменения методики запрещены/.test(document.body.textContent), null, { timeout: 15000 });
    await scrollLocator(page.locator('.banner--error').first());
    await shot(page, '06b-save-error-server-text.png');
    const saveState = await page.locator('[data-wm-save-state]').getAttribute('data-wm-save-state');
    assert(saveState === 'error', 'save state=' + saveState);
    const text = normalize(await bodyText());
    assert(text.includes('Проект в архиве: изменения методики запрещены.'), 'server detail not displayed');
    assert(!text.includes('Конфликт версий: данные уже изменились — сохранение не выполнено'), 'non-revision 409 was rendered as revision conflict');
    assert(putBodies.length === 3, 'PUT count=' + putBodies.length);
    return 'показан detail сервера «Проект в архиве: изменения методики запрещены.»; без панели «Конфликт версий»';
  });

  // Reset mock state; reload so the calculation tab starts from the real r13 project.
  mockProject = null;
  putMode = 'success';
  calcPostMode = 'passthrough';
  mockCalcList = null;
  jobReply = null;
  consoleErrorsExpectedNow = 0;

  /* ================================================================ */
  /* PHASE F. Calculation tab: page readiness + run modal             */
  /* ================================================================ */

  await openLocal(`/projects/${PROJECT_ID}/calculation`);
  await page.waitForSelector(C, { timeout: 30000 });
  await closeTourIfPresent();

  await check('F1. Вкладка «Расчёты»: readiness выбранной методики (comparative) показан до открытия окна — ready=true', async () => {
    const ready = await waitReadinessSettled(READY_C, 'true', '', 30000);
    assert(ready.text.includes('Готов к расчёту'), 'page-level readiness not shown as ready');
    assert(ready.text.includes('Сравнительный подход (недвижимость)'), 'readiness method title missing');
    const text = normalize(await bodyText());
    assert(text.includes('Расчётов пока нет') || text.includes('Результат расчёта'), 'calculation tab content missing');
    assert(text.includes('Методика для расчёта'), '«Методика для расчёта» block missing');
    return 'ready=true; панель готовности отображается на странице до открытия окна';
  });

  await shot(page, '07-calculation-page-ready.png');

  let modalComparativeOk = false;
  await check('F2. Окно «Выполнить расчёт»: readiness comparative ready=true, кнопка «Запустить расчёт» enabled', async () => {
    await page.locator('[data-wm-open-run]').first().click();
    await page.waitForSelector(DIALOG, { timeout: 8000 });
    await page.waitForSelector(DIALOG + ' [data-wm-run-modal]', { timeout: 5000 });
    const ready = await waitReadinessCurrent(READY_D, 'true', 20000);
    assert(ready.text.includes('Готов к расчёту'), 'modal readiness not ready');
    const enabled = await page.locator('[data-wm-run-submit]').isEnabled();
    assert(enabled, '«Запустить расчёт» is disabled when comparative is ready');
    const dialogText = normalize(await page.locator(DIALOG).evaluate((el) => el.textContent || ''));
    assert(dialogText.includes('Можно запускать расчёт'), 'gate does not say «Можно запускать расчёт»');
    assert(dialogText.includes('Параметры не требуются'), 'comparative note inside modal missing');
    const footnote = normalize(await page.locator('#wm-run-footnote').evaluate((el) => el.textContent || ''));
    assert(footnote.includes('Можно запускать расчёт'), 'footer reason is not shown next to button: ' + footnote);
    modalComparativeOk = true;
    return 'readiness ready; кнопка enabled; причина в футере: «Можно запускать расчёт»';
  });

  await shot(page, '08-run-modal-comparative.png');

  let rModalCost = null;
  await check('F3. Переключение на cost в окне: readiness ready=false, кнопка disabled, причина и missing рядом с кнопкой', async () => {
    const before = await getReadiness(READY_D);
    await page.selectOption('#calc-method', 'cost.real_estate.ncs.v1');
    rModalCost = await waitReadinessSettled(READY_D, 'false', before.signature, 30000);
    assert(rModalCost.text.includes('Не готов к расчёту'), 'modal readiness does not show «Не готов к расчёту»');
    const disabled = await page.locator('[data-wm-run-submit]').isDisabled();
    assert(disabled, '«Запустить расчёт» must be disabled when cost has no N');
    const dialogText = normalize(await page.locator(DIALOG).evaluate((el) => el.textContent || ''));
    assert(dialogText.includes('Запуск расчёта недоступен'), 'gate title «Запуск расчёта недоступен» missing');
    assert(dialogText.includes('Базовый показатель НЦС'), 'missing cost.n label not shown in modal');
    assert(dialogText.includes('Аналоги не требуются'), 'cost modal does not say «Аналоги не требуются»');
    assert(await page.locator('#calc-cost-n').count() === 1, 'cost fields not rendered in modal');
    assert(await page.locator('#calc-cost-m').count() === 1, 'cost.m field missing in modal');
    const footnote = normalize(await page.locator('#wm-run-footnote').evaluate((el) => el.textContent || ''));
    assert(footnote.includes('Запуск расчёта недоступен'), 'footer reason missing: ' + footnote);
    assert(footnote.includes('Базовый показатель НЦС'), 'footer note does not list missing: ' + footnote);
    assert(dialogText.includes('Заполнить параметры расчёта') || dialogText.includes('Перейти к разделу'), 'next_actions buttons are not rendered in modal');
    return 'ready=false; кнопка disabled; в футере: ' + footnote.slice(0, 160);
  });

  await shot(page, '09-run-modal-cost-blocked.png');

  await check('F4. Заполнение cost.n=56820 в окне включает кнопку (readiness ready=true)', async () => {
    const before = await getReadiness(READY_D);
    await page.fill('#calc-cost-n', '56820');
    const ready = await waitReadinessSettled(READY_D, 'true', before.signature, 30000);
    assert(ready.state === 'ready', 'modal cost state=' + ready.state);
    const enabled = await page.locator('[data-wm-run-submit]').isEnabled();
    assert(enabled, 'submit button still disabled after cost.n filled');
    const footnote = normalize(await page.locator('#wm-run-footnote').evaluate((el) => el.textContent || ''));
    assert(footnote.includes('Можно запускать расчёт'), 'footer reason not updated: ' + footnote);
    return 'cost.n=56820 → ready=true, кнопка enabled';
  });

  await shot(page, '10-run-modal-cost-ready.png');

  await check('F5. Возврат на comparative в окне: поля скрыты, кнопка снова enabled; 422-ответ показывается текстом сервера', async () => {
    const before = await getReadiness(READY_D);
    await page.selectOption('#calc-method', 'comparative.real_estate.v1');
    const ready = await waitReadinessSettled(READY_D, 'true', before.signature, 30000);
    assert(ready.state === 'ready', 'comparative state=' + ready.state);
    assert(await page.locator('#calc-cost-n').count() === 0, 'cost fields still visible for comparative');
    assert(await page.locator('[data-wm-run-submit]').isEnabled(), 'submit disabled for comparative');
    // 422 mock: server detail must be shown as text, not as "Конфликт версий".
    calcPostMode = 'error422';
    consoleErrorsExpectedNow = 1;
    await page.locator('[data-wm-run-submit]').click();
    await page.waitForFunction(() => /значение должно быть больше нуля/.test(document.body.textContent), null, { timeout: 15000 });
    const dialogText = normalize(await page.locator(DIALOG).evaluate((el) => el.textContent || ''));
    assert(dialogText.includes('Базовый показатель НЦС, ₽/м²: значение должно быть больше нуля'), '422 server text not shown: ' + dialogText.slice(0, 400));
    assert(!dialogText.includes('Конфликт версий: данные уже изменились'), '422 was rendered as revision conflict');
    assert(calcPostBodies.length === 1 && calcPostBodies[0].mode === 'error422', 'POST attempts: ' + JSON.stringify(calcPostBodies.map((x) => x.mode)));
    assert(calcPostBodies[0].body.method_code === 'comparative.real_estate.v1', '422 request method_code=' + calcPostBodies[0].body.method_code);
    assert(await page.locator(DIALOG).count() === 1, 'dialog closed after 422 (must stay open)');
    // Wait for readiness reload triggered by the error, then dismiss error.
    await waitReadinessCurrent(READY_D, 'true', 20000).catch(() => {});
    const closeBanner = page.locator(DIALOG + ' .banner--error button[aria-label="Скрыть сообщение"]').first();
    if (await closeBanner.count()) await closeBanner.click().catch(() => {});
    await page.waitForFunction(() => !/значение должно быть больше нуля/.test(document.body.textContent), null, { timeout: 5000 }).catch(() => {});
    return 'comparative готов; 422: текст сервера показан, окно не закрылось';
  });

  await check('F5b. 409 revision_conflict при запуске: окно остаётся, проект перечитан, методика сохранена, кнопка снова активна', async () => {
    calcPostMode = 'conflict';
    consoleErrorsExpectedNow = 1;
    const beforeCount = calcPostBodies.length;
    await page.locator('[data-wm-run-submit]').click();
    await page.waitForFunction(() => /Конфликт версий: данные уже изменились — расчёт не запущен/.test(document.body.textContent), null, { timeout: 15000 });
    await page.waitForFunction(() => /Данные проекта перечитаны/.test(document.body.textContent), null, { timeout: 15000 });
    assert(await page.locator(DIALOG).count() === 1, 'dialog closed after 409 (must stay open)');
    assert(calcPostBodies.length === beforeCount + 1, 'POST count after conflict=' + calcPostBodies.length);
    const attempt = calcPostBodies[calcPostBodies.length - 1];
    assert(attempt.mode === 'conflict', 'attempt mode=' + attempt.mode);
    assert(attempt.body.expected_revision === realProject.revision, 'conflict POST expected_revision=' + attempt.body.expected_revision);
    const dialogText = normalize(await page.locator(DIALOG).evaluate((el) => el.textContent || ''));
    assert(dialogText.includes('ожидалась ревизия 12, актуальная — 13'), 'server revision_conflict text missing');
    assert(dialogText.includes('Введённые параметры'), 'no note that entered parameters are preserved');
    assert(dialogText.includes('Перечитать данные'), 'no «Перечитать данные» action');
    assert(await page.locator('#calc-method').inputValue() === 'comparative.real_estate.v1', 'method lost after conflict reload');
    // Readiness is reloaded after the conflict; the submit button becomes active again when it settles.
    await page.waitForFunction(() => { const b = document.querySelector('[data-wm-run-submit]'); return b && !b.disabled; }, null, { timeout: 20000 });
    return '409 revision_conflict: окно открыто, проект перечитан (r13), comparative сохранён, кнопка снова активна';
  });

  await check('F6. Запуск comparative (mock 202 + job succeeded): POST содержит method_code, expected_revision и overrides={}', async () => {
    calcPostMode = 'accept';
    consoleErrorsExpectedNow = 0;
    jobReply = {
      id: 'mock-job-0001', project_id: PROJECT_ID, type: 'valuation', status: 'succeeded', progress: 100,
      input_revision: realProject.revision, result_ref: null, error_code: null, error_detail: null,
      attempts: 1, created_at: '2026-12-18T15:00:00Z', updated_at: '2026-12-18T15:00:01Z'
    };
    const beforeCount = calcPostBodies.length;
    const enabledBefore = await page.locator('[data-wm-run-submit]').isEnabled();
    assert(enabledBefore, 'submit not enabled before mocked 202');
    await page.locator('[data-wm-run-submit]').click();
    await page.waitForFunction(() => !document.querySelector('[role="dialog"]'), null, { timeout: 15000 });
    await page.waitForFunction(() => document.querySelectorAll('[data-wm-open-run]').length > 0, null, { timeout: 15000 });
    await page.waitForTimeout(600);
    assert(calcPostBodies.length === beforeCount + 1, 'POST count=' + calcPostBodies.length);
    const accepted = calcPostBodies[calcPostBodies.length - 1];
    assert(accepted.mode === 'accept', 'last POST mode=' + accepted.mode);
    const body = accepted.body;
    assert(body.method_code === 'comparative.real_estate.v1', 'POST method_code=' + body.method_code);
    assert(body.method_version === 1, 'POST method_version=' + body.method_version);
    assert(body.expected_revision === realProject.revision, 'POST expected_revision=' + body.expected_revision + ' (live r' + realProject.revision + ')');
    assert(body.overrides && typeof body.overrides === 'object', 'POST overrides missing');
    assert(Object.keys(body.overrides).length === 0, 'comparative overrides should be empty: ' + JSON.stringify(body.overrides));
    assert(jobRequests.length >= 1, 'job was not polled');
    assert(safetyViolations.length === 0, 'safety violations: ' + safetyViolations.join('; '));
    return 'POST 202: method=' + body.method_code + ', expected_revision=' + body.expected_revision + ', overrides=' + JSON.stringify(body.overrides) + '; job опрошен';
  });

  // allow the reloads scheduled by job onSuccess to settle; then reset job mock
  await page.waitForTimeout(500);
  jobReply = null;
  calcPostMode = 'passthrough';

  /* ================================================================ */
  /* PHASE G. Mocked history: stale/current, rich result rendering    */
  /* ================================================================ */

  mockCalcList = makeMockCalculations();
  await openLocal(`/projects/${PROJECT_ID}/calculation`);
  await page.waitForSelector(C, { timeout: 30000 });
  await page.waitForSelector(C + ' .ock-table tbody tr', { timeout: 20000 }).catch(() => {});
  await closeTourIfPresent();
  await waitReadinessCurrent(READY_C, 'true', 25000).catch(() => {});

  await check('G1. История: «Актуален для r13» и «Устарел» (r12 → r13), плашка устаревшего расчёта с полным текстом', async () => {
    const text = normalize(await bodyText());
    assert(text.includes('Актуален для r13'), 'history lacks «Актуален для r13»');
    assert(text.includes('Устарел'), 'history lacks «Устарел» badge');
    const staleBlock = await page.locator('[data-wm-history-stale-block]').allTextContents();
    assert(staleBlock.length === 1, 'stale block count=' + staleBlock.length);
    const staleText = normalize(staleBlock.join(' '));
    assert(staleText.includes('Расчёт устарел: выполнен на r12, текущая ревизия r13; изменились данные/аналоги — выполните новый расчёт.'), 'stale message text mismatch: ' + staleText);
    assert(await page.locator('[data-wm-history-stale="true"]').count() === 1, 'stale history cell count');
    assert(await page.locator('[data-wm-history-stale="false"]').count() === 1, 'current history cell count');
    return 'ячейки «Актуален для r13» / «Устарел» + плашка «Расчёт устарел: выполнен на r12, текущая ревизия r13; …»';
  });

  await check('G2. Результат актуального расчёта: итог, методика/версия/дата, шаги, использованные аналоги, коэффициенты, предупреждения', async () => {
    const text = normalize(await bodyText());
    assert(text.includes('Результат расчёта r13'), 'result title r13 missing');
    assert(text.includes('25 200 000'), 'result value 25 200 000 missing');
    assert(text.includes('Сравнительный подход (недвижимость)'), 'method name missing in result');
    assert(text.includes('v1'), 'method version missing');
    assert(text.includes('Ревизия расчёта') && text.includes('Текущая ревизия проекта'), 'revision details missing');
    assert(text.includes('Шаги расчёта'), 'steps heading missing');
    assert(text.includes('Цена 1 м² аналога 1'), 'step label missing');
    assert(text.includes('P_i / A_i'), 'step formula missing');
    assert(text.includes('84 000'), 'step output 84 000 missing');
    assert(text.includes('Использованные аналоги'), 'used comparables section missing');
    assert(await page.locator('[data-wm-used-comparables]').count() === 1, 'used comparables block count');
    const usedText = normalize(await page.locator('[data-wm-used-comparables]').evaluate((el) => el.textContent || ''));
    assert(usedText.includes('aaaaaaaa-aaa') || usedText.includes('aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'), 'used comparable row_id missing');
    assert(usedText.includes('25 200 000'), 'used comparable price 25 200 000 missing');
    assert(text.includes('Промежуточные величины и коэффициенты'), 'intermediates heading missing');
    assert(await page.locator('[data-wm-intermediates]').count() === 1, 'intermediates block count');
    assert(text.includes('Взвешенная цена 1 м²'), 'weighted price label missing');
    assert(text.includes('Предупреждения расчёта'), 'warnings heading missing');
    assert(text.includes('weights_info: демонстрационное предупреждение расчёта (mock)'), 'warning text missing');
    assert(text.includes('Ограничения методики'), 'method limitations block missing');
    assert(text.includes('Правила округления'), 'rounding details missing');
    const approveEnabled = await page.getByRole('button', { name: 'Утвердить расчёт' }).first().isEnabled();
    assert(approveEnabled, 'approve must be enabled for non-stale computed calculation');
    return 'итог 25 200 000 ₽, 7 шагов, 1 аналог (row_id/цена/площадь/доля/вклад), intermediates, warnings, ограничения';
  });

  await scrollToSelector('.wm-stale-note');
  await shot(page, '11-result-current-mock.png');
  await scrollLocator(page.locator('.wm-steps-table').first());
  await shot(page, '11b-result-steps-mock.png');
  await scrollToSelector('.wm-used');
  await shot(page, '11c-result-used-mock.png');
  await scrollToSelector('.wm-intermediates');
  await shot(page, '11d-result-intermediates-mock.png');
  await scrollLocator(page.getByRole('heading', { name: 'История расчётов' }));
  await shot(page, '11e-history-mock.png');

  await check('G3. Открытие устаревшего расчёта: баннер «Расчёт устарел…», кнопка «Утвердить расчёт» disabled, история не перезаписана', async () => {
    const staleRow = page.locator(C + ' .ock-table tbody tr').filter({ hasText: 'r12' }).first();
    assert(await staleRow.count() === 1, 'stale history row not found');
    const rowApprove = staleRow.getByRole('button', { name: 'Утвердить' });
    assert(await rowApprove.count() === 1 && await rowApprove.isDisabled(), 'approve in stale history row must be disabled');
    await staleRow.getByRole('button', { name: 'Открыть' }).click();
    await page.waitForSelector('[data-wm-stale="true"]', { timeout: 8000 });
    const text = normalize(await bodyText());
    assert(text.includes('Результат расчёта r12'), 'stale result title missing');
    assert(text.includes('Расчёт устарел: выполнен на r12, текущая ревизия r13; изменились данные/аналоги — выполните новый расчёт.'), 'stale banner text missing');
    const approveBtn = page.getByRole('button', { name: 'Утвердить расчёт' }).first();
    assert(await approveBtn.count() === 1, 'header approve button not rendered for stale');
    assert(await approveBtn.isDisabled(), '«Утвердить расчёт» must be disabled for stale calculation');
    assert(text.includes('Кнопка «Утвердить расчёт» недоступна'), 'explanation about disabled approval missing');
    assert(has(await approveBtn.getAttribute('title'), 'Расчёт устарел — утверждение недоступно'), 'approve button title does not explain why it is disabled');
    assert(await page.locator(C + ' .ock-table tbody tr').count() === 2, 'history row count changed (old calculation overwritten?)');
    assert(text.includes('Повторить расчёт'), '«Повторить расчёт» button missing');
    return 'баннер и пояснение показаны; «Утвердить расчёт» disabled; в истории по-прежнему 2 расчёта';
  });

  await scrollToSelector('[data-wm-stale="true"]');
  await shot(page, '12-stale-selected-mock.png');
  await scrollToSelector('[data-wm-history-stale-block]');
  await shot(page, '12b-stale-history-mock.png');

  mockCalcList = null;
  await page.waitForTimeout(200);

  /* ================================================================ */
  /* PHASE H. Real archived calculation (read-only), if available     */
  /* ================================================================ */

  let resultProjectId = RESULT_PROJECT_ARG;
  let resultProjectData = null;
  try {
    if (!resultProjectId) {
      const found = await page.evaluate(async () => {
        const list = await (await fetch('/api/v1/projects?limit=100', { credentials: 'include' })).json();
        for (const item of (list.items || [])) {
          const res = await fetch('/api/v1/projects/' + item.id + '/calculations', { credentials: 'include' });
          if (!res.ok) continue;
          const body = await res.json();
          if (body && Array.isArray(body.items) && body.items.length) return item.id;
        }
        return '';
      });
      resultProjectId = found || '';
    }
    if (resultProjectId) {
      resultProjectData = await page.evaluate(async (pid) => {
        const project = await (await fetch('/api/v1/projects/' + pid, { credentials: 'include' })).json();
        const calcs = await (await fetch('/api/v1/projects/' + pid + '/calculations', { credentials: 'include' })).json();
        return { project, calcs };
      }, resultProjectId);
    }
  } catch (error) { resultProjectData = null; }

  if (resultProjectId && resultProjectData && resultProjectData.calcs && (resultProjectData.calcs.items || []).length) {
    const realCalc = resultProjectData.calcs.items[0];
    const realResult = realCalc.result || {};
    const realValue = normalize(new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 }).format(Number(realResult.value)));
    await openLocal(`/projects/${resultProjectId}/calculation`);
    await page.waitForSelector(C, { timeout: 30000 });
    await page.waitForSelector(C + ' .result-value', { timeout: 20000 }).catch(() => {});
    await closeTourIfPresent();
    await page.waitForTimeout(1200);

    await check('H1. Реальный сохранённый расчёт (read-only, другой проект): итог, метод, аналоги из intermediates, без выдуманных шагов', async () => {
      const text = normalize(await bodyText());
      assert(text.includes(realValue), 'real result value ' + realValue + ' not found in UI');
      assert(text.includes(realCalc.method_code), 'real calculation method code missing');
      assert(text.includes('Актуален для r' + realCalc.revision) || text.includes('Устарел'), 'relevance badge missing for real calc');
      const hasUsed = await page.locator('[data-wm-used-comparables]').count();
      if (realResult.intermediates && Object.keys(realResult.intermediates).some((k) => /^row_\d+\./.test(k))) {
        assert(hasUsed === 1, 'used comparables table not rendered from real intermediates');
        const usedText = normalize(await page.locator('[data-wm-used-comparables]').evaluate((el) => el.textContent || ''));
        assert(usedText.includes('Вклад'), 'used comparables table seems empty');
      }
      assert(text.includes('Промежуточные величины и коэффициенты'), 'real intermediates block missing');
      if (!Array.isArray(realResult.steps) || !realResult.steps.length) {
        assert(text.includes('Сервер не вернул шаги расчёта'), 'expected honest empty-steps state for a legacy result');
      } else {
        assert(text.includes('Шаги расчёта'), 'steps rendered for real calc');
      }
      return 'проект ' + resultProjectId.slice(0, 8) + '…; итог ' + realValue + '; method ' + realCalc.method_code + '; intermediates' + (hasUsed ? ' + аналоги' : '');
    });

    await scrollToSelector('.wm-stale-note');
    await shot(page, '13-real-result-' + String(resultProjectId).slice(0, 8) + '.png');
    if (await page.locator('.wm-used').count()) {
      await scrollToSelector('.wm-used');
      await shot(page, '13b-real-used-' + String(resultProjectId).slice(0, 8) + '.png');
    } else if (await page.locator('.wm-intermediates').count()) {
      await scrollToSelector('.wm-intermediates');
      await shot(page, '13b-real-intermediates-' + String(resultProjectId).slice(0, 8) + '.png');
    }
  } else {
    checks.push({ name: 'H1. Реальный сохранённый расчёт', ok: null, skipped: true, detail: 'не найден доступный проект с расчётом (--result-project не задан)' });
    console.log('SKIP  H1. Реальный сохранённый расчёт — не найден доступный проект с расчётом');
  }

  /* ================================================================ */
  /* PHASE I. Mobile layout                                             */
  /* ================================================================ */

  const storage = await context.storageState();
  const mobile = await browser.newContext({ locale: 'ru-RU', viewport: { width: 390, height: 844 }, storageState: storage });
  await mobile.addInitScript(() => { try { localStorage.setItem('ocenka.onboarding.v1', '2026-12-18T00:00:00.000Z'); } catch (error) { /* ignore */ } });
  await installHarness(mobile);
  const mobilePage = await mobile.newPage();
  const mobileErrors = [];
  mobilePage.on('console', (msg) => { if (msg.type() === 'error' && !/Failed to load resource: the server responded with a status of (409|422)/.test(msg.text())) mobileErrors.push(msg.text()); });
  mobilePage.on('pageerror', (error) => mobileErrors.push('PAGEERROR: ' + (error && error.message ? error.message : error)));
  const prevPage = page;
  page = mobilePage;
  try {
    await openLocal(`/projects/${PROJECT_ID}/methods`);
    await page.waitForSelector(M, { timeout: 30000 });
    await page.waitForFunction(() => document.querySelectorAll('[data-wm-method]').length >= 4, null, { timeout: 20000 });
    await closeTourIfPresent();
    await waitReadinessCurrent(READY_M, 'true', 25000).catch(() => {});

    await check('I1. Мобильная вёрстка «Методик» (390×844): 1 колонка карточек, нет горизонтального переполнения', async () => {
      const metrics = await page.evaluate(() => {
        const screen = document.querySelector('[data-wm-screen="methods"]');
        const cards = Array.from(document.querySelectorAll('[data-wm-method]')).map((el) => el.getBoundingClientRect());
        const roots = { screenScroll: screen ? screen.scrollWidth : 0, screenClient: screen ? screen.clientWidth : 0, docScroll: document.documentElement.scrollWidth, innerWidth: window.innerWidth };
        return { roots, cardWidths: cards.map((r) => Math.round(r.width)), cardLefts: cards.map((r) => Math.round(r.left)) };
      });
      assert(metrics.roots.screenScroll <= metrics.roots.screenClient + 1, 'wm-screen overflows: scroll=' + metrics.roots.screenScroll + ', client=' + metrics.roots.screenClient);
      assert(metrics.roots.docScroll <= metrics.roots.innerWidth + 1, 'document overflows: scroll=' + metrics.roots.docScroll + ', inner=' + metrics.roots.innerWidth);
      const uniqueLefts = Array.from(new Set(metrics.cardLefts));
      assert(uniqueLefts.length === 1, 'cards are not in one column on mobile: lefts=' + JSON.stringify(metrics.cardLefts));
      return 'doc ' + metrics.roots.docScroll + '≤' + metrics.roots.innerWidth + '; карточки в 1 колонку (width ' + metrics.cardWidths[0] + 'px)';
    });

    await scrollToSelector(M);
    await shot(page, '14-methods-mobile.png');
    await scrollToSelector('.wm-method-grid');
    await shot(page, '14b-methods-cards-mobile.png');

    await check('I2. Мобильные поля cost и окно расчёта: нет горизонтального переполнения, кнопка disabled для cost', async () => {
      await page.locator('[data-wm-method="cost.real_estate.ncs.v1"] [data-wm-select-method]').click();
      await page.waitForSelector('#wm-cost-n', { timeout: 5000 });
      await waitReadinessSettled(READY_M, 'false', '', 5000).catch(() => {});
      await page.waitForTimeout(1200);
      const fieldMetrics = await page.evaluate(() => {
        const screen = document.querySelector('[data-wm-screen="methods"]');
        const input = document.querySelector('#wm-cost-n');
        const rect = input ? input.getBoundingClientRect() : null;
        return { screenScroll: screen.scrollWidth, screenClient: screen.clientWidth, inputRight: rect ? rect.right : null, innerWidth: window.innerWidth };
      });
      assert(fieldMetrics.screenScroll <= fieldMetrics.screenClient + 1, 'cost fields overflow screen on mobile: ' + JSON.stringify(fieldMetrics));
      assert(fieldMetrics.inputRight != null && fieldMetrics.inputRight <= fieldMetrics.innerWidth + 1, 'cost.n input is outside viewport: ' + JSON.stringify(fieldMetrics));
      await shot(page, '15-methods-cost-mobile.png');
      await page.locator('[data-wm-go-calculation]').click();
      await page.waitForSelector(C, { timeout: 15000 });
      await closeTourIfPresent();
      await page.waitForTimeout(800);
      await page.locator('[data-wm-open-run]').first().click();
      await page.waitForSelector(DIALOG, { timeout: 8000 });
      const dialogMetrics = await page.evaluate(() => {
        const panel = document.querySelector('[role="dialog"]');
        const rect = panel ? panel.getBoundingClientRect() : null;
        const body = panel ? panel.querySelector('.ock-modal-panel__body') : null;
        return { left: rect ? Math.round(rect.left) : null, right: rect ? Math.round(rect.right) : null, width: rect ? Math.round(rect.width) : null, innerWidth: window.innerWidth, bodyScroll: body ? body.scrollWidth : 0, bodyClient: body ? body.clientWidth : 0 };
      });
      assert(dialogMetrics.left >= -1 && dialogMetrics.right <= dialogMetrics.innerWidth + 1, 'modal outside viewport: ' + JSON.stringify(dialogMetrics));
      assert(dialogMetrics.bodyScroll <= dialogMetrics.bodyClient + 1, 'modal body overflows horizontally: ' + JSON.stringify(dialogMetrics));
      await shot(page, '16-run-modal-mobile.png');
      return 'ширина окна ' + dialogMetrics.width + 'px; переполнения нет';
    });
  } catch (error) {
    failed += 1;
    checks.push({ name: 'I. Мобильная вёрстка', ok: false, error: String(error && error.message ? error.message : error) });
    console.error('FAIL  I. Мобильная вёрстка — ' + (error && error.message ? error.message : error));
  } finally {
    page = prevPage;
    await mobile.close().catch(() => {});
  }
  if (mobileErrors.length) {
    consoleErrors.push(...mobileErrors.map((text) => ({ text, url: 'mobile' })));
  }

  /* ================================================================ */
  /* Final assertions & report                                         */
  /* ================================================================ */

  await check('Z1. Ошибок консоли и необработанных исключений нет', async () => {
    assert(pageErrors.length === 0, 'pageerrors: ' + pageErrors.join(' | ').slice(0, 500));
    assert(consoleErrors.length === 0, 'console errors: ' + consoleErrors.map((e) => e.text).join(' | ').slice(0, 700));
    return 'console.error=0, pageerror=0 (ожидаемые 409/422 от перехваченных моков: ' + expectedHttpConsole.length + ')';
  });

  await check('Z2. Живой проект не мутирован: все PUT /method и POST /calculations были перехвачены', async () => {
    assert(safetyViolations.length === 0, 'safety violations: ' + safetyViolations.join('; '));
    assert(putBodies.length === 3, 'expected 3 intercepted PUT /method (409, success, 409 text), got ' + putBodies.length);
    assert(calcPostBodies.length >= 2, 'expected ≥2 intercepted POST /calculations (422, 202), got ' + calcPostBodies.length);
    // page.on('request') fires before route interception, so the three mocked PUTs
    // are in the log. They are allowed only because the harness fulfilled them:
    const allowedMockWrites = networkLog.filter((entry) => entry.method === 'PUT' && entry.path === `/api/v1/projects/${PROJECT_ID}/method`);
    assert(allowedMockWrites.length === putBodies.length, 'intercepted PUT count mismatch: ' + allowedMockWrites.length + ' vs ' + putBodies.length);
    const realWrites = networkLog.filter((entry) => ['PUT', 'PATCH', 'DELETE'].includes(entry.method) && !(entry.method === 'PUT' && entry.path === `/api/v1/projects/${PROJECT_ID}/method`));
    assert(realWrites.length === 0, 'unexpected non-GET requests: ' + JSON.stringify(realWrites.slice(0, 5)));
    const unexpectedCalcPosts = networkLog.filter((entry) => entry.method === 'POST' && entry.path === `/api/v1/projects/${PROJECT_ID}/calculations` && !calcPostBodies.some((x) => x.mode === 'accept' || x.mode === 'error422'));
    assert(unexpectedCalcPosts.length === 0, 'unexpected POST /calculations: ' + JSON.stringify(unexpectedCalcPosts.slice(0, 3)));
    return 'PUT /method: ' + putBodies.length + ' (все mock), POST /calculations: ' + calcPostBodies.length + ' (все mock); реальных PUT/PATCH/DELETE нет';
  });

  await finish('ok');
}

async function finish(status) {
  const report = {
    status,
    assetsMode: USE_LOCAL_ASSETS ? 'local-assets (working tree apps/web)' : 'deployed (--base)',
    startedAt: new Date().toISOString(),
    base: BASE,
    projectId: PROJECT_ID,
    projectRevision: realProject ? realProject.revision : null,
    checks,
    summary: { passed, failed, skipped: checks.filter((c) => c.skipped).length, total: checks.length },
    consoleErrors,
    expectedHttpConsole,
    pageErrors,
    safetyViolations,
    networkSummary: {
      putMethodIntercepted: putBodies.length,
      calcPostIntercepted: calcPostBodies.length,
      readinessPosts: readinessRequestBodies.length,
      jobPolls: jobRequests.length,
      interceptedWrites
    },
    screenshots
  };
  const reportPath = path.join(OUT_DIR, 'playwright-methods-report.json');
  fs.writeFileSync(reportPath, JSON.stringify(report, null, 2), 'utf8');
  console.log('\nScreenshots: ' + screenshots.length + ' → ' + path.relative(REPO_ROOT, OUT_DIR).replace(/\\/g, '/'));
  console.log('Report: ' + path.relative(REPO_ROOT, reportPath).replace(/\\/g, '/'));
  console.log(failed === 0 && status === 'ok' ? 'ALL METHODS CHECKS PASSED (' + passed + '/' + checks.length + ')' : 'FAILED: ' + failed + ' of ' + checks.length + ' (status=' + status + ')');
  try { if (browser) await browser.close(); } catch (error) { /* ignore */ }
  if (failed > 0 || status !== 'ok') process.exitCode = 1;
}

main().catch(async (error) => {
  console.error('FATAL: ' + (error && error.stack ? error.stack : error));
  failed += 1;
  checks.push({ name: 'FATAL', ok: false, error: String(error && error.message ? error.message : error) });
  await finish('fatal');
});
