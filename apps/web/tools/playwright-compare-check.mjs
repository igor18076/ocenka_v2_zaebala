// Playwright browser check for the compare workflow:
//   ProjectComparables (bulk ops, finish selection, compare hand-off)
//   ProjectCompare      (comparison table, explainability, actions, a11y).
//
// Запуск (нужны playwright-core, установленный Chrome и живой backend):
//   $env:OCENKA_PW = '<пароль appraiser>'
//   node apps/web/tools/playwright-compare-check.mjs --base http://192.168.0.28:8080
//
// Опции:
//   --password/OCENKA_PW, --email, --tenant, --project/OCENKA_PROJECT, --base,
//   --chrome/CHROME_PATH, --out (.cache/wf-compare), --assets local|live
//   (поддерживаются обе формы: `--assets live` и `--assets=live`).
//
// READ-ONLY: к живому backend уходят только GET и POST /readiness.
// Массовые операции и «Завершить подбор» перехвачены route-mock-слоем
// (in-memory overlay): успешные ответы меняют только overlay, а не БД.
// В конце скрипт заново читает живой проект и сверяет ревизию/статусы/счётчики
// с исходными; любая неразрешённая мутация блокируется и валит проверку.
//
// --assets local (по умолчанию): HTML-оболочка грузится с живого backend,
// (сессия/Dex работают штатно), локальные js/css отдаются route-перехватом,
// а compare-utils.js/ProjectCompare.jsx/workflow-compare.css внедряются в
// страницу после старта — т.к. финальную правку index.html делает lead.
// --assets live: ничего не подменяется; требует, чтобы интеграция уже была
// задеплоена (window.ProjectCompare, window.CompareUtils на странице).
//
// Результат: .cache/wf-compare/playwright-report.json и скриншоты там же.
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, unlinkSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, '..', '..', '..');
const webRoot = join(repoRoot, 'apps', 'web');

function arg(name, fallback) {
  const eqPrefix = `--${name}=`;
  const eqArg = process.argv.find((value) => value.startsWith(eqPrefix));
  if (eqArg) return eqArg.slice(eqPrefix.length);
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] && !process.argv[i + 1].startsWith('--') ? process.argv[i + 1] : fallback;
}

const base = arg('base', process.env.OCENKA_BASE || 'http://192.168.0.28:8080').replace(/\/+$/, '');
const email = arg('email', process.env.OCENKA_EMAIL || 'appraiser@ocenka.local');
const password = arg('password', process.env.OCENKA_PW || '');
const tenant = arg('tenant', process.env.OCENKA_TENANT || '11111111-1111-4111-8111-111111111111');
const projectId = arg('project', process.env.OCENKA_PROJECT || '1a0f793e-9c44-4eff-8581-a6f9149511c8');
const assetsMode = arg('assets', 'local');
const outDir = resolve(repoRoot, arg('out', '.cache/wf-compare'));

if (!password) {
  console.error('нужен --password или OCENKA_PW (пароль appraiser)');
  process.exit(2);
}
if (assetsMode !== 'local' && assetsMode !== 'live') {
  console.error('--assets должен быть local или live');
  process.exit(2);
}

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
if (!chromePath) {
  console.error('Chrome не найден; укажите --chrome или CHROME_PATH');
  process.exit(2);
}
mkdirSync(outDir, { recursive: true });
try {
  for (const name of readdirSync(outDir)) {
    if (/^\d{2}[a-z]?-.*\.png$/.test(name)) unlinkSync(join(outDir, name));
  }
} catch (error) {
  /* cleanup of previous run screenshots is best-effort */
}

/* ------------------------------------------------------------------ */
/* Report / assertion helpers                                         */
/* ------------------------------------------------------------------ */

const report = {
  started_at: new Date().toISOString(),
  base,
  project_id: projectId,
  assets_mode: assetsMode,
  integration: null,
  checks: [],
  issues: [],
  skipped: [],
  console_errors: [],
  page_errors: [],
  http_5xx: [],
  request_failures: [],
  screenshots: [],
  baseline: null,
  after: null,
  mock_requests: [],
  forbidden_real_mutations: [],
  api_call_counts: {},
  summary: null
};
let failedChecks = 0;

function check(name, ok, detail) {
  report.checks.push({ name, ok: !!ok, detail: detail == null ? '' : String(detail).slice(0, 1200) });
  if (ok) console.log(`PASS  ${name}${detail ? ' — ' + String(detail).slice(0, 240) : ''}`);
  else { failedChecks += 1; console.log(`FAIL  ${name}${detail ? ' — ' + String(detail).slice(0, 600) : ''}`); }
  return !!ok;
}

function issue(name, error) {
  report.issues.push({ name, error: String(error && error.message ? error.message : error).slice(0, 2000) });
}

async function step(name, fn) {
  const before = failedChecks + report.issues.length;
  try {
    await fn();
    if (failedChecks + report.issues.length === before) console.log(`OK    ${name}`);
  } catch (error) {
    issue(name, error);
    console.log(`FAIL  ${name}: ${String(error && error.message ? error.message : error).slice(0, 700)}`);
  }
}

function assert(condition, message) {
  if (!condition) throw new Error(message);
}

function norm(value) {
  return String(value == null ? '' : value).replace(/\u00a0/g, ' ').replace(/\s+/g, ' ').trim();
}

function clone(value) {
  return JSON.parse(JSON.stringify(value));
}

function toNum(value) {
  if (value == null || value === '') return null;
  const n = Number(String(value).replace(/\u00a0/g, '').replace(/\s+/g, '').replace(',', '.'));
  return Number.isFinite(n) ? n : null;
}

function countsOf(items) {
  const c = { total: items.length, proposed: 0, selected: 0, approved: 0, rejected: 0, not_used: 0, excluded: 0 };
  for (const item of items) c[item.status] = (c[item.status] || 0) + 1;
  return c;
}

function summaryOf(state) {
  if (!state) return null;
  const rc = state.readiness && state.readiness.counts && state.readiness.counts.comparables;
  return {
    revision: state.projectData ? state.projectData.revision : null,
    status: state.projectData ? state.projectData.status : null,
    counts: state.counts,
    total: state.total,
    readiness: rc ? { approved: rc.approved, proposed: rc.proposed, selected: rc.selected, min: rc.min, required: rc.required } : null
  };
}

function withTimeout(promise, ms, label) {
  return Promise.race([
    promise,
    new Promise((_, reject) => setTimeout(() => reject(new Error('timeout: ' + label)), ms))
  ]);
}

/* ------------------------------------------------------------------ */
/* Main                                                               */
/* ------------------------------------------------------------------ */

async function main() {
  /* ---------------- browser / route state ---------------- */

  const overlayState = { value: null };
  let mockError = null;
  const apiCalls = [];
  const mockRequests = [];
  const forbiddenRealMutations = [];
  const screenshots = [];

  const baseUrl = new URL(base);
  let page = null;
  let context = null;
  let browser = null;

  function fulfillJson(route, status, payload) {
    return route.fulfill({ status, contentType: 'application/json; charset=utf-8', body: JSON.stringify(payload) });
  }

  function problemBody(status, code, detail, title, fieldErrors) {
    return {
      type: 'about:blank',
      title: title || (status === 409 ? 'Конфликт' : 'Ошибка'),
      status,
      code,
      detail,
      message: detail,
      trace_id: 'mock-' + code + '-' + Date.now(),
      field_errors: fieldErrors || []
    };
  }

  function bulkTarget(action, current) {
    switch (action) {
      case 'approve': return 'approved';
      case 'reject': return 'rejected';
      case 'select': return 'selected';
      case 'unapprove': return current === 'approved' ? 'selected' : null;
      case 'exclude': return current === 'rejected' ? null : 'excluded';
      case 'restore': return current === 'excluded' || current === 'rejected' || current === 'not_used' ? 'proposed' : null;
      case 'not_used': return current === 'proposed' || current === 'selected' ? 'not_used' : null;
      default: return null;
    }
  }

  function overlayReadiness() {
    const ov = overlayState.value;
    const baseReadiness = clone(ov.baseReadiness);
    const counts = countsOf(ov.items);
    const prev = baseReadiness.counts && baseReadiness.counts.comparables ? baseReadiness.counts.comparables : {};
    const required = Number(prev.required) > 0;
    const min = Number(prev.min) || 0;
    const ok = !required || counts.approved >= min;
    baseReadiness.counts = baseReadiness.counts || {};
    baseReadiness.counts.comparables = Object.assign({}, prev, {
      total: counts.total, proposed: counts.proposed, selected: counts.selected,
      approved: counts.approved, rejected: counts.rejected,
      not_used: counts.not_used, excluded: counts.excluded
    });
    baseReadiness.counts.evidence = baseReadiness.counts.evidence || {};
    baseReadiness.project_revision = ov.project.revision;
    baseReadiness.project_status = ov.project.status;
    baseReadiness.ready = !!baseReadiness.ready && ok && ov.project.status !== 'ARCHIVED';
    baseReadiness.conditions = (baseReadiness.conditions || []).map((cond) => {
      if (cond && cond.key === 'comparables_required') {
        return Object.assign({}, cond, {
          ok,
          detail: `Утверждено аналогов: ${counts.approved} (требуется ≥${min}). Нерассмотренных кандидатов: ${counts.proposed + counts.selected}.`
        });
      }
      return cond;
    });
    if (!ok) {
      baseReadiness.summary = `Расчёт недоступен: утверждено аналогов ${counts.approved}, требуется ≥${min}.`;
    }
    baseReadiness.checked_at = new Date().toISOString();
    return baseReadiness;
  }

  function applyBulkMock(route, body) {
    const ov = overlayState.value;
    const action = String(body.action || '');
    const ids = Array.isArray(body.ids) ? body.ids : [];
    const validActions = ['approve', 'reject', 'select', 'unapprove', 'exclude', 'restore', 'not_used'];
    if (!validActions.includes(action)) return fulfillJson(route, 422, problemBody(422, 'invalid_bulk_action', 'Неизвестное массовое действие: ' + action));
    if (!ids.length) return fulfillJson(route, 422, problemBody(422, 'empty_selection', 'Не выбрано ни одного аналога'));
    if (body.expected_revision != null && Number(body.expected_revision) !== Number(ov.project.revision)) {
      const detail = `Проект уже изменён: текущая ревизия ${ov.project.revision}, ожидалась ${body.expected_revision}`;
      return fulfillJson(route, 409, problemBody(409, 'revision_conflict', detail, 'Конфликт версий', [{
        field: 'expected_revision', code: 'revision_conflict',
        message: `Актуальная ревизия: ${ov.project.revision}. Обновите данные и повторите`
      }]));
    }
    const byId = new Map(ov.items.map((item) => [item.id, item]));
    const missing = ids.filter((id) => !byId.has(id));
    if (missing.length) {
      return fulfillJson(route, 422, problemBody(422, 'comparable_not_found', 'Часть выбранных аналогов не найдена в проекте — обновите список и повторите', 'Аналоги не найдены', [{
        field: 'ids', code: 'not_found', message: `Найдено ${ids.length - missing.length} из ${ids.length} аналогов`
      }]));
    }
    const reason = String(body.reason == null ? '' : body.reason).trim();
    let updated = 0;
    let skipped = 0;
    const updatedItems = [];
    for (const id of ids) {
      const item = byId.get(id);
      const target = bulkTarget(action, item.status);
      if (!target || target === item.status) { skipped += 1; continue; }
      item.status = target;
      if (target === 'approved') {
        item.approved_by = '7f1b0d2c-1a1e-4b7e-9a2f-000000000001';
        item.approved_at = new Date().toISOString();
      } else {
        item.approved_by = null;
        item.approved_at = null;
      }
      if (reason) item.selection_reason = reason;
      updated += 1;
      updatedItems.push(item);
    }
    if (updated > 0) {
      ov.project.revision = Number(ov.project.revision) + 1;
      const c = countsOf(ov.items);
      const prevReq = Number(ov.baseReadiness.counts.comparables.required) > 0;
      const prevMin = Number(ov.baseReadiness.counts.comparables.min) || 0;
      if (ov.project.status === 'COMPARABLE_REVIEW' && c.proposed === 0 && (!prevReq || c.approved >= prevMin)) {
        ov.project.status = 'CALCULATING';
      }
    }
    const c = countsOf(ov.items);
    const prev = ov.baseReadiness.counts.comparables;
    return fulfillJson(route, 200, {
      action,
      updated,
      skipped,
      revision: ov.project.revision,
      project_status: ov.project.status,
      counts: Object.assign({}, prev, {
        total: c.total, proposed: c.proposed, selected: c.selected, approved: c.approved,
        rejected: c.rejected, not_used: c.not_used, excluded: c.excluded
      }),
      items: updatedItems
    });
  }

  function applyFinishMock(route, body) {
    const ov = overlayState.value;
    if (body.expected_revision != null && Number(body.expected_revision) !== Number(ov.project.revision)) {
      const detail = `Проект уже изменён: текущая ревизия ${ov.project.revision}, ожидалась ${body.expected_revision}`;
      return fulfillJson(route, 409, problemBody(409, 'revision_conflict', detail, 'Конфликт версий', [{
        field: 'expected_revision', code: 'revision_conflict',
        message: `Актуальная ревизия: ${ov.project.revision}. Обновите данные и повторите`
      }]));
    }
    const prevReq = Number(ov.baseReadiness.counts.comparables.required) > 0;
    const prevMin = Number(ov.baseReadiness.counts.comparables.min) || 0;
    const c0 = countsOf(ov.items);
    if (prevReq && c0.approved < prevMin) {
      return fulfillJson(route, 409, problemBody(409, 'insufficient_comparables',
        `Нельзя завершить подбор: утверждено аналогов ${c0.approved}, требуется ≥${prevMin}.`, 'Недостаточно аналогов'));
    }
    const marked = c0.proposed + c0.selected;
    for (const item of ov.items) {
      if (item.status === 'proposed' || item.status === 'selected') item.status = 'not_used';
    }
    ov.project.selection_closed_at = new Date().toISOString();
    let movedTo = '';
    if (['DRAFT', 'EVIDENCE_REVIEW', 'COMPARABLE_REVIEW', 'CALCULATING'].includes(ov.project.status)) {
      if (ov.project.status !== 'CALCULATING') movedTo = 'CALCULATING';
      ov.project.status = 'CALCULATING';
    }
    if (marked > 0 || body.method_code || body.parameters) {
      ov.project.revision = Number(ov.project.revision) + 1;
    }
    const c1 = countsOf(ov.items);
    const ready = c1.approved >= prevMin || !prevReq;
    return fulfillJson(route, 200, {
      finished: true,
      marked_not_used: marked,
      counts: Object.assign({}, ov.baseReadiness.counts.comparables, {
        total: c1.total, proposed: c1.proposed, selected: c1.selected, approved: c1.approved,
        rejected: c1.rejected, not_used: c1.not_used, excluded: c1.excluded
      }),
      method_code: body.method_code || ov.baseReadiness.method_code || 'comparative.real_estate.v1',
      method_version: body.method_version || ov.baseReadiness.method_version || 1,
      moved_to: movedTo,
      revision: ov.project.revision,
      project_status: ov.project.status,
      ready_for_calculation: ready,
      message: `Подбор завершён: утверждено ${c1.approved}, не использовано ${marked}. Нерассмотренные кандидаты сохранены в истории.`
    });
  }

  async function handleApi(route, req, url) {
    const method = req.method().toUpperCase();
    const path = decodeURIComponent(url.pathname);
    const isRead = method === 'GET' || method === 'HEAD';
    apiCalls.push({ method, path });
    const ov = overlayState.value;
    const reqBody = (() => {
      try { return req.postData() ? JSON.parse(req.postData()) : {}; } catch (error) { return {}; }
    })();

    if (isRead) {
      if (ov) {
        if (path === `/api/v1/projects/${projectId}`) return fulfillJson(route, 200, ov.project);
        if (path === `/api/v1/projects/${projectId}/comparables`) return fulfillJson(route, 200, { items: ov.items });
        if (path === `/api/v1/projects/${projectId}/calculations`) return fulfillJson(route, 200, { items: [] });
      }
      return route.continue();
    }

    if (method === 'POST' && path === `/api/v1/projects/${projectId}/readiness`) {
      if (ov) return fulfillJson(route, 200, overlayReadiness());
      return route.continue(); // read-only readiness check against the real backend
    }

    if (method === 'POST' && path === `/api/v1/projects/${projectId}/comparables/bulk`) {
      const isError = !!mockError && mockError.endpoint === 'bulk';
      mockRequests.push({ endpoint: 'bulk', body: reqBody, mode: isError ? 'mock-error' : 'mock-success' });
      if (isError) {
        const err = mockError;
        mockError = null;
        if (err.bump) ov.project.revision = Number(ov.project.revision) + 1;
        let detail = err.detail;
        if (!detail && err.code === 'revision_conflict') {
          detail = `Проект уже изменён: текущая ревизия ${ov.project.revision}, ожидалась ${reqBody.expected_revision}`;
        }
        return fulfillJson(route, err.status || 409, problemBody(err.status || 409, err.code, detail || 'Ошибка (mock)', err.title, err.code === 'revision_conflict' ? [{
          field: 'expected_revision', code: 'revision_conflict',
          message: `Актуальная ревизия: ${ov.project.revision}. Обновите данные и повторите`
        }] : []));
      }
      if (!ov) return fulfillJson(route, 599, problemBody(599, 'blocked_by_check', 'Bulk без overlay запрещён в read-only проверке'));
      return applyBulkMock(route, reqBody);
    }

    if (method === 'POST' && path === `/api/v1/projects/${projectId}/comparables/finish`) {
      const isError = !!mockError && mockError.endpoint === 'finish';
      mockRequests.push({ endpoint: 'finish', body: reqBody, mode: isError ? 'mock-error' : 'mock-success' });
      if (isError) {
        const err = mockError;
        mockError = null;
        if (err.bump) ov.project.revision = Number(ov.project.revision) + 1;
        let detail = err.detail;
        if (!detail && err.code === 'revision_conflict') {
          detail = `Проект уже изменён: текущая ревизия ${ov.project.revision}, ожидалась ${reqBody.expected_revision}`;
        }
        return fulfillJson(route, err.status || 409, problemBody(err.status || 409, err.code, detail || 'Ошибка (mock)', err.title, err.code === 'revision_conflict' ? [{
          field: 'expected_revision', code: 'revision_conflict',
          message: `Актуальная ревизия: ${ov.project.revision}. Обновите данные и повторите`
        }] : []));
      }
      if (!ov) return fulfillJson(route, 599, problemBody(599, 'blocked_by_check', 'Finish без overlay запрещён в read-only проверке'));
      return applyFinishMock(route, reqBody);
    }

    // Everything else that mutates is blocked: the check must never change the live project.
    forbiddenRealMutations.push({ method, path, body: reqBody });
    return fulfillJson(route, 599, problemBody(599, 'blocked_by_check', 'Мутация заблокирована read-only проверкой: ' + method + ' ' + path));
  }

  /* ---------------- local asset serving ---------------- */

  function serveLocalAsset(pathname) {
    const rel = pathname.replace(/^\/+/, '');
    const file = join(webRoot, rel);
    if (!file.startsWith(webRoot) || !existsSync(file) || !statSync(file).isFile()) return null;
    let body = readFileSync(file);
    if (rel === 'js/screens/ProjectScreen.jsx') {
      let text = body.toString('utf8');
      if (!/compare\s*:\s*['"]ProjectCompare['"]/.test(text) && text.includes("comparables: 'ProjectComparables',")) {
        text = text.replace("comparables: 'ProjectComparables',", "comparables: 'ProjectComparables',\n    compare: 'ProjectCompare',");
      }
      body = Buffer.from(text, 'utf8');
    }
    return { body, contentType: rel.endsWith('.css') ? 'text/css; charset=utf-8' : 'application/javascript; charset=utf-8' };
  }

  /* ---------------- page helpers ---------------- */

  async function closeTour() {
    for (let i = 0; i < 3; i += 1) {
      const tour = page.locator('[aria-label="Тур по платформе"]');
      if (!(await tour.count())) return;
      await page.keyboard.press('Escape').catch(() => {});
      await page.waitForTimeout(200);
      if (!(await tour.count())) return;
      const skip = tour.getByRole('button', { name: /Пропустить|Закрыть|Начать работу|Понятно/ }).last();
      await skip.click({ timeout: 3000 }).catch(() => {});
      await page.waitForTimeout(350);
    }
  }

  async function login() {
    await page.goto(`${base}/api/v1/auth/login?tenant=${encodeURIComponent(tenant)}`, { waitUntil: 'domcontentloaded', timeout: 45000 });
    await page.waitForTimeout(700);
    if (page.url().includes('/dex/')) {
      await page.fill('input[name="login"], #login', email);
      await page.fill('input[name="password"], #password', password);
      await Promise.all([
        page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 30000 }).catch(() => null),
        page.click('button[type="submit"], #submit')
      ]);
    }
    await page.waitForTimeout(1700);
    const hash = await page.evaluate(() => window.location.hash);
    if (!hash || hash === '#/login') {
      await page.goto(`${base}/`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(800);
    }
    await closeTour();
    const me = await page.evaluate(async () => {
      const r = await fetch('/api/v1/me', { credentials: 'include', cache: 'no-store' });
      let body = null;
      try { body = await r.json(); } catch (error) { /* noop */ }
      return { status: r.status, email: body && body.user ? body.user.email : null };
    });
    assert(me.status === 200, 'GET /api/v1/me → ' + me.status);
    return me;
  }

  async function injectLocalCompare() {
    const hasCu = await page.evaluate(() => typeof window.CompareUtils === 'object');
    const hasPc = await page.evaluate(() => typeof window.ProjectCompare === 'function');
    const hasCss = await page.evaluate(() => !!document.querySelector('link[href*="workflow-compare.css"]'));
    if (!hasCss) await page.addStyleTag({ path: join(webRoot, 'css', 'workflow-compare.css') });
    if (!hasCu) {
      await page.addScriptTag({ content: readFileSync(join(webRoot, 'js', 'screens', 'compare-utils.js'), 'utf8') });
    }
    if (!hasPc) {
      const src = readFileSync(join(webRoot, 'js', 'screens', 'ProjectCompare.jsx'), 'utf8');
      const code = await page.evaluate((source) => window.Babel.transform(source, {
        presets: ['react'], sourceType: 'script', filename: 'ProjectCompare.jsx'
      }).code, src);
      await page.addScriptTag({ content: code });
    }
  }

  function readIntegrationFlags() {
    const indexPath = join(webRoot, 'index.html');
    const psPath = join(webRoot, 'js', 'screens', 'ProjectScreen.jsx');
    const layoutPath = join(webRoot, 'js', 'components', 'layout.jsx');
    const index = existsSync(indexPath) ? readFileSync(indexPath, 'utf8') : '';
    const ps = existsSync(psPath) ? readFileSync(psPath, 'utf8') : '';
    const layout = existsSync(layoutPath) ? readFileSync(layoutPath, 'utf8') : '';
    return {
      index_has_compare_css: /workflow-compare\.css/.test(index),
      index_has_compare_utils: /compare-utils\.js/.test(index),
      index_has_project_compare: /ProjectCompare\.jsx/.test(index),
      projectscreen_has_compare_route: /compare\s*:\s*['"]ProjectCompare['"]/.test(ps),
      layout_has_compare_tab: /value\s*:\s*['"]compare['"]/.test(layout)
    };
  }

  async function waitFor(fn, label, timeoutMs) {
    const deadline = Date.now() + (timeoutMs || 9000);
    let last = null;
    while (Date.now() < deadline) {
      try {
        const value = await fn();
        if (value) return value;
        last = value;
      } catch (error) {
        last = String(error && error.message ? error.message : error);
      }
      await page.waitForTimeout(120);
    }
    throw new Error('waitFor timeout: ' + label + ' (last: ' + JSON.stringify(last) + ')');
  }

  async function scrollTo(selector, offset) {
    await page.evaluate(({ selector: sel, offset: off }) => {
      const el = document.querySelector(sel);
      const scroller = document.querySelector('.app-content');
      if (!el || !scroller) return;
      const top = el.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop + (off == null ? -16 : off);
      scroller.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
    }, { selector, offset: offset == null ? -16 : offset });
    await page.waitForTimeout(280);
  }

  async function shot(name) {
    const file = join(outDir, name);
    await page.screenshot({ path: file, fullPage: false });
    screenshots.push(name);
    return file;
  }

  async function goTab(tab) {
    await page.goto(`${base}/#/projects/${projectId}/${tab}`, { waitUntil: 'domcontentloaded' });
    await closeTour();
    await page.waitForTimeout(350);
  }

  async function waitCards(expected, label) {
    await waitFor(async () => (await page.locator('[data-wc="comparable-card"]').count()) === expected,
      (label || 'cards') + ' === ' + expected);
  }

  async function waitCompCols(expected, label) {
    await waitFor(async () => (await page.locator('[data-wc="comp-col"]').count()) === expected,
      (label || 'comp columns') + ' === ' + expected);
  }

  async function tabCounts() {
    const tabs = await page.locator('[aria-label="Фильтр аналогов по статусу"] .section-tabs__item').evaluateAll((els) =>
      els.map((el) => el.innerText.replace(/\u00a0/g, ' ').replace(/\s+/g, ' ').trim()));
    const map = {};
    for (const text of tabs) {
      const m = /^(.*?)\s*(\d+)$/.exec(text);
      if (m) map[m[1].trim()] = Number(m[2]);
    }
    return map;
  }

  async function clickStatusTab(label) {
    await page.locator('[aria-label="Фильтр аналогов по статусу"] [role="tab"]').filter({ hasText: label }).first().click();
    await page.waitForTimeout(220);
  }

  async function selectCard(id) {
    const card = page.locator(`[data-wc="comparable-card"][data-id="${id}"]`);
    assert(await card.count(), 'card not found: ' + id);
    await card.locator('.wc-cmp-card__check label.ock-check').click();
  }

  async function dialog() {
    return page.locator('[role="dialog"]').last();
  }

  async function dialogText() {
    const d = await dialog();
    return norm(await d.innerText());
  }

  async function overlayItem(id) {
    return overlayState.value ? overlayState.value.items.find((item) => item.id === id) : null;
  }

  async function waitOverlayStatus(id, status) {
    await waitFor(async () => {
      const item = await overlayItem(id);
      return item && item.status === status;
    }, `overlay ${id.slice(0, 8)} → ${status}`);
  }

  async function dialogClosed() {
    await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 0, 'dialog closed');
  }

  async function readLiveState() {
    return page.evaluate(async ({ pid }) => {
      const j = async (path, init) => {
        const r = await fetch('/api/v1' + path, Object.assign({ credentials: 'include', cache: 'no-store' }, init || {}));
        let body = null;
        try { body = await r.json(); } catch (error) { /* noop */ }
        return { status: r.status, body };
      };
      const [me, project, comparables, assets, calcs, readiness] = await Promise.all([
        j('/me'), j('/projects/' + pid), j('/projects/' + pid + '/comparables'),
        j('/projects/' + pid + '/assets'), j('/projects/' + pid + '/calculations'),
        j('/projects/' + pid + '/readiness', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' })
      ]);
      const items = (comparables.body && comparables.body.items) || [];
      const counts = {};
      items.forEach((c) => { counts[c.status] = (counts[c.status] || 0) + 1; });
      return {
        me: me.body && me.body.user ? me.body.user.email : null,
        projectData: project.body,
        items,
        counts,
        total: items.length,
        assets: assets.body,
        calculations: calcs.body,
        readiness: readiness.body,
        statuses: { project: project.status, comparables: comparables.status, assets: assets.status, calculations: calcs.status, readiness: readiness.status }
      };
    }, { pid: projectId });
  }

  /* ---------------- launch ---------------- */

  browser = await chromium.launch({ executablePath: chromePath, headless: true, args: ['--no-sandbox'] });
  context = await browser.newContext({ locale: 'ru-RU', viewport: { width: 1440, height: 1000 } });
  await context.route('**/*', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.origin !== baseUrl.origin) return route.continue();
    const pathname = decodeURIComponent(url.pathname);
    if (pathname.startsWith('/api/')) return handleApi(route, req, url);
    if (assetsMode === 'local' && (pathname.startsWith('/js/') || pathname.startsWith('/css/'))) {
      const asset = serveLocalAsset(pathname);
      if (asset) return route.fulfill({ status: 200, contentType: asset.contentType, body: asset.body });
    }
    return route.continue();
  });

  page = await context.newPage();
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      const text = msg.text();
      report.console_errors.push(text.slice(0, 1200));
      console.log('CONSOLE-ERR', text.slice(0, 400));
    }
  });
  page.on('pageerror', (error) => {
    report.page_errors.push(String(error.message || error).slice(0, 1500));
    console.log('PAGEERROR', String(error.message || error).slice(0, 400));
  });
  page.on('response', (response) => {
    if (response.status() >= 500) {
      report.http_5xx.push(response.status() + ' ' + response.url());
      console.log('HTTP5XX', response.status(), response.url());
    }
  });
  page.on('requestfailed', (request) => {
    const failure = request.failure();
    const errorText = failure ? String(failure.errorText || '') : '';
    // Aborted in-flight fetches (e.g. /me during the OIDC redirect reload) are not failures.
    if (/ERR_ABORTED|NS_BINDING_ABORTED/.test(errorText)) return;
    report.request_failures.push(request.method() + ' ' + request.url() + ' — ' + (errorText || 'failed'));
  });

  report.integration = readIntegrationFlags();

  let baseline = null;
  const fullOverlay = { items: [] };

  try {
    /* ============================================================ */
    /* 0. Login + inject local modules + baseline (read-only)       */
    /* ============================================================ */

    await step('0. Вход, сессия и загрузка локальных модулей сравнения', async () => {
      const me = await login();
      check('сессия appraiser активна', me.email === email, String(me.email));
      if (assetsMode === 'local') {
        await injectLocalCompare();
      }
      const globals = await page.evaluate(() => ({
        cu: typeof window.CompareUtils,
        pc: typeof window.ProjectCompare,
        comparable: typeof window.ProjectComparables,
        css: Array.from(document.querySelectorAll('style,link[rel="stylesheet"]')).some((el) => (el.textContent || '').indexOf('wc-compare-table') !== -1 || (el.href || '').indexOf('workflow-compare.css') !== -1)
      }));
      check('window.CompareUtils загружен', globals.cu === 'object', globals.cu);
      check('window.ProjectCompare загружен', globals.pc === 'function', globals.pc);
      check('ProjectComparables (новая версия) загружен', globals.comparable === 'function', globals.comparable);
      check('CSS .wc-* применён', globals.css, JSON.stringify(globals.css));
    });

    baseline = await readLiveState();
    report.baseline = summaryOf(baseline);
    const approvedCount = baseline.counts.approved || 0;
    const proposedCount = baseline.counts.proposed || 0;
    const totalCount = baseline.total;
    const approvedIds = baseline.items.filter((item) => item.status === 'approved').map((item) => item.id);
    const proposedIds = baseline.items.filter((item) => item.status === 'proposed').map((item) => item.id);
    const baseRev = baseline.projectData.revision;
    const expectedMarked = proposedCount - 1; // один proposed уходит в selected → approved
    const expectedApprovedAfter = approvedCount; // −1 исключён +1 утверждён из выбранного
    const expectedExcludedAfter = 1;
    const searchTerm = (() => {
      const generic = new Set(['иркутск', 'иркутская', 'область', 'обл', 'улица', 'муниципальный', 'округ', 'имени', 'участок', 'участка', 'земельный', 'микрорайон', 'поселок', 'посёлок', 'деревня']);
      for (const item of baseline.items) {
        const addr = (item.snapshot && item.snapshot.address) || '';
        const words = addr.split(/[^A-Za-zА-Яа-яЁё0-9-]+/);
        for (const raw of words) {
          const token = raw.trim();
          if (token.length < 5 || generic.has(token.toLowerCase())) continue;
          const count = baseline.items.filter((it) => JSON.stringify(it).toLowerCase().includes(token.toLowerCase())).length;
          if (count === 1) return token;
        }
      }
      return 'Таёжник';
    })();

    await step('0b. Исходное состояние проекта (ожидания сценария)', async () => {
      check('в проекте 50 кандидатов', totalCount === 50, 'total=' + totalCount + ', counts=' + JSON.stringify(baseline.counts));
      check('утверждённых аналогов не меньше 5', approvedCount >= 5, 'approved=' + approvedCount);
      check('есть предложенные кандидаты (для finish/массовых операций)', proposedCount >= 1, 'proposed=' + proposedCount);
      check('GET comparables/assets/readiness отвечают 200',
        baseline.statuses.comparables === 200 && baseline.statuses.assets === 200 && baseline.statuses.readiness === 200,
        JSON.stringify(baseline.statuses));
      const rc = baseline.readiness.counts.comparables;
      check('readiness: comparative min=1, required=1', Number(rc.min) === 1 && Number(rc.required) === 1, JSON.stringify(rc));
    });

    /* ============================================================ */
    /* A. Comparables: initial render, statuses, tabs, finish       */
    /* ============================================================ */

    await step('A. Экран аналогов: 50 карточек, статусы, счётчики, сводка finish', async () => {
      await goTab('comparables');
      await waitCards(totalCount, 'all cards');
      const cards = await page.locator('[data-wc="comparable-card"]').count();
      check('экран аналогов показывает 50 карточек', cards === 50, 'cards=' + cards);

      const tabs = await tabCounts();
      check('табы статусов с counts', tabs['Все'] === totalCount && tabs['Предложенные'] === proposedCount &&
        tabs['Утверждённые'] === approvedCount && tabs['Выбранные'] === 0 && tabs['Отклонённые'] === 0 &&
        tabs['Не использованы'] === 0 && tabs['Исключённые'] === 0,
        JSON.stringify(tabs));

      const proposedBadges = await page.locator('[data-wc="comparable-card"] .ock-badge', { hasText: 'Предложен системой' }).count();
      const approvedBadges = await page.locator('[data-wc="comparable-card"] .ock-badge', { hasText: 'Утверждён' }).count();
      check('русские бейджи статусов: 45 «Предложен системой» и 5 «Утверждён»', proposedBadges === proposedCount && approvedBadges === approvedCount,
        'proposed=' + proposedBadges + ', approved=' + approvedBadges);

      const approvedCard = page.locator(`[data-wc="comparable-card"][data-id="${approvedIds[0]}"]`);
      const approvedText = norm(await approvedCard.innerText());
      check('approved: снимок зафиксирован, автор и дата', approvedText.includes('Снимок зафиксирован') && /Утвердил:/.test(approvedText) && /\d{2}\.\d{2}\.\d{4}/.test(approvedText),
        approvedText.slice(0, 300));
      check('approved: кнопки «К сравнению» и «Открыть карточку»',
        (await approvedCard.locator('[data-wc="item-compare"]').count()) === 1 && (await approvedCard.locator('[data-wc="item-card"]').count()) === 1);
      check('approved: не предлагает одиночное «Утвердить»', (await approvedCard.locator('[data-wc="item-approve"]').count()) === 0);

      const proposedCard = page.locator(`[data-wc="comparable-card"][data-id="${proposedIds[0]}"]`);
      const proposedText = norm(await proposedCard.innerText());
      check('proposed: score 0–100, «Оценка близости», объяснение сворачиваемо',
        /оценка близости/i.test(proposedText) && /\/\s*100/.test(proposedText) && (await proposedCard.locator('details[data-wc="why"]').count()) === 1,
        proposedText.slice(0, 220));
      check('proposed: кнопки «Утвердить» / «Отклонить»',
        (await proposedCard.locator('[data-wc="item-approve"]').count()) === 1 && (await proposedCard.locator('[data-wc="item-reject"]').count()) === 1);

      const bulkButtons = ['approve', 'reject', 'select', 'unapprove', 'exclude', 'not_used', 'restore'];
      const presentBulk = [];
      for (const action of bulkButtons) {
        presentBulk.push({ action, count: await page.locator(`[data-wc="bulk-${action}"]`).count() });
      }
      check('панель массовых действий: все 7 кнопок присутствуют', presentBulk.every((b) => b.count === 1), JSON.stringify(presentBulk));
      check('«Выбрать все на странице», «Очистить выбор», «Сравнить выбранные» присутствуют',
        (await page.locator('[data-wc="select-all-page"]').count()) === 1 && (await page.locator('[data-wc="clear-selection"]').count()) === 1 &&
        (await page.locator('[data-wc="compare-selected"]').count()) === 1);
      check('«Завершить подбор аналогов» присутствует и доступна при наличии proposed',
        (await page.locator('[data-wc="finish-open"]').count()) === 1 && (await page.locator('[data-wc="finish-open"]').isEnabled()),
        (await page.locator('[data-wc="finish-open"]').innerText()).trim());
      check('«К сравнению» и «К расчёту» присутствуют',
        (await page.locator('[data-wc="compare-open"]').count()) === 1 && (await page.locator('[data-wc="go-calculation"]').count()) === 1);

      const finishText = norm(await page.locator('.wc-finish-card').innerText());
      check('finish: пояснение про статус «не использован» и только утверждённые',
        finishText.includes('Нерассмотренные кандидаты получат статус «не использован» и останутся в истории; в расчёте участвуют только утверждённые.'));
      check('finish: сводка «Утверждено 5 / Нерассмотрено 45 / Требуется ≥ 1»',
        finishText.includes('Утверждено') && finishText.includes('Нерассмотрено') && /≥\s*1/.test(finishText) && finishText.includes(String(approvedCount)) && finishText.includes(String(proposedCount)),
        finishText.slice(0, 500));
      check('finish: методика из readiness указана', /Сравнительный подход/.test(finishText), finishText.slice(0, 400));

      await page.evaluate(() => { const s = document.querySelector('.app-content'); if (s) s.scrollTo(0, 0); });
      await page.waitForTimeout(250);
      await shot('01-comparables-top.png');
      await scrollTo('.wc-cmp-list', -120);
      await shot('02-comparables-list.png');
    });

    /* ============================================================ */
    /* B. Filters, search, selection, bulk availability             */
    /* ============================================================ */

    await step('B. Фильтры статусов, поиск, выбор и доступность массовых действий', async () => {
      await clickStatusTab('Утверждённые');
      await waitCards(approvedCount, 'approved filter');
      check('фильтр «Утверждённые» показывает 5 карточек', (await page.locator('[data-wc="comparable-card"]').count()) === approvedCount);
      await shot('03-comparables-filter-approved.png');

      await clickStatusTab('Предложенные');
      await waitCards(proposedCount, 'proposed filter');
      check('фильтр «Предложенные» показывает 45 карточек', (await page.locator('[data-wc="comparable-card"]').count()) === proposedCount);

      const firstProposed = page.locator(`[data-wc="comparable-card"][data-id="${proposedIds[0]}"]`);
      await firstProposed.locator('.wc-cmp-card__check label.ock-check').click();
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 1 аналог') !== -1, 'Выбрано: 1 аналог');
      check('чекбокс карточки добавляет аналог в выбор', true);
      check('для выбранного proposed: «Утвердить» активна, «Снять утверждение»/«Восстановить» — нет',
        (await page.locator('[data-wc="bulk-approve"]').isEnabled()) &&
        !(await page.locator('[data-wc="bulk-unapprove"]').isEnabled()) &&
        !(await page.locator('[data-wc="bulk-restore"]').isEnabled()));
      check('«Сравнить выбранные» активируется при выборе', await page.locator('[data-wc="compare-selected"]').isEnabled());
      await scrollTo('.wc-bulk', -80);
      await shot('04-comparables-selection.png');

      await page.locator('[data-wc="clear-selection"]').click();
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 0 аналогов') !== -1, 'clear selection');

      // «Выбрать все на странице» selects only the filtered page.
      await page.locator('.wc-bulk__select label.ock-check').click();
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: ' + proposedCount + ' аналогов') !== -1, 'select all on page');
      check('«Выбрать все на странице» выбирает все 45 отфильтрованных', (await page.locator('[data-wc="comparable-card"] .wc-cmp-card__check input:checked').count()) === proposedCount);
      await page.locator('[data-wc="clear-selection"]').click();
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 0 аналогов') !== -1, 'clear after select-all');

      // Search across all (debounced 200ms).
      await clickStatusTab('Все');
      await waitCards(totalCount, 'all after filter reset');
      await page.locator('#comparables-search-query').fill(searchTerm);
      await waitFor(async () => (await page.locator('[data-wc="comparable-card"]').count()) === 1, 'search ' + searchTerm + ' → 1 card');
      const searchCardText = norm(await page.locator('[data-wc="comparable-card"]').innerText());
      check('поиск по адресу находит 1 аналог (' + searchTerm + ')', searchCardText.toLowerCase().includes(searchTerm.toLowerCase()), searchCardText.slice(0, 160));
      const listCardText = norm(await page.locator('.ock-card').filter({ has: page.locator('.wc-list-toolbar') }).first().innerText());
      check('поиск: счётчик «Показано 1 из 50»', listCardText.includes('Показано 1 из 50'), listCardText.slice(0, 200));
      await page.locator('#comparables-search-query').fill('');
      await waitCards(totalCount, 'search cleared');
      check('сброс поиска возвращает все 50', true);

      // Eligible transitions for approved selection.
      await clickStatusTab('Утверждённые');
      await waitCards(approvedCount, 'approved again');
      await selectCard(approvedIds[0]);
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 1 аналог') !== -1, 'approved selected');
      check('для выбранного approved: «Снять утверждение» и «Исключить из выборки» активны, «Утвердить» — нет',
        (await page.locator('[data-wc="bulk-unapprove"]').isEnabled()) &&
        (await page.locator('[data-wc="bulk-exclude"]').isEnabled()) &&
        !(await page.locator('[data-wc="bulk-approve"]').isEnabled()));
      await page.locator('[data-wc="clear-selection"]').click();
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 0') !== -1, 'clear approved selection');
      await clickStatusTab('Все');
      await waitCards(totalCount, 'all final B');
    });

    /* ============================================================ */
    /* C. Compare: table, deviations, missing, formula, why         */
    /* ============================================================ */

    await step('C. «К сравнению»: таблица объекта и 5 утверждённых аналогов', async () => {
      await page.locator('[data-wc="compare-open"]').click();
      await waitFor(async () => page.url().indexOf('/projects/' + projectId + '/compare') !== -1, 'compare URL');
      await waitFor(async () => (await page.locator('[data-wc="compare-table"]').count()) === 1, 'compare table');
      await waitCompCols(approvedCount, 'approved columns');
      check('URL перехода: #/projects/<id>/compare', page.url().includes('#/projects/' + projectId + '/compare'), page.url());
      check('вкладка «Сравнение» активна в ProjectTabs',
        /Сравнение/.test(norm(await page.locator('[aria-label="Разделы проекта"] [role="tab"][aria-selected="true"]').first().innerText().catch(() => ''))),
        await page.locator('[aria-label="Разделы проекта"] [role="tab"][aria-selected="true"]').first().innerText().catch(() => 'n/a'));

      const subjectText = norm(await page.locator('[data-wc="subject-summary"]').innerText());
      check('объект оценки: адрес, тип, площадь из assets', subjectText.includes('Улица пушкина') && subjectText.includes('Земельный участок') && subjectText.includes('300 м²'), subjectText.slice(0, 220));
      check('объект оценки: отсутствующие поля и координаты помечены',
        /В карточке объекта нет данных:.*комнаты/.test(subjectText) && /Координаты объекта оценки не заданы/.test(subjectText), subjectText.slice(0, 360));

      const colIds = await page.locator('[data-wc="comp-col"]').evaluateAll((els) => els.map((el) => el.getAttribute('data-comparable-id')));
      check('колонки = все 5 утверждённых аналогов (rank 1..5)', approvedIds.every((id) => colIds.includes(id)) && colIds.length === approvedCount, colIds.join(','));

      const caption = norm(await page.locator('[data-wc="compare-table"] caption').innerText());
      check('таблица имеет caption', caption.includes('Сравнение объекта оценки') && caption.includes('характеристики') && caption.includes('корректировки'), caption.slice(0, 160));
      const colScopes = await page.locator('[data-wc="compare-table"] thead th').evaluateAll((els) => els.map((el) => el.getAttribute('scope')));
      const rowScopes = await page.locator('[data-wc="compare-table"] tbody th').evaluateAll((els) => els.map((el) => el.getAttribute('scope')));
      check('все th имеют scope: col у заголовков, row у строк', colScopes.length === approvedCount + 2 && colScopes.every((s) => s === 'col') && rowScopes.length >= 20 && rowScopes.every((s) => s === 'row'),
        'cols=' + colScopes.length + ', rows=' + rowScopes.length);

      const requiredRows = ['area', 'rooms', 'floor', 'floors_total', 'property_type', 'walls', 'year_built', 'condition', 'price', 'price_per_m2', 'distance', 'score', 'status', 'adj_torg', 'adj_loc', 'adj_rep', 'adj_flr', 'adj_sum', 'adj_price'];
      const missingRows = [];
      for (const key of requiredRows) if (!(await page.locator(`[data-wc="compare-table"] [data-row="${key}"]`).count())) missingRows.push(key);
      check('строки характеристик: площадь, комнаты, этаж, этажность, тип, стены, год, состояние, цена, цена/м², расстояние, score, статус, 4 поправки, сумма, скорр. цена',
        missingRows.length === 0, 'missing=' + JSON.stringify(missingRows));

      const areaRow = page.locator('[data-wc="compare-table"] [data-row="area"]');
      const areaText = norm(await areaRow.innerText());
      check('площадь: совпадение 300 м² и отклонения с абсолютом и %', areaText.includes('совпадает') && /[+−]\d.*м² \([+−]\d.*%\)/.test(areaText) && areaText.includes('300 м²'), areaText.slice(0, 260));
      check('отклонения подсвечены: есть .wc-cell--diff и .wc-cell--match', (await page.locator('[data-wc="compare-table"] .wc-cell--diff').count()) > 0 && (await page.locator('[data-wc="compare-table"] .wc-cell--match').count()) > 0);

      const roomsRowText = norm(await page.locator('[data-wc="compare-table"] [data-row="rooms"]').innerText());
      check('комнаты: «нет данных» (не 0) у объекта и аналогов, без нулей', roomsRowText.includes('нет данных') && !/\b0 комн/.test(roomsRowText) && (await page.locator('[data-wc="compare-table"] [data-row="rooms"] .wc-cell--missing').count()) === approvedCount + 1, roomsRowText.slice(0, 200));

      const priceRowText = norm(await page.locator('[data-wc="compare-table"] [data-row="price"]').innerText());
      check('цена: у аналогов суммы, у объекта — «нет данных» (цена в карточке не задана)',
        /2\s*100\s*000\s*₽/.test(priceRowText) && /цена объекта оценки не задана/.test(priceRowText), priceRowText.slice(0, 260));
      const ppmRowText = norm(await page.locator('[data-wc="compare-table"] [data-row="price_per_m2"]').innerText());
      check('цена за м²: серверные значения и пометка отсутствия базы у объекта', /7\s*000\s*₽\s*\/\s*м²/.test(ppmRowText) && ppmRowText.includes('цена объекта оценки не задана'), ppmRowText.slice(0, 220));

      const distRowText = norm(await page.locator('[data-wc="compare-table"] [data-row="distance"]').innerText());
      check('расстояние: нет координат → «нет данных» с пояснением', distRowText.includes('нет данных') && distRowText.includes('не заданы координаты'), distRowText.slice(0, 180));

      const scoreRowText = norm(await page.locator('[data-wc="compare-table"] [data-row="score"]').innerText());
      check('сходство показано в шкале 0–100 (99,1 / 100), а не 0.9907', scoreRowText.includes('99,1 / 100') && !/0\.9907\s*\/\s*100/.test(scoreRowText), scoreRowText.slice(0, 200));

      const adjSumText = norm(await page.locator('[data-wc="compare-table"] [data-row="adj_sum"]').innerText());
      const adjPriceText = norm(await page.locator('[data-wc="compare-table"] [data-row="adj_price"]').innerText());
      check('поправки: не заданы → «не задана», сумма 0% с пояснением (не выдуманы)',
        (await page.locator('[data-wc="compare-table"] [data-row="adj_torg"] .wc-cell--missing').count()) === approvedCount &&
        adjSumText.includes('0%') && adjSumText.includes('поправки не заданы — приняты за 0%'), adjSumText.slice(0, 200));
      check('скорр. цена за м²: расчётно, до округления; 7 000 ₽ / м²; формула указана',
        adjPriceText.includes('7 000 ₽ / м²') && adjPriceText.includes('расчётно, до округления') &&
        norm(await page.locator('.wc-notes').innerText()).includes('Формула: (Цена / Площадь) × (1 + (Торг + Локация + Ремонт/состояние + Этаж) / 100)'),
        adjPriceText.slice(0, 240));

      const legendText = norm(await page.locator('#wc-compare-legend').innerText());
      check('легенда: отличие, совпадение, нет данных, расчётно, не применяется',
        ['отличие от объекта оценки', 'совпадение', 'нет данных', 'расчётно, до округления', 'не применяется / база сравнения'].every((t) => legendText.includes(t)), legendText.slice(0, 260));
      check('статусы в таблице — «Утверждён»', (await page.locator('[data-wc="compare-table"] [data-row="status"] .ock-badge', { hasText: 'Утверждён' }).count()) === approvedCount);

      const dlgCount = await page.locator('[role="dialog"]').count();
      check('модальных окон нет при загрузке сравнения', dlgCount === 0);

      await page.evaluate(() => { const s = document.querySelector('.app-content'); if (s) s.scrollTo(0, 0); });
      await page.waitForTimeout(250);
      await shot('05-compare-top.png');
      await scrollTo('[data-wc="compare-table-wrap"]', -90);
      await shot('06-compare-table.png');
      await scrollTo('[data-wc="compare-table"] [data-row="adj_price"]', -120);
      await shot('07-compare-table-bottom.png');
    });

    await step('C2. Сортировка колонок, чипы, пустой выбор колонок, переключатель selected', async () => {
      const wrap = page.locator('[data-wc="compare-table-wrap"]');
      check('обёртка таблицы — region с tabindex=0 (клавиатурный скролл)', (await wrap.getAttribute('role')) === 'region' && (await wrap.getAttribute('tabindex')) === '0');

      const expectedMinPpmId = (() => {
        let best = null;
        for (const item of baseline.items.filter((x) => x.status === 'approved')) {
          const s = item.snapshot || {};
          let ppm = toNum(s.price_per_m2);
          if (ppm == null) { const p = toNum(s.price); const a = toNum(s.area_m2); if (p && a) ppm = p / a; }
          if (ppm != null && (!best || ppm < best.value - 1e-9)) best = { id: item.id, value: ppm };
        }
        return best ? best.id : null;
      })();
      const expectedMinAreaId = (() => {
        let best = null;
        for (const item of baseline.items.filter((x) => x.status === 'approved')) {
          const a = toNum((item.snapshot || {}).area_m2);
          if (a != null && (!best || a < best.value)) best = { id: item.id, value: a };
        }
        return best ? best.id : null;
      })();
      const expectedMaxScoreId = (() => {
        let best = null;
        for (const item of baseline.items.filter((x) => x.status === 'approved')) {
          const score = toNum(item.score);
          if (score != null && (!best || score > best.value)) best = { id: item.id, value: score };
        }
        return best ? best.id : null;
      })();
      const expectedRank1Id = (() => {
        let best = null;
        for (const item of baseline.items.filter((x) => x.status === 'approved')) {
          if (item.rank != null && (!best || item.rank < best.rank)) best = { id: item.id, rank: item.rank };
        }
        return best ? best.id : approvedIds[0];
      })();

      const firstColId = async () => page.locator('[data-wc="comp-col"]').first().getAttribute('data-comparable-id');
      await page.locator('[data-wc="compare-sort"]').selectOption('price_per_m2');
      await waitFor(async () => (await firstColId()) === expectedMinPpmId, 'sort by price/m2');
      check('сортировка по цене за м² ставит минимальную первой', true, expectedMinPpmId);
      await shot('08-compare-sorted-ppm.png');
      await page.locator('[data-wc="compare-sort"]').selectOption('area');
      await waitFor(async () => (await firstColId()) === expectedMinAreaId, 'sort by area');
      check('сортировка по площади ставит минимальную первой', true, expectedMinAreaId);
      await page.locator('[data-wc="compare-sort"]').selectOption('score');
      await waitFor(async () => (await firstColId()) === expectedMaxScoreId, 'sort by score');
      check('сортировка по сходству ставит максимальный score первым', true, expectedMaxScoreId);
      await page.locator('[data-wc="compare-sort"]').selectOption('rank');
      await waitFor(async () => (await firstColId()) === expectedRank1Id, 'sort by rank');
      check('сортировка по ранжированию возвращает ранг 1 первой', true, expectedRank1Id);

      // chips: untick first column, then back.
      await scrollTo('.wc-chips', -110);
      const firstId = await firstColId();
      const chip = page.locator(`[data-wc="compare-chip"][data-comparable-id="${firstId}"]`);
      await chip.locator('input').click();
      await waitCompCols(approvedCount - 1, 'after untick chip');
      check('снятие чипа убирает колонку из таблицы', (await page.locator(`[data-wc="comp-col"][data-comparable-id="${firstId}"]`).count()) === 0);
      await page.locator(`[data-wc="compare-chip"][data-comparable-id="${firstId}"] input`).click();
      await waitCompCols(approvedCount, 'after re-tick chip');
      check('возврат чипа возвращает колонку', true);

      await page.locator('[data-wc="clear-compare"]').click();
      await waitCompCols(0, 'clear chosen');
      const emptyText = norm(await page.locator('.wc-compare').innerText());
      check('снятие всех колонок → empty state «Аналоги для сравнения не выбраны»', emptyText.includes('Аналоги для сравнения не выбраны'));
      await shot('09-compare-empty-chosen.png');
      await page.locator('[data-wc="empty-select-all"]').click();
      await waitCompCols(approvedCount, 'select all from empty state');
      check('«Выбрать все аналоги» из empty state возвращает колонки', true);

      check('переключатель «Включать выбранные (selected)» присутствует и включён по умолчанию',
        (await page.locator('[data-wc="include-selected"]').count()) === 1 && (await page.locator('[data-wc="include-selected"]').isChecked()));
    });

    await step('C3. «Почему предложен»: объяснимость, компоненты, предупреждение', async () => {
      const whyCount = await page.locator('[data-wc="why-details"]').count();
      check('секция «Почему предложен» содержит блок для каждого из 5 аналогов', whyCount === approvedCount, 'why=' + whyCount);
      const cardText = norm(await page.locator('.wc-why-list').locator('xpath=ancestor::section[1]').innerText());
      check('предупреждение «Сходство — не пригодность» и «не доказывает пригодность»',
        cardText.includes('Сходство — не пригодность') && cardText.includes('не доказывает пригодность'));

      const firstWhy = page.locator('[data-wc="why-details"]').first();
      check('секции объяснения по умолчанию свёрнуты', !(await firstWhy.evaluate((el) => el.hasAttribute('open'))));
      await firstWhy.locator('summary').click();
      await page.waitForTimeout(350);
      const whyText = norm(await firstWhy.innerText());
      check('объяснение раскрывается', await firstWhy.evaluate((el) => el.hasAttribute('open')));
      check('таблица компонентов: критерий, вес, вклад, значение, детали',
        whyText.includes('Критерий') && whyText.includes('Вес критерия') && whyText.includes('Вклад в сходство') && whyText.includes('Детали'));
      check('компоненты baseline-v2: площадь, тип, давность', whyText.includes('Площадь') && whyText.includes('Тип объекта') && whyText.includes('Давность наблюдения'));
      check('вклад и вес пересчитаны (38,5 из 100; 38,5% от Σ; 99,1 из 100)', whyText.includes('38,5 из 100') && whyText.includes('38,5% от Σ') && whyText.includes('99,1 из 100'), whyText.slice(0, 500));
      check('детали переведены: |Δ| площади и «тот же тип объекта»', whyText.includes('площадь объекта оценки') && whyText.includes('тот же тип объекта'), whyText.slice(0, 500));
      check('недоступные критерии явно перечислены: Расстояние, Комнатность',
        whyText.includes('Не участвовали в оценке (нет данных)') && whyText.includes('Расстояние') && whyText.includes('Комнатность'));
      check('предупреждение внутри блока «Почему предложен»', whyText.includes('не доказывает пригодность аналога для расчёта'));

      await scrollTo('[data-wc="why-details"]', -100);
      await shot('10-compare-why.png');
      await firstWhy.locator('summary').click();
      await page.waitForTimeout(200);
    });

    await step('C4. Карточка объекта: fallback-снимок и опциональный window.ObjectCard.open', async () => {
      await page.evaluate(() => { window.__wcOrigObjectCard = window.ObjectCard; window.ObjectCard = undefined; });
      const cardId = approvedIds[0];
      await scrollTo(`.wc-compare__actions-row td[data-comparable-id="${cardId}"]`, -160);
      const btn = page.locator(`.wc-compare__actions-row td[data-comparable-id="${cardId}"] [data-wc="compare-card"]`);
      check('в таблице есть кнопка «Открыть карточку»', (await btn.count()) === 1 && norm(await btn.innerText()).includes('Открыть карточку'));
      await btn.click();
      await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 1, 'fallback modal');
      const fallbackDialog = await dialog();
      const dlgText = norm(await fallbackDialog.innerText());
      check('fallback-панель открывается без ObjectCard', dlgText.includes('Карточка объекта — данные снимка') && dlgText.includes('снимок'), dlgText.slice(0, 220));
      check('fallback: адрес и данные snapshot (цена, площадь)', dlgText.includes('улица Терешковой') && /2\s*100\s*000\s*₽/.test(dlgText) && dlgText.includes('300 м²'), dlgText.slice(0, 400));
      const sourceLink = page.locator('[data-wc="fallback-source"]');
      const href = await sourceLink.getAttribute('href');
      check('fallback: кнопка «Открыть источник» с внешней ссылкой', href && /^https?:\/\//.test(href) && norm(await sourceLink.innerText()).includes('Открыть источник'), String(href).slice(0, 120));
      await shot('11-fallback-card.png');
      await fallbackDialog.locator('.ock-modal-panel__foot button').filter({ hasText: 'Закрыть' }).click();
      await dialogClosed();

      await page.evaluate(() => {
        window.__wcOpen = null;
        window.ObjectCard = {
          open: function (opts) {
            window.__wcOpen = {
              projectId: opts.projectId,
              listingId: opts.listingId,
              observationId: opts.observationId,
              hasOnChanged: typeof opts.onChanged === 'function',
              hasOnClosed: typeof opts.onClosed === 'function'
            };
          }
        };
      });
      await page.locator(`.wc-compare__actions-row td[data-comparable-id="${cardId}"] [data-wc="compare-card"]`).click();
      await waitFor(async () => page.evaluate(() => !!window.__wcOpen), 'ObjectCard.open call');
      const call = await page.evaluate(() => window.__wcOpen);
      const expectedItem = baseline.items.find((item) => item.id === cardId);
      check('ObjectCard.open вызван с {projectId, listingId, observationId, onChanged, onClosed}',
        call.projectId === projectId && call.listingId === expectedItem.snapshot.listing_id && call.observationId === expectedItem.observation_id &&
        call.hasOnChanged && call.hasOnClosed, JSON.stringify(call));
      check('при наличии ObjectCard fallback-модалка не открывается', (await page.locator('[role="dialog"]').count()) === 0);
      await page.evaluate(() => { window.ObjectCard = window.__wcOrigObjectCard; delete window.__wcOrigObjectCard; delete window.__wcOpen; });
    });

    await step('C5. Мобильный адаптив (390px) и доступность', async () => {
      await page.setViewportSize({ width: 390, height: 844 });
      await page.waitForTimeout(450);
      await page.evaluate(() => { const s = document.querySelector('.app-content'); if (s) s.scrollTo(0, 0); });
      await page.waitForTimeout(250);
      const mobile = await page.evaluate(() => {
        const wrap = document.querySelector('[data-wc="compare-table-wrap"]');
        return {
          doc: document.documentElement.scrollWidth,
          win: window.innerWidth,
          wrapClient: wrap ? wrap.clientWidth : null,
          wrapScroll: wrap ? wrap.scrollWidth : null,
          wrapOverflow: wrap ? getComputedStyle(wrap).overflowX : null
        };
      });
      check('мобильный: страница не переполнена по горизонтали (390px)', mobile.doc <= mobile.win + 1 && mobile.win === 390, JSON.stringify(mobile));
      check('мобильный: таблица прокручивается горизонтально внутри обёртки', mobile.wrapScroll > mobile.wrapClient && (mobile.wrapOverflow === 'auto' || mobile.wrapOverflow === 'scroll'), JSON.stringify(mobile));
      await shot('12-compare-mobile-top.png');
      // На мобильном скроллится документ (app-content overflow: visible), поэтому scrollIntoView.
      await page.locator('.wc-overview').scrollIntoViewIfNeeded();
      await page.waitForTimeout(350);
      await shot('12b-compare-mobile-overview.png');
      await page.locator('[data-wc="compare-table-wrap"]').scrollIntoViewIfNeeded();
      await page.waitForTimeout(350);
      await shot('12c-compare-mobile-table.png');

      const a11y = await page.evaluate(() => {
        const table = document.querySelector('[data-wc="compare-table"]');
        const ths = table ? Array.from(table.querySelectorAll('th')) : [];
        const buttons = Array.from(document.querySelectorAll('button')).filter((el) => el.offsetParent !== null);
        const unnamed = buttons.filter((el) => !(el.textContent || '').trim() && !el.getAttribute('aria-label') && !el.getAttribute('aria-labelledby'));
        const checkboxInputs = Array.from(document.querySelectorAll('input[type="checkbox"]')).filter((el) => el.offsetParent !== null || el.closest('label'));
        const unnamedChecks = checkboxInputs.filter((el) => !el.getAttribute('aria-label') && !(el.closest('label') && (el.closest('label').textContent || '').trim()));
        return {
          thTotal: ths.length,
          thScoped: ths.filter((th) => th.getAttribute('scope')).length,
          buttons: buttons.length,
          unnamedButtons: unnamed.map((el) => (el.textContent || '').trim().slice(0, 40)),
          unnamedChecks: unnamedChecks.length
        };
      });
      check('доступность: у всех th есть scope', a11y.thTotal > 0 && a11y.thScoped === a11y.thTotal, JSON.stringify({ total: a11y.thTotal, scoped: a11y.thScoped }));
      check('доступность: у всех видимых кнопок есть доступное имя', a11y.unnamedButtons.length === 0, JSON.stringify(a11y.unnamedButtons));
      check('доступность: у чекбоксов есть подпись или aria-label', a11y.unnamedChecks === 0, String(a11y.unnamedChecks));

      const localCss = readFileSync(join(webRoot, 'css', 'workflow-compare.css'), 'utf8');
      check('CSS: focus-visible / focus-within стили для wc-* есть', /:focus-visible/.test(localCss) && /:focus-within/.test(localCss));
      check('CSS: все новые правила scoped под .wc-* (нет голых селекторов)',
        !/^\s*(body|html|table|button|input|select|textarea|\.ock-[^\s{,]+)\s*[,{]/m.test(localCss));
      check('CSS: файл не пустой и содержит адаптивные media-запросы', localCss.length > 3000 && /@media\s*\(max-width/.test(localCss));

      await page.setViewportSize({ width: 1440, height: 1000 });
      await page.waitForTimeout(350);
    });

    /* ============================================================ */
    /* D. «Сравнить выбранные»: cmp_ids + localStorage               */
    /* ============================================================ */

    await step('D. «Сравнить выбранные»: cmp_ids в hash, localStorage, одна колонка', async () => {
      await page.locator('[data-wc="back-to-comparables"]').click();
      await waitCards(totalCount, 'back to comparables');
      await clickStatusTab('Утверждённые');
      await waitCards(approvedCount, 'approved for compare-selected');

      // Fallback «Открыть карточку» в списке (без window.ObjectCard).
      await page.evaluate(() => { window.__wcOrigObjectCardList = window.ObjectCard; window.ObjectCard = undefined; });
      const firstApprovedCard = page.locator(`[data-wc="comparable-card"][data-id="${approvedIds[0]}"]`);
      await firstApprovedCard.locator('[data-wc="item-card"]').click();
      await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 1, 'list fallback modal');
      const listFallbackDialog = await dialog();
      const listFallbackText = norm(await listFallbackDialog.innerText());
      check('список: fallback-панель «Открыть карточку» со снимком и ссылкой на источник',
        listFallbackText.includes('Карточка объекта — данные снимка') && listFallbackText.includes('улица Терешковой') &&
        (await listFallbackDialog.locator('[data-wc="fallback-source"]').count()) === 1, listFallbackText.slice(0, 260));
      await shot('11b-list-fallback.png');
      await listFallbackDialog.locator('.ock-modal-panel__foot button').filter({ hasText: 'Закрыть' }).click();
      await dialogClosed();
      await page.evaluate(() => { window.ObjectCard = window.__wcOrigObjectCardList; delete window.__wcOrigObjectCardList; });

      const chosenId = approvedIds[0];
      await selectCard(chosenId);
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 1 аналог') !== -1, 'one approved selected');
      await page.locator('[data-wc="compare-selected"]').click();
      await waitFor(async () => page.url().indexOf('/compare?cmp_ids=') !== -1, 'compare?cmp_ids URL');
      await waitFor(async () => (await page.locator('[data-wc="compare-table"]').count()) === 1, 'compare table via cmp_ids');
      await waitCompCols(1, 'cmp_ids single column');
      check('переход «Сравнить выбранные»: hash compare?cmp_ids=<выбранный id>', page.url().includes('compare?cmp_ids=') && page.url().includes(chosenId), page.url());
      check('cmp_ids ограничивает таблицу одной выбранной колонкой', (await page.locator('[data-wc="comp-col"]').first().getAttribute('data-comparable-id')) === chosenId);
      check('чипы показывают все утверждённые, отмечен ровно один', (await page.locator('[data-wc="compare-chip"]').count()) === approvedCount && (await page.locator('[data-wc="compare-chip"] input:checked').count()) === 1);

      const stored = await page.evaluate((pid) => {
        try { return JSON.parse(localStorage.getItem('ocenka.compare.ids.' + pid) || '[]'); } catch (error) { return null; }
      }, projectId);
      const chosenItem = baseline.items.find((item) => item.id === chosenId);
      const expectedRef = chosenItem.snapshot.listing_id || chosenItem.observation_id || chosenItem.snapshot.observation_id || chosenItem.id;
      check('localStorage ocenka.compare.ids.<projectId> содержит ref выбранного аналога', Array.isArray(stored) && stored.includes(expectedRef), JSON.stringify(stored));

      await page.locator('[data-wc="select-all-compare"]').click();
      await waitCompCols(approvedCount, 'select all after cmp_ids');
      check('«Выбрать все» после cmp_ids добавляет остальные колонки', true);
      await page.locator('[data-wc="back-to-comparables"]').click();
      await waitCards(totalCount, 'back after compare-selected');
      await clickStatusTab('Все');
    });

    await step('D2. ObjectCard → localStorage → сравнение: pinned proposed входит в чипы и таблицу', async () => {
      const pinnedItem = baseline.items.find((item) => item.id === proposedIds[0]);
      const pinnedRef = pinnedItem.snapshot.listing_id || pinnedItem.observation_id || pinnedItem.snapshot.observation_id || pinnedItem.id;
      await page.evaluate(({ pid, ref }) => {
        try { localStorage.setItem('ocenka.compare.ids.' + pid, JSON.stringify([ref])); } catch (error) { /* noop */ }
      }, { pid: projectId, ref: pinnedRef });
      await goTab('compare');
      await waitFor(async () => (await page.locator('[data-wc="compare-table"]').count()) === 1, 'compare table with pinned');
      await waitCompCols(approvedCount + 1, 'approved + pinned proposed columns');
      check('localStorage-пин (как пишет ObjectCard) добавляет proposed в сравнение по умолчанию',
        (await page.locator(`[data-wc="comp-col"][data-comparable-id="${proposedIds[0]}"]`).count()) === 1, 'pinned=' + pinnedRef);
      check('чипы включают pinned proposed; в таблице статус «Предложен системой»',
        (await page.locator('[data-wc="compare-chip"]').count()) === approvedCount + 1 &&
        /Предложен системой/.test(norm(await page.locator('.wc-compare-table').innerText())));
      check('для pinned proposed в таблице доступно «Утвердить»',
        (await page.locator(`.wc-compare__actions-row td[data-comparable-id="${proposedIds[0]}"] [data-wc="compare-approve"]`).count()) === 1);
      await shot('11c-compare-pinned-proposed.png');
      await page.evaluate((pid) => { try { localStorage.removeItem('ocenka.compare.ids.' + pid); } catch (error) { /* noop */ } }, projectId);
      await goTab('comparables');
      await waitCards(totalCount, 'back after pinned proposed');
      await clickStatusTab('Все');
    });

    /* ============================================================ */
    /* E. Overlay (mock) — empty state, bulk select, compare actions, finish */
    /* ============================================================ */

    await step('E. Mock-overlay: пустое состояние сравнения без утверждённых/выбранных', async () => {
      const ov = {
        items: clone(baseline.items),
        project: clone(baseline.projectData),
        baseReadiness: clone(baseline.readiness),
        required: Number(baseline.readiness.counts.comparables.required) > 0,
        min: Number(baseline.readiness.counts.comparables.min) || 0
      };
      overlayState.value = ov;
      fullOverlay.items = clone(baseline.items);
      await page.evaluate((pid) => { try { localStorage.removeItem('ocenka.compare.ids.' + pid); } catch (error) { /* noop */ } }, projectId);

      // Only proposed remain: no approved, no selected, no pinned.
      ov.items = ov.items.filter((item) => item.status === 'proposed' || item.status === 'selected');
      await goTab('compare');
      await waitFor(async () => (await page.locator('[data-wc="empty-go-comparables"]').count()) === 1, 'compare empty state');
      const emptyText = norm(await page.locator('.wc-compare').innerText());
      check('empty state сравнения: «Нет утверждённых или выбранных аналогов» и переход к подбору',
        emptyText.includes('Нет утверждённых или выбранных аналогов') && emptyText.includes('К подбору аналогов'));
      check('empty state: таблица не рисуется', (await page.locator('[data-wc="compare-table"]').count()) === 0);
      await shot('14-compare-empty.png');

      ov.items = clone(fullOverlay.items);
      await page.locator('[data-wc="empty-go-comparables"]').click();
      await waitCards(totalCount, 'back from empty compare');
      check('возврат из empty state открывает подбор снова', true);
    });

    await step('E2. Массовые «Отклонить» (confirm + 409 revision + повтор) и «Восстановить» в списке', async () => {
      const ov = overlayState.value;
      const rejectIds = [proposedIds[0], proposedIds[1]];
      await clickStatusTab('Предложенные');
      await waitCards(proposedCount, 'proposed for bulk reject');
      await selectCard(rejectIds[0]);
      await selectCard(rejectIds[1]);
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 2 аналога') !== -1, 'two proposed selected');
      await page.locator('#comparables-bulk-reason').fill('Тестовая причина (mock): не сопоставимы по площади');
      const revBefore = ov.project.revision;
      const callsBefore = apiCalls.length;
      await page.locator('[data-wc="bulk-reject"]').click();
      await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 1, 'bulk reject confirm modal');
      let dlgTxt = await dialogText();
      check('BulkConfirmModal: подтверждение опасного действия, количество и причина',
        dlgTxt.includes('Отклонить выбранные') && dlgTxt.includes('2 аналога') && dlgTxt.includes('Тестовая причина (mock): не сопоставимы по площади'),
        dlgTxt.slice(0, 360));
      await shot('14a-comparables-bulk-confirm.png');

      mockError = { endpoint: 'bulk', code: 'revision_conflict', bump: true };
      await page.locator('[data-wc="bulk-confirm"]').click();
      await waitFor(async () => /Конфликт версий/.test(await dialogText()), 'bulk revision conflict shown');
      dlgTxt = await dialogText();
      check('bulk 409 revision_conflict: сообщение в модалке, ревизия перечитана (bump)',
        dlgTxt.includes('Конфликт версий') && /Проект уже изменён/.test(dlgTxt) &&
        ov.project.revision === revBefore + 1 && apiCalls.length > callsBefore,
        'rev ' + revBefore + ' → ' + ov.project.revision + '; calls ' + callsBefore + ' → ' + apiCalls.length);
      check('после 409 bulk модалка осталась открытой для повтора', (await page.locator('[role="dialog"]').count()) === 1);
      await shot('14b-comparables-bulk-conflict.png');
      mockError = null;
      await page.waitForTimeout(450);

      await page.locator('[data-wc="bulk-confirm"]').click();
      await dialogClosed();
      await waitOverlayStatus(rejectIds[0], 'rejected');
      await waitOverlayStatus(rejectIds[1], 'rejected');
      await waitFor(async () => {
        const t = norm(await page.locator('.wc-comparables').innerText());
        return t.includes('обновлено 2') && t.includes('«Отклонить»');
      }, 'bulk reject notice');
      check('повторный bulk после 409 прошёл; notice «обновлено 2»', true);
      const rejReqs = mockRequests.filter((r) => r.endpoint === 'bulk' && r.body.action === 'reject');
      check('bulk reject: 2 запроса — первый с ожиданием revBefore и 409, второй со свежей ревизией, ids и reason',
        rejReqs.length === 2 && rejReqs[0].mode === 'mock-error' && rejReqs[0].body.expected_revision === revBefore &&
        rejReqs[1].mode === 'mock-success' && rejReqs[1].body.expected_revision === revBefore + 1 &&
        rejReqs[1].body.ids.length === 2 && rejReqs[1].body.reason === 'Тестовая причина (mock): не сопоставимы по площади',
        JSON.stringify(rejReqs.map((r) => ({ exp: r.body.expected_revision, mode: r.mode }))));
      await waitFor(async () => {
        const t = await tabCounts();
        return t['Предложенные'] === proposedCount - 2 && t['Отклонённые'] === 2;
      }, 'tabs after bulk reject');
      check('после bulk reject: предложенных 43, отклонённых 2', true);

      // Restore the two rejected comparables (no confirmation for a non-destructive action).
      await clickStatusTab('Отклонённые');
      await waitCards(2, 'rejected filter');
      await page.locator('.wc-bulk__select label.ock-check').click();
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 2 аналога') !== -1, 'two rejected selected');
      await page.locator('[data-wc="bulk-restore"]').click();
      await waitOverlayStatus(rejectIds[0], 'proposed');
      await waitOverlayStatus(rejectIds[1], 'proposed');
      await waitFor(async () => norm(await page.locator('.wc-comparables').innerText()).includes('«Восстановить»'), 'restore notice');
      await waitFor(async () => {
        const t = await tabCounts();
        return t['Предложенные'] === proposedCount && t['Отклонённые'] === 0;
      }, 'tabs after restore');
      check('массовое «Восстановить» (без confirm) возвращает 2 аналога в proposed', true);
      await waitFor(async () => JSON.stringify(countsOf(ov.items)) === JSON.stringify(countsOf(baseline.items)), 'overlay counts restored');
      check('после reject/restore счётчики overlay снова 5 approved / 45 proposed', true);
      await clickStatusTab('Все');
      await waitCards(totalCount, 'all after restore');
      await shot('14c-comparables-after-restore.png');
    });

    await step('F. Массовое «Выбрать» (mock) и сравнение с selected', async () => {
      const ov = overlayState.value;
      const selectId = proposedIds[0];
      await clickStatusTab('Предложенные');
      await waitCards(proposedCount, 'proposed for select');
      await selectCard(selectId);
      await waitFor(async () => (await page.locator('.wc-bulk__count').innerText()).indexOf('Выбрано: 1 аналог') !== -1, 'one proposed selected');
      const beforeCalls = apiCalls.length;
      const revBeforeSelect = ov.project.revision;
      await page.locator('[data-wc="bulk-select"]').click();
      await waitOverlayStatus(selectId, 'selected');
      await waitFor(async () => {
        const t = norm(await page.locator('.wc-comparables').innerText());
        return t.includes('обновлено 1') && t.includes('«Выбрать»');
      }, 'select notice');
      check('массовое «Выбрать» (без confirm) обновляет статус на «выбран пользователем»', true);
      check('после «Выбрать» UI перечитал данные (GET-запросы)', apiCalls.length > beforeCalls, 'calls before=' + beforeCalls + ', after=' + apiCalls.length);
      const selectReq = mockRequests[mockRequests.length - 1];
      check('bulk-запрос «Выбрать»: action=select, ids=[id], expected_revision=текущая ревизия, reason отсутствует',
        selectReq.endpoint === 'bulk' && selectReq.body.action === 'select' && Array.isArray(selectReq.body.ids) &&
        selectReq.body.ids.length === 1 && selectReq.body.ids[0] === selectId && selectReq.body.expected_revision === revBeforeSelect &&
        !('reason' in selectReq.body), JSON.stringify(selectReq.body));
      check('после «Выбрать»: proposed 44, selected 1 (overlay)', ov.items.filter((x) => x.status === 'proposed').length === proposedCount - 1 && ov.items.filter((x) => x.status === 'selected').length === 1);
      await waitFor(async () => {
        const t = await tabCounts();
        return t['Предложенные'] === proposedCount - 1 && t['Выбранные'] === 1;
      }, 'tabs after select');
      check('счётчики табов после «Выбрать» обновлены', true);
      await shot('15-comparables-after-select.png');

      // Compare must include approved + selected by default.
      await page.locator('[data-wc="compare-open"]').click();
      await waitFor(async () => (await page.locator('[data-wc="compare-table"]').count()) === 1, 'compare with selected table');
      await waitCompCols(approvedCount + 1, 'approved + selected columns');
      check('сравнение по умолчанию включает 5 утверждённых + 1 выбранный', (await page.locator('[data-wc="comp-col"]').count()) === approvedCount + 1);
      check('выбранный аналог в таблице со статусом «Выбран пользователем»', /Выбран пользователем/.test(norm(await page.locator('.wc-compare-table').innerText())));
      check('переключатель «Включать выбранные» отмечен', await page.locator('[data-wc="include-selected"]').isChecked());
      await shot('16-compare-with-selected.png');

      await page.locator('.wc-overview__controls label.ock-check').click();
      await waitCompCols(approvedCount, 'include-selected off');
      check('выключение «Включать выбранные» убирает selected из таблицы и чипов', (await page.locator('[data-wc="compare-chip"]').count()) === approvedCount);
      await page.locator('.wc-overview__controls label.ock-check').click();
      await waitCompCols(approvedCount + 1, 'include-selected on');
      check('включение «Включать выбранные» возвращает selected', (await page.locator(`[data-wc="comp-col"][data-comparable-id="${selectId}"]`).count()) === 1);
    });

    await step('G. «Утвердить» из таблицы (bulk на 1, mock) с обоснованием', async () => {
      const ov = overlayState.value;
      const selectId = proposedIds[0];
      const revBefore = ov.project.revision;
      await scrollTo(`.wc-compare__actions-row td[data-comparable-id="${selectId}"]`, -160);
      await page.locator(`.wc-compare__actions-row td[data-comparable-id="${selectId}"] [data-wc="compare-approve"]`).click();
      await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 1, 'approve action modal');
      let dlgText = await dialogText();
      check('модалка «Утвердить аналог» из таблицы', dlgText.includes('Утвердить аналог') && dlgText.includes('Обоснование выбора (необязательно)'), dlgText.slice(0, 200));
      await page.locator('#wc-compare-action-reason').fill('Согласован: площадь и тип сопоставимы (mock)');
      await shot('17-compare-approve-modal.png');
      await page.locator('[data-wc="action-confirm"]').click();
      await dialogClosed();
      await waitOverlayStatus(selectId, 'approved');
      await waitFor(async () => norm(await page.locator('.wc-compare').innerText()).includes('Аналог утверждён'), 'approve notice');
      check('аналог утверждён из таблицы; статус в overlay = approved', true);
      const req = mockRequests[mockRequests.length - 1];
      check('compare-approve: bulk {action:approve, ids:[id], expected_revision, reason}',
        req.endpoint === 'bulk' && req.body.action === 'approve' && req.body.ids.length === 1 && req.body.ids[0] === selectId &&
        req.body.expected_revision === revBefore && req.body.reason === 'Согласован: площадь и тип сопоставимы (mock)', JSON.stringify(req.body));
      check('после утверждения: approved=6, selected=0 (overlay)', ov.items.filter((x) => x.status === 'approved').length === approvedCount + 1 && ov.items.filter((x) => x.status === 'selected').length === 0);
      await waitFor(async () => (await page.locator('[data-wc="comp-col"]').count()) === approvedCount + 1, 'columns after approve');
      check('после утверждения колонка остаётся и показывает статус «Утверждён»', (await page.locator(`[data-wc="comp-col"][data-comparable-id="${selectId}"]`).count()) === 1 && /Утверждён/.test(norm(await page.locator('[data-wc="compare-table"]').innerText())));
      await scrollTo('[data-wc="subject-summary"]', -40);
      await shot('18-compare-after-approve.png');
    });

    await step('H. «Исключить» из таблицы (bulk на 1, mock)', async () => {
      const ov = overlayState.value;
      const excludeId = approvedIds[0];
      const revBefore = ov.project.revision;
      const colsBefore = await page.locator('[data-wc="comp-col"]').count();
      await scrollTo(`.wc-compare__actions-row td[data-comparable-id="${excludeId}"]`, -160);
      await page.locator(`.wc-compare__actions-row td[data-comparable-id="${excludeId}"] [data-wc="compare-exclude"]`).click();
      await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 1, 'exclude modal');
      const dlgText = await dialogText();
      check('модалка «Исключить аналог из выборки»', dlgText.includes('Исключить аналог из выборки') && dlgText.includes('Причина исключения (необязательно)'), dlgText.slice(0, 200));
      await page.locator('#wc-compare-action-reason').fill('Не сопоставим по площади (mock)');
      await page.locator('[data-wc="action-confirm"]').click();
      await dialogClosed();
      await waitOverlayStatus(excludeId, 'excluded');
      await waitFor(async () => (await page.locator('[data-wc="comp-col"]').count()) === colsBefore - 1, 'column removed after exclude');
      check('исключённый аналог исчезает из таблицы', (await page.locator(`[data-wc="comp-col"][data-comparable-id="${excludeId}"]`).count()) === 0);
      check('после исключения: approved=5, excluded=1 (overlay)', ov.items.filter((x) => x.status === 'approved').length === approvedCount && ov.items.filter((x) => x.status === 'excluded').length === 1);
      const req = mockRequests[mockRequests.length - 1];
      check('compare-exclude: bulk {action:exclude, ids:[id], expected_revision, reason}',
        req.endpoint === 'bulk' && req.body.action === 'exclude' && req.body.ids.length === 1 && req.body.ids[0] === excludeId &&
        req.body.expected_revision === revBefore && req.body.reason === 'Не сопоставим по площади (mock)', JSON.stringify(req.body));
      const notice = norm(await page.locator('.wc-compare').innerText());
      check('уведомление об исключении показано', notice.includes('Аналог исключён из выборки'));
      await shot('19-compare-after-exclude.png');
      await scrollTo('[data-wc="compare-table"] [data-row="status"]', -120);
      await shot('20-compare-status-after-exclude.png');
    });

    await step('I. Завершение подбора: сводка, 409 insufficient, 409 revision conflict, успех', async () => {
      const ov = overlayState.value;
      await page.locator('[data-wc="back-to-comparables"]').click();
      await waitCards(totalCount, 'back before finish');
      await page.waitForTimeout(500);
      const finishText0 = norm(await page.locator('.wc-finish-card').innerText());
      const finishSummaryRe = new RegExp('Утверждено\\s*' + expectedApprovedAfter + '\\b');
      const finishUnconsideredRe = new RegExp('Нерассмотрено\\s*' + expectedMarked + '\\b');
      check('finish-сводка после mock-операций: Утверждено ' + expectedApprovedAfter + ', Нерассмотрено ' + expectedMarked + ', ≥ 1',
        finishSummaryRe.test(finishText0) && finishUnconsideredRe.test(finishText0) && /≥\s*1/.test(finishText0), finishText0.slice(0, 420));
      const tabsBefore = await tabCounts();
      check('табы перед finish: ' + expectedApprovedAfter + ' утверждено, ' + expectedExcludedAfter + ' исключён, ' + expectedMarked + ' предложено',
        tabsBefore['Утверждённые'] === expectedApprovedAfter && tabsBefore['Исключённые'] === expectedExcludedAfter && tabsBefore['Предложенные'] === expectedMarked, JSON.stringify(tabsBefore));

      await scrollTo('[data-wc="finish-open"]', -220);
      await page.locator('[data-wc="finish-open"]').click();
      await waitFor(async () => (await page.locator('[role="dialog"]').count()) === 1, 'finish modal');
      let dlgText = await dialogText();
      check('finish-модалка: пояснение и сводка', dlgText.includes('Нерассмотренные кандидаты получат статус «не использован» и останутся в истории; в расчёте участвуют только утверждённые.') &&
        /Утверждено/i.test(dlgText) && dlgText.includes(String(expectedApprovedAfter)) && dlgText.includes(String(expectedMarked)) && /≥\s*1/.test(dlgText), dlgText.slice(0, 500));
      await shot('21-finish-modal.png');

      // 409 insufficient_comparables
      mockError = {
        endpoint: 'finish',
        code: 'insufficient_comparables',
        detail: 'Нельзя завершить подбор: утверждено аналогов 0, требуется ≥1.',
        title: 'Недостаточно аналогов'
      };
      const revBeforeInsufficient = ov.project.revision;
      await page.locator('[data-wc="finish-confirm"]').click();
      await waitFor(async () => /Недостаточно утверждённых аналогов/.test(await dialogText()), 'insufficient error shown');
      dlgText = await dialogText();
      check('409 insufficient_comparables: понятный текст и серверная причина', dlgText.includes('Недостаточно утверждённых аналогов') && dlgText.includes('Нельзя завершить подбор'), dlgText.slice(0, 420));
      check('409 insufficient: модалка осталась открытой, состояние не изменено', (await page.locator('[role="dialog"]').count()) === 1 && ov.project.revision === revBeforeInsufficient);
      await shot('22-finish-insufficient-409.png');
      mockError = null;
      // Dismiss the error banner so the next attempt is clean.
      const noErrDialog = await dialog();
      const dismissErr = noErrDialog.locator('.banner--error button[aria-label="Скрыть сообщение"]').first();
      if (await dismissErr.count()) await dismissErr.click().catch(() => {});
      await page.waitForTimeout(200);

      // 409 revision_conflict (+bump overlay revision so UI can recover).
      mockError = { endpoint: 'finish', code: 'revision_conflict', bump: true };
      const revBeforeConflict = ov.project.revision;
      await page.locator('[data-wc="finish-confirm"]').click();
      await waitFor(async () => /Конфликт версий/.test(await dialogText()), 'finish revision conflict shown');
      dlgText = await dialogText();
      check('409 revision_conflict для finish: сообщение о конфликте и перечитывании', dlgText.includes('Конфликт версий') && /Проект уже изменён/.test(dlgText), dlgText.slice(0, 420));
      check('после 409 revision_conflict ревизия перечитана (overlay bump)', ov.project.revision === revBeforeConflict + 1, revBeforeConflict + ' → ' + ov.project.revision);
      await shot('23-finish-conflict-409.png');
      mockError = null;
      await page.waitForTimeout(450);

      // Retry with the fresh expected_revision → success.
      const revBeforeSuccess = ov.project.revision;
      await page.locator('[data-wc="finish-confirm"]').click();
      await dialogClosed();
      await waitFor(async () => ov.project.status === 'CALCULATING' && ov.project.selection_closed_at, 'finish applied in overlay');
      await waitFor(async () => (await page.locator('[data-wc="finish-result"]').count()) === 1, 'finish result banner');
      const finishReq = mockRequests[mockRequests.length - 1];
      check('повторный finish ушёл со свежей expected_revision', finishReq.endpoint === 'finish' && finishReq.body.expected_revision === revBeforeSuccess && finishReq.mode === 'mock-success', JSON.stringify({ expected: finishReq.body.expected_revision, revBeforeSuccess }));

      const countsAfter = countsOf(ov.items);
      check('finish: proposed/selected → not_used (' + expectedMarked + '), утверждённые сохранены (' + expectedApprovedAfter + '), excluded (' + expectedExcludedAfter + ')',
        countsAfter.proposed === 0 && countsAfter.selected === 0 && countsAfter.not_used === expectedMarked &&
        countsAfter.approved === expectedApprovedAfter && countsAfter.excluded === expectedExcludedAfter, JSON.stringify(countsAfter));
      await page.waitForTimeout(600);
      await waitFor(async () => (await page.locator('[data-wc="finish-open"]').isDisabled()), 'finish button disabled after success');
      await waitFor(async () => (await page.locator('[data-wc="go-calculation"]').count()) === 1, 'go-calculation visible after finish');
      const finishDoneText = norm(await page.locator('.wc-finish-card').innerText());
      const finishMessage = 'Подбор завершён: утверждено ' + expectedApprovedAfter + ', не использовано ' + expectedMarked + '.';
      check('результат finish: message, marked_not_used=' + expectedMarked + ', moved_to=Расчёт, revision, ready=true',
        finishDoneText.includes('Подбор аналогов завершён') && finishDoneText.includes(finishMessage) &&
        new RegExp('Отмечено «не использован»:\\s*' + expectedMarked + '\\b').test(finishDoneText) && /Новый этап:\s*Расчёт/.test(finishDoneText) &&
        /Ревизия проекта:\s*r\d+/.test(finishDoneText) && /Готовность к расчёту:\s*да/.test(finishDoneText), finishDoneText.slice(0, 700));
      check('после finish кнопка «Завершить подбор» заблокирована и подписана «Подбор завершён»',
        (await page.locator('[data-wc="finish-open"]').isDisabled()) && norm(await page.locator('[data-wc="finish-open"]').innerText()).includes('Подбор завершён'));
      check('после finish доступна кнопка «К расчёту»', (await page.locator('[data-wc="go-calculation"]').count()) === 1 && await page.locator('[data-wc="go-calculation"]').isEnabled());
      await waitFor(async () => { const t = await tabCounts(); return t['Не использованы'] === expectedMarked && t['Предложенные'] === 0 && t['Утверждённые'] === expectedApprovedAfter; }, 'tabs after finish');
      const tabsAfter = await tabCounts();
      check('табы после finish: ' + expectedMarked + ' «Не использованы», 0 предложенных, ' + expectedApprovedAfter + ' утверждённых',
        tabsAfter['Не использованы'] === expectedMarked && tabsAfter['Предложенные'] === 0 && tabsAfter['Утверждённые'] === expectedApprovedAfter, JSON.stringify(tabsAfter));

      await scrollTo('.wc-finish-card', -100);
      await shot('24-finish-success.png');
      await page.evaluate(() => { const s = document.querySelector('.app-content'); if (s) s.scrollTo(0, 0); });
      await page.waitForTimeout(250);
      await shot('25-comparables-after-finish-top.png');
    });

    /* ============================================================ */
    /* J. Read-only invariant + final report                        */
    /* ============================================================ */

    await step('J. Read-only инвариант: живой проект не изменён', async () => {
      overlayState.value = null;
      mockError = null;
      await page.waitForTimeout(400);
      const after = await readLiveState();
      report.after = summaryOf(after);
      check('ревизия проекта не изменилась', after.projectData.revision === baseRev, 'before=' + baseRev + ', after=' + after.projectData.revision);
      check('статус проекта не изменился', after.projectData.status === baseline.projectData.status, 'before=' + baseline.projectData.status + ', after=' + after.projectData.status);
      check('счётчики статусов аналогов не изменились', JSON.stringify(after.counts) === JSON.stringify(baseline.counts), JSON.stringify({ before: baseline.counts, after: after.counts }));
      check('общее число аналогов не изменилось', after.total === totalCount, after.total + ' vs ' + totalCount);

      check('ни одна реальная мутация не ушла в backend (все bulk/finish замоканы)', forbiddenRealMutations.length === 0, JSON.stringify(forbiddenRealMutations).slice(0, 500));
      const bulkCalls = mockRequests.filter((r) => r.endpoint === 'bulk').map((r) => r.body.action + ':' + r.mode);
      const finishCalls = mockRequests.filter((r) => r.endpoint === 'finish').map((r) => r.mode);
      check('mock-запросы: bulk (reject+409+повтор, restore, select, approve, exclude) и finish (2 ошибки + успех) перехвачены',
        bulkCalls.includes('reject:mock-error') && bulkCalls.filter((x) => x === 'reject:mock-success').length === 1 &&
        bulkCalls.includes('restore:mock-success') && bulkCalls.includes('select:mock-success') &&
        bulkCalls.includes('approve:mock-success') && bulkCalls.includes('exclude:mock-success') &&
        finishCalls.filter((m) => m === 'mock-error').length === 2 && finishCalls.filter((m) => m === 'mock-success').length === 1,
        JSON.stringify({ bulkCalls, finishCalls }));
      check('после снятия overlay UI снова читает живые данные',
        await page.evaluate(async () => (await fetch('/api/v1/projects/' + location.hash.split('/')[2] + '/comparables', { credentials: 'include' })).status) === 200);
    });

    await step('K. Консоль, 5xx и сетевые ошибки', async () => {
      // Три намеренных 409 (bulk revision_conflict, finish insufficient_comparables,
      // finish revision_conflict) браузер
      // логирует как "Failed to load resource ... 409"; это ожидаемый шум теста.
      const conflictNoise = report.console_errors.filter((text) => /Failed to load resource: the server responded with a status of 409/.test(text));
      const unexpectedConsole = report.console_errors.filter((text) => !/Failed to load resource: the server responded with a status of 409/.test(text));
      check('нет console errors (кроме 3 ожидаемых 409 от mock-тестов)', unexpectedConsole.length === 0 && conflictNoise.length === 3,
        JSON.stringify({ unexpected: unexpectedConsole.slice(0, 5), expected409: conflictNoise.length }));
      check('нет page errors', report.page_errors.length === 0, JSON.stringify(report.page_errors.slice(0, 5)));
      check('нет HTTP 5xx', report.http_5xx.length === 0, JSON.stringify(report.http_5xx.slice(0, 5)));
      const realFailures = report.request_failures.filter((f) => !/favicon|mark\.svg/.test(f));
      check('нет сетевых ошибок запросов', realFailures.length === 0, JSON.stringify(realFailures.slice(0, 5)));
    });

    report.screenshots = screenshots;
    const apiCounts = {};
    for (const call of apiCalls) {
      const key = call.method + ' ' + call.path;
      apiCounts[key] = (apiCounts[key] || 0) + 1;
    }
    report.api_call_counts = apiCounts;

    const integration = report.integration;
    const integrationReady = integration.index_has_compare_css && integration.index_has_compare_utils && integration.index_has_project_compare && integration.projectscreen_has_compare_route;
    check('интеграция lead: index.html + ProjectScreen содержат compare (справочно для local-режима)', integrationReady, JSON.stringify(integration));
  } catch (error) {
    issue('fatal', error);
    console.error('FATAL', error && error.stack ? error.stack : error);
  } finally {
    report.screenshots = screenshots;
    report.mock_requests = mockRequests;
    report.forbidden_real_mutations = forbiddenRealMutations;
    report.issues = report.issues || [];
    const failures = failedChecks + report.issues.length;
    report.summary = {
      finished_at: new Date().toISOString(),
      checks_passed: report.checks.filter((c) => c.ok).length,
      checks_failed: report.checks.filter((c) => !c.ok).length,
      issues: report.issues.length,
      screenshots: screenshots.length,
      read_only: {
        forbidden_real_mutations: forbiddenRealMutations.length,
        mock_requests: mockRequests.length
      },
      ok: failures === 0
    };
    try { writeFileSync(join(outDir, 'playwright-report.json'), JSON.stringify(report, null, 2)); } catch (error) { console.error('report write failed', error); }
    try { if (page && !page.isClosed()) await page.close(); } catch (error) { /* noop */ }
    try { if (context) await context.close(); } catch (error) { /* noop */ }
    try { if (browser) await browser.close(); } catch (error) { /* noop */ }
    console.log('\n====================================================');
    console.log('SUMMARY: checks passed=' + report.summary.checks_passed + ', failed=' + report.summary.checks_failed + ', issues=' + report.issues.length + ', screenshots=' + screenshots.length);
    console.log('REPORT: ' + join(outDir, 'playwright-report.json'));
    if (!report.summary.ok) {
      for (const item of report.checks.filter((c) => !c.ok)) console.log('  FAILED CHECK: ' + item.name + ' — ' + item.detail.slice(0, 300));
      for (const item of report.issues) console.log('  ISSUE: ' + item.name + ' — ' + item.error.slice(0, 500));
      process.exitCode = 1;
    }
  }
}

main().catch((error) => {
  console.error(error && error.stack ? error.stack : error);
  process.exit(1);
});
