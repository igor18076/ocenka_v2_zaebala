/* =====================================================================
   Local smoke harness: static server for apps/web + contract-shaped mock
   of /api/v1. Used only for manual/headless checks without Docker.
   NOT part of the deployed frontend; never serves real data.

   Usage: node apps/web/tools/mock-api.cjs [port]
   Then open http://127.0.0.1:<port>/ (the mock /me is already signed in).
   ===================================================================== */
'use strict';

const http = require('http');
const fs = require('fs');
const path = require('path');

const repo = path.resolve(__dirname, '..', '..', '..');
const webRoot = path.resolve(__dirname, '..');
const port = Number(process.argv[2] || 18080);

const ORG_ID = '11111111-1111-4111-8111-111111111111';
const USER_ID = '22222222-2222-4222-8222-222222222222';
const PROJECT_ID = '33333333-3333-4333-8333-333333333333';
const DOC_ID = '44444444-4444-4444-8444-444444444444';
const EVIDENCE_ID = '55555555-5555-4555-8555-555555555555';
const COMPARABLE_ID = '66666666-6666-4666-8666-666666666666';
const CALC_ID = '77777777-7777-4777-8777-777777777777';
const DRAFT_ID = '88888888-8888-4888-8888-888888888888';
const VALIDATION_ID = '99999999-9999-4999-8999-999999999999';
const REPORT_ID = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';
const JOB_ID = 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb';

const me = {
  user: { id: USER_ID, email: 'appraiser@example.test', display_name: 'Иванов Иван' },
  active_organization: { id: ORG_ID, name: 'ООО «Оценка»', slug: 'ocenka', status: 'active', plan_code: 'team', seats: 5 },
  memberships: [{ organization: { id: ORG_ID, name: 'ООО «Оценка»', status: 'active' }, roles: ['appraiser', 'reviewer', 'org_admin'] }],
  permissions: ['evidence.approve', 'comparable.approve', 'calculation.approve', 'audit.read', 'project.write', 'document.upload'],
  license: { status: 'assigned' }
};

const project = {
  id: PROJECT_ID,
  code: '03-1040',
  title: 'Оценка жилого дома',
  status: 'VALIDATING',
  stage: 'VALIDATING',
  revision: 3,
  assignee_id: USER_ID,
  created_at: '2026-11-01T09:00:00Z',
  updated_at: '2026-11-20T12:30:00Z'
};

const routes = {
  '/me': me,
  '/me/organizations': { items: [me.active_organization] },
  '/organizations': { items: [me.active_organization] },
  ['/organizations/' + ORG_ID + '/members']: {
    items: [
      { id: USER_ID, email: 'appraiser@example.test', display_name: 'Иванов Иван', roles: ['appraiser', 'reviewer'], status: 'active', license_status: 'assigned', created_at: '2026-11-01T09:00:00Z' },
      { id: 'cccccccc-cccc-4ccc-8ccc-cccccccccccd', email: 'reviewer@example.test', display_name: 'Петрова Мария', roles: ['reviewer'], status: 'invited', license_status: 'none', created_at: '2026-11-02T09:00:00Z' }
    ]
  },
  ['/organizations/' + ORG_ID + '/licenses']: { items: [{ id: 'cccccccc-cccc-4ccc-8ccc-cccccccccccc', user_id: USER_ID, status: 'assigned', assigned_at: '2026-11-01T09:00:00Z', revoked_at: null }] },
  ['/organizations/' + ORG_ID + '/subscription']: { tenant_id: ORG_ID, plan_code: 'team', status: 'active', period_start: '2026-11-01T00:00:00Z', period_end: '2026-12-01T00:00:00Z', seats: 5 },
  ['/organizations/' + ORG_ID + '/usage']: { quotas: [{ operation: 'calculations', limit: 100, used: 12, reserved: 1 }, { operation: 'documents', limit: 500, used: 31 }] },
  '/projects': { items: [project], next_cursor: null },
  ['/projects/' + PROJECT_ID]: project,
  ['/projects/' + PROJECT_ID + '/assets']: {
    items: [{ id: 'dddddddd-dddd-4ddd-8ddd-dddddddddddd', project_id: PROJECT_ID, kind: 'residential_house', address: 'Московская область, г. Химки, ул. Ленина, 10', region: 'Московская область', city: 'Химки', cadastral_no: '50:20:0010203:1245', area_m2: '214.60', floors: 2, year_built: 2005, walls: 'кирпич', condition: 'хорошее', attributes: { garage: true } }]
  },
  ['/projects/' + PROJECT_ID + '/assignment']: { project_id: PROJECT_ID, purpose: 'Определение рыночной стоимости для сделки', value_type: 'Рыночная', valuation_date: '2026-11-01', customer: 'ООО «Заказчик»', restrictions: 'Без ограничений', basis: 'Договор № 12', updated_at: '2026-11-02T10:00:00Z' },
  ['/projects/' + PROJECT_ID + '/documents']: {
    items: [
      { id: DOC_ID, project_id: PROJECT_ID, filename: 'Отчёт 2025.pdf', mime: 'application/pdf', size_bytes: 125000, sha256: 'abc123def456abc123def456abc123def456abc123def456abc123def456abcd', kind: 'report', status: 'available', version: 1, uploaded_at: '2026-11-03T10:00:00Z', verified_at: '2026-11-03T10:01:00Z' },
      { id: 'e1e1e1e1-e1e1-41e1-81e1-e1e1e1e1e1e1', project_id: PROJECT_ID, filename: 'Выписка ЕГРН.pdf', mime: 'application/pdf', size_bytes: 84000, sha256: 'fff', kind: 'extract', status: 'pending', uploaded_at: '2026-11-03T11:00:00Z' }
    ]
  },
  ['/projects/' + PROJECT_ID + '/evidence']: {
    items: [
      { id: EVIDENCE_ID, project_id: PROJECT_ID, field_key: 'object.area_m2', label: 'Площадь', value_type: 'number', value_num: '214.6', unit: 'м²', source_type: 'document', source_document_id: DOC_ID, source_page: 3, source_fragment: 'Общая площадь дома составляет 214,6 кв. м.', confidence: 0.92, review_status: 'proposed', created_at: '2026-11-03T10:05:00Z' },
      { id: 'eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee', project_id: PROJECT_ID, field_key: 'object.area_m2', label: 'Площадь (выписка)', value_type: 'number', value_num: '215', unit: 'м²', source_type: 'manual', source_fragment: 'Выписка ЕГРН, стр. 2', review_status: 'conflict', created_at: '2026-11-03T10:06:00Z' },
      { id: 'efefefef-efef-4fef-8fef-efefefefefef', project_id: PROJECT_ID, field_key: 'market.rent_rate', label: 'Ставка аренды', value_type: 'money', value_num: '800', currency: 'RUB', unit: '₽/м²/мес', source_type: 'market', review_status: 'approved', created_at: '2026-11-03T10:07:00Z' }
    ]
  },
  ['/projects/' + PROJECT_ID + '/comparables']: {
    items: [
      { id: COMPARABLE_ID, project_id: PROJECT_ID, status: 'proposed', rank: 1, score: 0.87, score_explanation: { distance: '1.2 км', area_delta: '-4%', price_per_m2: '118 000' }, observation_id: 'obs-1', source: 'cian', source_url: 'https://example.test/listing/1', observed_at: '2026-10-15T00:00:00Z', snapshot: { address: 'ул. Ленина, 12', price: '25200000', currency: 'RUB', area_m2: '210', price_per_m2: '120000', source_url: 'https://example.test/listing/1' }, created_at: '2026-11-05T10:00:00Z' },
      { id: 'ffffffff-ffff-4fff-8fff-ffffffffffff', project_id: PROJECT_ID, status: 'approved', rank: 2, score: 0.81, snapshot: { address: 'ул. Мира, 3', price: '24000000', currency: 'RUB', area_m2: '205' }, approved_at: '2026-11-06T10:00:00Z', selection_reason: 'Ближайший аналог по площади и локации', created_at: '2026-11-05T10:00:00Z' }
    ]
  },
  ['/projects/' + PROJECT_ID + '/calculations']: {
    items: [
      { id: CALC_ID, project_id: PROJECT_ID, revision: 3, method_code: 'comparative_v1', method_version: 2, input_hash: 'deadbeefdeadbeef', status: 'computed', result: { value: '25267216', currency: 'RUB', approaches: [{ name: 'comparative', value: '25267216', weight: 60, note: 'Три утверждённых аналога' }, { name: 'income', value: '13093461', weight: 40, note: 'Ставка аренды по рынку' }], steps: [{ formula: 'C = S × Σ((P/A)(1+Σadj) × w/Σw)', inputs: { area_m2: 214.6, rows: 3 }, result: 25267216, unit: '₽' }, { formula: 'Итог = Σ(Ck × wk)/Σw', inputs: { comparative: 60, income: 40 }, result: 25267216, unit: '₽' }], warnings: ['Вес доходного подхода ниже рекомендуемого диапазона'] }, created_at: '2026-11-10T10:00:00Z', approved_at: null },
      { id: 'cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd', project_id: PROJECT_ID, revision: 2, method_code: 'comparative_v1', method_version: 1, input_hash: 'cafebabe', status: 'superseded', result: { value: '24800000', currency: 'RUB' }, created_at: '2026-11-08T10:00:00Z', approved_at: null }
    ]
  },
  ['/projects/' + PROJECT_ID + '/drafts']: {
    items: [{ id: DRAFT_ID, project_id: PROJECT_ID, revision: 2, status: 'draft', generator: 'deterministic', model_version: null, sections: [{ code: '1', title: 'Задание на оценку', body: 'Объект оценки: жилой дом, площадь 214,6 м².', evidence_ids: [EVIDENCE_ID] }, { code: '2', title: 'Анализ рынка', body: 'Рынок жилой недвижимости Московской области.', evidence_ids: [] }, { code: '3', title: 'Расчёт стоимости', body: 'Итоговая стоимость определена сравнительным и доходным подходами.', evidence_ids: [] }], created_at: '2026-11-12T10:00:00Z' }]
  },
  ['/projects/' + PROJECT_ID + '/validations']: {
    items: [{ id: VALIDATION_ID, project_id: PROJECT_ID, revision: 2, status: 'warnings', findings: [{ code: 'V-001', severity: 'error', message: 'Не указан источник для ставки аренды', location: 'Раздел 5', evidence_ids: [] }, { code: 'W-004', severity: 'warning', message: 'Итог отклоняется от медианы более чем на 10%', location: 'Раздел 8' }, { code: 'I-002', severity: 'info', message: 'Шаблон отчёта обновлён' }], created_at: '2026-11-13T10:00:00Z' }]
  },
  ['/projects/' + PROJECT_ID + '/reviews']: {
    items: [{ id: 'abababab-abab-4bab-8bab-abababababab', revision: 1, subject_type: 'evidence', subject_id: EVIDENCE_ID, decision: 'approved', comment: 'Проверено по документу', reviewer_id: USER_ID, created_at: '2026-11-04T10:00:00Z' }]
  },
  ['/projects/' + PROJECT_ID + '/reports']: {
    items: [
      { id: REPORT_ID, project_id: PROJECT_ID, revision: 2, status: 'ready', stage: 'draft', template_version: 1, artifacts: [{ format: 'docx', sha256: 'abc', size_bytes: 125000, created_at: '2026-11-14T10:00:00Z' }, { format: 'pdf', sha256: 'def', size_bytes: 250000, created_at: '2026-11-14T10:00:00Z' }, { format: 'xlsx', sha256: 'ghi', size_bytes: 42000, created_at: '2026-11-14T10:00:00Z' }], created_at: '2026-11-14T10:00:00Z' }
    ]
  },
  '/jobs': { items: [{ id: JOB_ID, project_id: PROJECT_ID, type: 'comparables_search', status: 'succeeded', progress: 100, input_revision: 3, result_ref: 'job/1', error_code: null, error_detail: null, attempts: 1, created_at: '2026-11-15T10:00:00Z', updated_at: '2026-11-15T10:01:00Z' }], next_cursor: null },
  ['/jobs/' + JOB_ID]: { id: JOB_ID, project_id: PROJECT_ID, type: 'comparables_search', status: 'succeeded', progress: 100, attempts: 1, created_at: '2026-11-15T10:00:00Z', updated_at: '2026-11-15T10:01:00Z' },
  '/knowledge/methods': { items: [{ code: 'comparative_v1', name: 'Сравнительный подход', approach: 'comparative', version: 2, status: 'active' }] },
  '/audit': { items: [{ id: 'audit-1', actor_id: USER_ID, project_id: PROJECT_ID, action: 'project.updated', target_type: 'project', target_id: PROJECT_ID, result: 'success', correlation_id: 'trace-1', created_at: '2026-11-16T10:00:00Z' }], next_cursor: null },
  '/notifications': { items: [{ id: 'n-1', type: 'job.succeeded', title: 'Расчёт завершён', body: 'Расчёт по проекту «Оценка жилого дома» готов к проверке.', project_id: PROJECT_ID, job_id: JOB_ID, read_at: null, created_at: '2026-11-16T10:00:00Z' }] }
};

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.jsx': 'text/babel; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
  '.ico': 'image/x-icon'
};

function sendJson(res, status, payload) {
  const body = JSON.stringify(payload);
  res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', 'Cache-Control': 'no-store' });
  res.end(body);
}

function serveFile(res, filePath) {
  fs.readFile(filePath, (error, data) => {
    if (error) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end('not found');
      return;
    }
    const type = MIME[path.extname(filePath).toLowerCase()] || 'application/octet-stream';
    res.writeHead(200, { 'Content-Type': type, 'Cache-Control': 'no-store' });
    res.end(data);
  });
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, 'http://127.0.0.1');
  const pathname = decodeURIComponent(url.pathname);

  if (pathname.startsWith('/api/v1/')) {
    const apiPath = pathname.slice('/api/v1'.length);
    if (req.method !== 'GET') {
      if (apiPath === '/auth/logout') {
        res.writeHead(204);
        res.end();
        return;
      }
      if (apiPath === '/projects') return sendJson(res, 201, project);
      if (/\/extract$/.test(apiPath)) return sendJson(res, 202, { job_id: JOB_ID, status: 'queued' });
      if (/\/comparables\/search$/.test(apiPath)) return sendJson(res, 202, { job_id: JOB_ID, status: 'queued' });
      return sendJson(res, 202, { job_id: JOB_ID, status: 'queued' });
    }
    if (Object.prototype.hasOwnProperty.call(routes, apiPath)) return sendJson(res, 200, routes[apiPath]);
    return sendJson(res, 404, { title: 'Не найдено', status: 404, code: 'not_found', detail: 'Mock API: ' + apiPath });
  }

  if (pathname === '/' || pathname === '/index.html') {
    return serveFile(res, path.join(webRoot, 'index.html'));
  }
  const clean = pathname.replace(/^\/+/, '');
  const candidates = [];
  if (clean.startsWith('ui_kits/')) candidates.push(path.join(repo, clean));
  else if (clean.startsWith('assets/')) candidates.push(path.join(repo, clean));
  else if (clean === 'styles.css') candidates.push(path.join(repo, 'styles.css'));
  else candidates.push(path.join(webRoot, clean));

  const target = candidates[0];
  const allowed = target.startsWith(webRoot) || target.startsWith(repo);
  if (!allowed || target.indexOf('..') !== -1) {
    res.writeHead(403);
    res.end('forbidden');
    return;
  }
  serveFile(res, target);
});

server.listen(port, '127.0.0.1', () => {
  console.log('mock static+API server: http://127.0.0.1:' + port + '/');
});
