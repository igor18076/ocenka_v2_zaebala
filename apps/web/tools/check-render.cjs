/* =====================================================================
   Ocenka Platform — stub-DOM render smoke test (NOT a browser test).
   Loads the real app scripts with a mocked fetch (contract-shaped data)
   and renders the login screen, the project list and every project tab
   through ReactDOM.createRoot. Catches runtime/wiring errors that syntax
   checking cannot: undefined components, bad hook order, malformed props.

   Usage: node apps/web/tools/check-render.cjs
   ===================================================================== */
'use strict';

const fs = require('fs');
const path = require('path');
const vm = require('vm');

const root = path.resolve(__dirname, '..');
const repo = path.resolve(root, '..', '..');
const Babel = require(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/babel.min.js'));

/* ----------------------------- DOM stub ----------------------------- */

const SVG_NS = 'http://www.w3.org/2000/svg';
const XHTML_NS = 'http://www.w3.org/1999/xhtml';

class StubNode {
  constructor(nodeType, nodeName, ownerDocument) {
    this.nodeType = nodeType;
    this.nodeName = nodeName;
    this.tagName = nodeType === 1 ? nodeName : undefined;
    this.ownerDocument = ownerDocument || null;
    this.parentNode = null;
    this.childNodes = [];
    this.style = makeStyle();
    this.attributes = {};
    this._listeners = {};
    this.namespaceURI = XHTML_NS;
    this._text = '';
    this.scrollTop = 0;
    this.scrollHeight = 0;
    this.value = '';
    this.checked = false;
    this.selected = false;
    this.disabled = false;
    this.multiple = false;
    this.href = '';
    this.dataset = {};
    /* Makes React's isEventSupported('input') check pass in the stub DOM. */
    this.oninput = null;
    this.onchange = null;
  }

  get nodeValue() { return this.nodeType === 3 ? this._text : null; }
  set nodeValue(value) { if (this.nodeType === 3) this._text = value == null ? '' : String(value); }
  get data() { return this._text; }
  set data(value) { this._text = value == null ? '' : String(value); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const siblings = this.parentNode.childNodes;
    return siblings[siblings.indexOf(this) + 1] || null;
  }
  get previousSibling() {
    if (!this.parentNode) return null;
    const siblings = this.parentNode.childNodes;
    return siblings[siblings.indexOf(this) - 1] || null;
  }
  get textContent() {
    if (this.nodeType === 3) return this._text;
    return this.childNodes.map((child) => child.textContent).join('');
  }
  set textContent(value) {
    this.childNodes.forEach((child) => { child.parentNode = null; });
    this.childNodes = [];
    if (value !== '' && value != null) this.appendChild(this.ownerDocument.createTextNode(String(value)));
  }
  get children() { return this.childNodes.filter((child) => child.nodeType === 1); }
  get options() { return this.childNodes.filter((child) => child.nodeType === 1 && child.nodeName === 'OPTION'); }
  get childElementCount() { return this.children.length; }

  appendChild(child) {
    if (child.parentNode) child.parentNode.removeChild(child);
    child.parentNode = this;
    this.childNodes.push(child);
    return child;
  }
  insertBefore(child, reference) {
    if (!reference) return this.appendChild(child);
    if (child.parentNode) child.parentNode.removeChild(child);
    const index = this.childNodes.indexOf(reference);
    child.parentNode = this;
    this.childNodes.splice(index === -1 ? this.childNodes.length : index, 0, child);
    return child;
  }
  removeChild(child) {
    const index = this.childNodes.indexOf(child);
    if (index !== -1) this.childNodes.splice(index, 1);
    child.parentNode = null;
    return child;
  }
  replaceChild(newChild, oldChild) {
    this.insertBefore(newChild, oldChild);
    this.removeChild(oldChild);
    return oldChild;
  }
  replaceChildren() {
    const next = Array.prototype.slice.call(arguments);
    this.childNodes.slice().forEach((child) => this.removeChild(child));
    next.forEach((child) => this.appendChild(child));
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  contains(node) {
    let current = node;
    while (current) {
      if (current === this) return true;
      current = current.parentNode;
    }
    return false;
  }
  setAttribute(name, value) {
    this.attributes[name] = String(value);
    if (name === 'id') this.id = String(value);
    if (name === 'class') this.className = String(value);
    /* Attribute reflection, like in a browser (needed by React's input/select logic). */
    const valueReflected = { value: 'value', href: 'href', src: 'src', alt: 'alt', title: 'title', type: 'type', name: 'name', placeholder: 'placeholder' }[name];
    if (valueReflected) this[valueReflected] = String(value);
    const booleanReflected = { disabled: 'disabled', readonly: 'readOnly', required: 'required', multiple: 'multiple', hidden: 'hidden', selected: 'selected', checked: 'checked' }[name];
    if (booleanReflected) this[booleanReflected] = true;
  }
  getAttribute(name) {
    return Object.prototype.hasOwnProperty.call(this.attributes, name) ? this.attributes[name] : null;
  }
  hasAttribute(name) { return Object.prototype.hasOwnProperty.call(this.attributes, name); }
  removeAttribute(name) {
    delete this.attributes[name];
    const reflected = { disabled: 'disabled', readonly: 'readOnly', required: 'required', multiple: 'multiple', hidden: 'hidden', selected: 'selected', checked: 'checked' }[name];
    if (reflected) this[reflected] = false;
  }
  addEventListener(type, fn) { (this._listeners[type] = this._listeners[type] || []).push(fn); }
  removeEventListener(type, fn) {
    if (!this._listeners[type]) return;
    this._listeners[type] = this._listeners[type].filter((listener) => listener !== fn);
  }
  dispatchEvent() { return true; }
  focus() { this.ownerDocument.activeElement = this; }
  blur() { if (this.ownerDocument.activeElement === this) this.ownerDocument.activeElement = null; }
  click() {}
  matches() { return false; }
  closest() { return null; }
  querySelector() { return null; }
  querySelectorAll() { return []; }
  getBoundingClientRect() { return { top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0 }; }
  scrollIntoView() {}
}

function makeStyle() {
  const style = {};
  style.setProperty = function (name, value) { style[name] = value; };
  style.removeProperty = function (name) { delete style[name]; };
  style.cssText = '';
  return style;
}

function createDocument() {
  const doc = new StubNode(9, '#document', null);
  doc.ownerDocument = doc;
  doc.documentElement = doc.appendChild(new StubNode(1, 'HTML', doc));
  doc.head = doc.documentElement.appendChild(new StubNode(1, 'HEAD', doc));
  doc.body = doc.documentElement.appendChild(new StubNode(1, 'BODY', doc));
  doc.activeElement = doc.body;
  doc.createElement = function (tag) {
    const element = new StubNode(1, String(tag).toUpperCase(), doc);
    element.localName = String(tag).toLowerCase();
    if (element.localName === 'input') element.type = 'text';
    if (element.localName === 'button') element.type = 'submit';
    return element;
  };
  doc.createElementNS = function (ns, tag) {
    const element = doc.createElement(tag);
    element.namespaceURI = ns;
    return element;
  };
  doc.createTextNode = function (text) {
    const node = new StubNode(3, '#text', doc);
    node._text = String(text);
    node.nodeValue = String(text);
    return node;
  };
  doc.createComment = function (text) { return doc.createTextNode(String(text)); };
  doc.getElementById = function (id) {
    const stack = [doc.body, doc.documentElement];
    while (stack.length) {
      const node = stack.pop();
      if (node.getAttribute && node.getAttribute('id') === id) return node;
      stack.push.apply(stack, node.childNodes);
    }
    return null;
  };
  doc.querySelector = function (selector) {
    if (selector && selector.charAt(0) === '#') return doc.getElementById(selector.slice(1));
    return null;
  };
  doc.querySelectorAll = function () { return []; };
  return doc;
}

const documentStub = createDocument();
const listeners = {};
const windowStub = {
  document: documentStub,
  navigator: { userAgent: 'node-stub', clipboard: { writeText: () => Promise.resolve() } },
  location: { hash: '#/projects', href: 'http://localhost:8080/', assign() {}, replace() {}, reload() {} },
  history: { replaceState() {} },
  localStorage: {
    _data: {},
    getItem(key) { return Object.prototype.hasOwnProperty.call(this._data, key) ? this._data[key] : null; },
    setItem(key, value) { this._data[key] = String(value); },
    removeItem(key) { delete this._data[key]; },
    key(index) { return Object.keys(this._data)[index] || null; },
    get length() { return Object.keys(this._data).length; }
  },
  innerWidth: 1440,
  innerHeight: 900,
  matchMedia: () => ({ matches: false, addListener() {}, removeListener() {} }),
  getComputedStyle: () => makeStyle(),
  requestAnimationFrame: (fn) => setTimeout(fn, 0),
  cancelAnimationFrame: (id) => clearTimeout(id),
  addEventListener(type, fn) { (listeners[type] = listeners[type] || []).push(fn); },
  removeEventListener(type, fn) { if (listeners[type]) listeners[type] = listeners[type].filter((f) => f !== fn); },
  dispatchEvent() { return true; },
  scrollTo() {},
  setTimeout,
  clearTimeout,
  setInterval,
  clearInterval,
  URL,
  URLSearchParams,
  AbortController,
  CustomEvent: function CustomEvent(type, init) { return { type, detail: init && init.detail }; },
  Event: function Event(type) { return { type }; },
  MessageChannel: global.MessageChannel,
  performance: global.performance
};
/* DOM constructor globals referenced by react-dom feature checks. */
windowStub.HTMLIFrameElement = function HTMLIFrameElement() {};
windowStub.HTMLInputElement = function HTMLInputElement() {};
windowStub.HTMLTextAreaElement = function HTMLTextAreaElement() {};
windowStub.HTMLSelectElement = function HTMLSelectElement() {};
windowStub.Element = StubNode;
windowStub.Node = StubNode;
windowStub.window = windowStub;
windowStub.self = windowStub;
windowStub.globalThis = windowStub;
windowStub.document.defaultView = windowStub;
vm.createContext(windowStub);

/* --------------------------- app loading ---------------------------- */

function run(file, transform) {
  const full = path.isAbsolute(file) ? file : path.join(root, file);
  const source = fs.readFileSync(full, 'utf8');
  const code = transform ? Babel.transform(source, { presets: ['react'], filename: file, sourceType: 'script' }).code : source;
  vm.runInContext(code, windowStub, { filename: file });
}

run(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/react.development.js'));
run(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/react-dom.development.js'));
run(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/lucide.min.js'));
windowStub.React = windowStub.window.React;
windowStub.ReactDOM = windowStub.window.ReactDOM;

run('js/util.js');
run('js/api.js');
run('js/state.js');

for (const file of [
  'js/components/primitives.jsx',
  'js/components/forms.jsx',
  'js/components/jobs.jsx',
  'js/components/layout.jsx',
  'js/components/card-utils.js',
  'js/components/object-card.jsx',
  'js/components/workspace-status.jsx',
  'js/screens/LoginScreen.jsx',
  'js/screens/ProjectsScreen.jsx',
  'js/screens/ProjectScreen.jsx',
  'js/screens/ProjectOverview.jsx',
  'js/screens/ProjectDocuments.jsx',
  'js/screens/ProjectEvidence.jsx',
  'js/screens/ProjectComparables.jsx',
  'js/screens/compare-utils.js',
  'js/screens/ProjectCompare.jsx',
  'js/screens/search-utils.js',
  'js/screens/ProjectSearch.jsx',
  'js/screens/methods-common.js',
  'js/screens/ProjectMethods.jsx',
  'js/screens/ProjectCalculation.jsx',
  'js/screens/ProjectDraft.jsx',
  'js/screens/ProjectValidation.jsx',
  'js/screens/ProjectReports.jsx',
  'js/screens/ProjectJobs.jsx',
  'js/screens/ProjectObject.jsx',
  'js/screens/ProjectReport.jsx',
  'js/screens/ProjectHistory.jsx',
  'js/screens/AdminScreen.jsx',
  'js/screens/AuditScreen.jsx'
]) {
  run(file, !file.endsWith('.js'));
}

/* ---------------------------- fixtures ------------------------------ */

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
  memberships: [{ organization: { id: ORG_ID, name: 'ООО «Оценка»', status: 'active' }, roles: ['appraiser', 'org_admin'] }],
  permissions: ['evidence.approve', 'comparable.approve', 'calculation.approve', 'audit.read', 'project.write'],
  license: { status: 'assigned' }
};

const project = {
  id: PROJECT_ID,
  code: '03-1040',
  title: 'Оценка жилого дома',
  status: 'CALCULATION_REVIEW',
  stage: 'CALCULATION_REVIEW',
  revision: 3,
  assignee_id: USER_ID,
  created_at: '2026-11-01T09:00:00Z',
  updated_at: '2026-11-20T12:30:00Z'
};

const fixtures = {
  '/me': me,
  '/me/organizations': { items: [me.active_organization] },
  '/organizations': { items: [me.active_organization] },
  [`/organizations/${ORG_ID}/members`]: {
    items: [{ id: USER_ID, email: 'appraiser@example.test', display_name: 'Иванов Иван', roles: ['appraiser'], status: 'active', license_status: 'assigned', created_at: '2026-11-01T09:00:00Z' }]
  },
  [`/organizations/${ORG_ID}/licenses`]: { items: [{ id: 'cccccccc-cccc-4ccc-8ccc-cccccccccccc', user_id: USER_ID, status: 'assigned', assigned_at: '2026-11-01T09:00:00Z', revoked_at: null }] },
  [`/organizations/${ORG_ID}/subscription`]: { tenant_id: ORG_ID, plan_code: 'team', status: 'active', period_start: '2026-11-01T00:00:00Z', period_end: '2026-12-01T00:00:00Z', seats: 5 },
  [`/organizations/${ORG_ID}/usage`]: { quotas: [{ operation: 'calculations', limit: 100, used: 12, reserved: 1 }, { operation: 'documents', limit: 0, used: 3 }] },
  '/projects': { items: [project], next_cursor: null },
  [`/projects/${PROJECT_ID}`]: project,
  [`/projects/${PROJECT_ID}/assets`]: {
    items: [{ id: 'dddddddd-dddd-4ddd-8ddd-dddddddddddd', project_id: PROJECT_ID, kind: 'residential_house', address: 'ул. Ленина, 10', region: 'Московская область', city: 'Химки', cadastral_no: '50:20:0010203:1245', area_m2: '214.60', floors: 2, year_built: 2005, walls: 'кирпич', condition: 'хорошее', attributes: { garage: true } }]
  },
  [`/projects/${PROJECT_ID}/assignment`]: { project_id: PROJECT_ID, purpose: 'Для сделки', value_type: 'Рыночная', valuation_date: '2026-11-01', customer: 'ООО «Заказчик»', restrictions: 'Без ограничений', updated_at: '2026-11-02T10:00:00Z' },
  [`/projects/${PROJECT_ID}/documents`]: {
    items: [{ id: DOC_ID, project_id: PROJECT_ID, filename: 'Отчёт 2025.pdf', mime: 'application/pdf', size_bytes: 125000, sha256: 'abc123def456abc123def456abc123def456abc123def456abc123def456abcd', kind: 'report', status: 'available', version: 1, uploaded_at: '2026-11-03T10:00:00Z', verified_at: '2026-11-03T10:01:00Z' }]
  },
  [`/projects/${PROJECT_ID}/documents/${DOC_ID}`]: { id: DOC_ID, project_id: PROJECT_ID, filename: 'Отчёт 2025.pdf', status: 'available', sha256: 'abc' },
  [`/projects/${PROJECT_ID}/evidence`]: {
    items: [
      { id: EVIDENCE_ID, project_id: PROJECT_ID, field_key: 'object.area_m2', label: 'Площадь', value_type: 'number', value_num: '214.6', unit: 'м²', source_type: 'document', source_document_id: DOC_ID, source_page: 3, source_fragment: 'Общая площадь дома составляет 214,6 кв. м.', confidence: 0.92, review_status: 'proposed' },
      { id: 'eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee', project_id: PROJECT_ID, field_key: 'object.area_m2', label: 'Площадь (выписка)', value_type: 'number', value_num: '215', unit: 'м²', source_type: 'manual', source_fragment: 'Выписка ЕГРН', review_status: 'conflict' }
    ]
  },
  [`/projects/${PROJECT_ID}/comparables`]: {
    items: [
      { id: COMPARABLE_ID, project_id: PROJECT_ID, status: 'proposed', rank: 1, score: 0.87, score_explanation: { distance: '1.2 км', area_delta: '-4%', price_per_m2: '118 000' }, observation_id: 'obs-1', source: 'cian', source_url: 'https://example.test/listing/1', observed_at: '2026-10-15T00:00:00Z', snapshot: { address: 'ул. Ленина, 12', price: '25200000', currency: 'RUB', area_m2: '210', price_per_m2: '120000', source_url: 'https://example.test/listing/1' }, created_at: '2026-11-05T10:00:00Z' },
      { id: 'ffffffff-ffff-4fff-8fff-ffffffffffff', project_id: PROJECT_ID, status: 'approved', rank: 2, score: 0.81, snapshot: { address: 'ул. Мира, 3', price: '24000000', area_m2: '205' }, approved_at: '2026-11-06T10:00:00Z', selection_reason: 'Ближайший аналог', created_at: '2026-11-05T10:00:00Z' }
    ]
  },
  [`/projects/${PROJECT_ID}/calculations`]: {
    items: [{ id: CALC_ID, project_id: PROJECT_ID, revision: 3, method_code: 'comparative_v1', method_version: 2, input_hash: 'deadbeefdeadbeef', status: 'computed', result: { value: '25267216', currency: 'RUB', approaches: [{ name: 'comparative', value: '25267216', weight: 60 }, { name: 'income', value: '13093461', weight: 40 }], steps: [{ formula: 'C = S × Σ(P/A × w)', inputs: { area: 214.6, price: 25200000 }, result: 25267216, unit: '₽' }, { formula: 'Итог', inputs: null, result: 25267216 }], warnings: ['Вес доходного подхода ниже рекомендуемого'] }, created_at: '2026-11-10T10:00:00Z', approved_at: null }]
  },
  [`/projects/${PROJECT_ID}/drafts`]: {
    items: [{ id: DRAFT_ID, project_id: PROJECT_ID, revision: 2, status: 'draft', generator: 'deterministic', model_version: null, sections: [{ code: '1', title: 'Задание на оценку', body: 'Текст раздела', evidence_ids: [EVIDENCE_ID] }, { code: '2', title: 'Анализ рынка', body: 'Текст', evidence_ids: [] }], created_at: '2026-11-12T10:00:00Z' }]
  },
  [`/projects/${PROJECT_ID}/validations`]: {
    items: [{ id: VALIDATION_ID, project_id: PROJECT_ID, revision: 2, status: 'warnings', findings: [{ code: 'V-001', severity: 'error', message: 'Не указан источник для ставки аренды', location: 'Раздел 5', evidence_ids: [] }, { code: 'W-004', severity: 'warning', message: 'Итог отклоняется от медианы более чем на 10%', location: 'Раздел 8' }, { code: 'I-002', severity: 'info', message: 'Шаблон отчёта обновлён' }], created_at: '2026-11-13T10:00:00Z' }]
  },
  [`/projects/${PROJECT_ID}/reviews`]: {
    items: [{ id: 'abababab-abab-4bab-8bab-abababababab', revision: 1, subject_type: 'evidence', subject_id: EVIDENCE_ID, decision: 'approved', comment: 'Проверено', reviewer_id: USER_ID, created_at: '2026-11-04T10:00:00Z' }]
  },
  [`/projects/${PROJECT_ID}/reports`]: {
    items: [{ id: REPORT_ID, project_id: PROJECT_ID, revision: 2, status: 'ready', stage: 'draft', template_version: 1, artifacts: [{ format: 'docx', sha256: 'abc', size_bytes: 125000, created_at: '2026-11-14T10:00:00Z' }, { format: 'pdf', sha256: 'def', size_bytes: 250000, created_at: '2026-11-14T10:00:00Z' }], created_at: '2026-11-14T10:00:00Z' }]
  },
  '/jobs': {
    items: [{ id: JOB_ID, project_id: PROJECT_ID, type: 'comparables_search', status: 'succeeded', progress: 100, input_revision: 3, result_ref: 'job/1', error_code: null, error_detail: null, attempts: 1, created_at: '2026-11-15T10:00:00Z', updated_at: '2026-11-15T10:01:00Z' }]
  },
  '/knowledge/methods': { items: [{ code: 'comparative_v1', name: 'Сравнительный подход', approach: 'comparative', version: 2, status: 'active' }] },
  '/audit': { items: [{ id: 'audit-1', actor_id: USER_ID, project_id: PROJECT_ID, action: 'project.updated', target_type: 'project', target_id: PROJECT_ID, result: 'success', correlation_id: 'trace-1', created_at: '2026-11-16T10:00:00Z' }], next_cursor: null },
  '/notifications': { items: [{ id: 'n-1', type: 'job.succeeded', title: 'Расчёт завершён', body: 'Расчёт по проекту готов', project_id: PROJECT_ID, job_id: JOB_ID, read_at: null, created_at: '2026-11-16T10:00:00Z' }] }
};

const calls = [];
const overrides = {};
function mockFetch(input, init) {
  const url = typeof input === 'string' ? input : String(input && input.url);
  const method = (init && init.method) || 'GET';
  const pathOnly = url.replace(/^https?:\/\/[^/]+/, '').split('?')[0];
  const apiPath = pathOnly.replace(/^\/api\/v1/, '');
  calls.push(method + ' ' + apiPath);
  const respond = (status, payload) => Promise.resolve({
    ok: status >= 200 && status < 300,
    status,
    headers: { get: (name) => (name.toLowerCase() === 'content-type' ? 'application/json' : null) },
    text: () => Promise.resolve(JSON.stringify(payload))
  });
  if (method !== 'GET') {
    if (apiPath === '/projects') return respond(201, project);
    if (/\/extract$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/comparables\/search$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/calculations$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/validations$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/drafts$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/reports$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/reviews\/finalize$/.test(apiPath)) return respond(202, { job_id: JOB_ID, status: 'queued' });
    if (/\/evidence\/[^/]+$/.test(apiPath)) {
      return respond(200, Object.assign({}, fixtures['/projects/' + PROJECT_ID + '/evidence'].items[0], { review_status: 'approved', id: EVIDENCE_ID }));
    }
    if (/\/comparables\/[^/]+$/.test(apiPath)) return respond(200, Object.assign({}, fixtures['/projects/' + PROJECT_ID + '/comparables'].items[0], { status: 'approved' }));
    return respond(200, {});
  }
  if (overrides[apiPath]) return respond(overrides[apiPath].status, overrides[apiPath].body);
  const body = fixtures[apiPath];
  if (body === undefined) {
    return Promise.resolve({
      ok: false,
      status: 404,
      headers: { get: () => 'application/problem+json' },
      text: () => Promise.resolve(JSON.stringify({ title: 'Не найдено', status: 404, code: 'not_found' }))
    });
  }
  return Promise.resolve({
    ok: true,
    status: 200,
    headers: { get: (name) => (name.toLowerCase() === 'content-type' ? 'application/json' : null) },
    text: () => Promise.resolve(JSON.stringify(body))
  });
}
windowStub.fetch = mockFetch;
windowStub.XMLHttpRequest = function XMLHttpRequest() {
  this.upload = {};
  this.open = () => {};
  this.setRequestHeader = () => {};
  this.send = () => {};
  this.abort = () => {};
  this.addEventListener = () => {};
  this.removeEventListener = () => {};
};

/* The mount container that apps/web/index.html provides. */
const appHost = documentStub.createElement('div');
appHost.setAttribute('id', 'app');
documentStub.body.appendChild(appHost);

/* app.jsx mounts itself into #app, so it must load after the mock fetch. */
windowStub.location.hash = '#/projects/' + PROJECT_ID + '/overview';
run('js/app.jsx', true);

/* ----------------------------- render ------------------------------- */

const React = windowStub.React;
const ReactDOM = windowStub.ReactDOM;
const h = React.createElement;

function container() {
  const element = documentStub.createElement('div');
  documentStub.body.appendChild(element);
  return element;
}

async function flush(ms) {
  await new Promise((resolve) => setTimeout(resolve, ms == null ? 40 : ms));
}

let failures = 0;
function check(label, fn) {
  try {
    fn();
    console.log('OK   ' + label);
  } catch (error) {
    failures += 1;
    console.error('FAIL ' + label + ': ' + error.message);
    if (error.stack) console.error(String(error.stack).split('\n').slice(0, 6).join('\n'));
  }
}

async function renderInto(element, label, expect) {
  const host = container();
  const root = ReactDOM.createRoot(host);
  try {
    root.render(element);
    await flush(80);
    if (host.textContent.indexOf('Ошибка интерфейса') !== -1) {
      throw new Error('render boundary caught an error: ' + host.textContent.slice(0, 200));
    }
    const missed = (expect || []).filter((needle) => host.textContent.indexOf(needle) === -1);
    if (missed.length) {
      throw new Error('missing rendered content: ' + missed.join(' | ') + ' (got: ' + host.textContent.slice(0, 240) + ')');
    }
    console.log('OK   render ' + label + ' (' + host.textContent.length + ' chars text, ' + host.children.length + ' nodes)');
  } catch (error) {
    failures += 1;
    console.error('FAIL render ' + label + ': ' + error.message);
    if (error.stack) console.error(String(error.stack).split('\n').slice(0, 8).join('\n'));
  } finally {
    try { root.unmount(); } catch (error) { /* ignore unmount errors in stub */ }
    host.remove();
  }
}

(async function main() {
  // Login screen (anonymous + bootstrap error).
  await renderInto(
    h(windowStub.LoginScreen, { state: { session: 'anonymous', authNotice: '', sessionError: null }, onRetry: () => {} }),
    'LoginScreen anonymous'
  );
  await renderInto(
    h(windowStub.LoginScreen, {
      state: {
        session: 'error',
        sessionError: { message: 'Сервис недоступен', code: 'network_error', status: 0, traceId: 'trace-xyz' }
      },
      onRetry: () => {}
    }),
    'LoginScreen session error'
  );

  // Authenticate the store against the mocked API.
  windowStub.AppStore.init();
  await flush(80);
  if (windowStub.AppStore.get().session !== 'authenticated') {
    failures += 1;
    console.error('FAIL session bootstrap: ' + JSON.stringify(windowStub.AppStore.get().sessionError));
  } else {
    console.log('OK   session bootstrap (me loaded, permissions: ' + (me.permissions || []).length + ')');
  }

  const navigate = () => {};

  await renderInto(
    h(windowStub.Layout.AppShell, { route: { path: '/projects', parts: ['projects'], query: {} }, navigate, onNewProject: () => {}, onLogout: () => {} },
      h(windowStub.ProjectsScreen, { route: { parts: ['projects'], query: {} }, navigate })),
    'AppShell + ProjectsScreen',
    ['Проекты оценки', 'Оценка жилого дома', '03-1040', 'Проверка расчёта', 'Показаны все проекты: 1.']
  );

  const expectations = {
    overview: ['Карточка проекта', 'Задание на оценку', 'Объект оценки', 'ул. Ленина, 10', 'Сохранено', 'r3'],
    documents: ['Документы проекта', 'Отчёт 2025.pdf', 'application/pdf', 'Доступен', 'Извлечь'],
    evidence: ['Факты проекта', 'Площадь', '214,6', 'Конфликты фактов', 'Выписка ЕГРН', 'Общая площадь дома'],
    comparables: ['Кандидаты и утверждённые аналоги', '120\u00A0000', 'Ближайший аналог', 'Снимок зафиксирован', 'Оценка близости'],
    calculation: ['Результат расчёта', '25\u00A0267\u00A0216', 'Шаги расчёта', 'Сравнительный', 'Предупреждения расчёта', 'История расчётов'],
    draft: ['Редактор разделов', 'Задание на оценку', 'Ссылки на утверждённые факты', 'Причина правки', 'Детерминированная'],
    validation: ['Протокол проверки', 'Не указан источник', 'предупреждения', 'Финализация заблокирована', 'Журнал экспертных решений'],
    reports: ['История версий отчёта', 'DOCX', 'PDF', '122,1', 'Черновой'],
    jobs: ['Фоновые задания проекта', 'comparables_search', 'Завершено', '100%']
  };

  for (const tab of Object.keys(expectations)) {
    const route = { parts: ['projects', PROJECT_ID, tab], path: '/projects', query: {}, raw: 'projects/' + PROJECT_ID + '/' + tab };
    await renderInto(
      h(windowStub.Layout.AppShell, { route, navigate, onNewProject: () => {}, onLogout: () => {} },
        h(windowStub.ProjectScreen, { route, navigate })),
      'ProjectScreen tab=' + tab,
      expectations[tab]
    );
  }

  await renderInto(
    h(windowStub.Layout.AppShell, { route: { path: '/admin', parts: ['admin'], query: {} }, navigate, onNewProject: () => {}, onLogout: () => {} },
      h(windowStub.AdminScreen, { route: { parts: ['admin'], query: {} }, navigate })),
    'AdminScreen',
    ['Сотрудники', 'Иванов Иван', 'Лицензии', 'Подписка', 'Потребление']
  );

  await renderInto(
    h(windowStub.Layout.AppShell, { route: { path: '/audit', parts: ['audit'], query: {} }, navigate, onNewProject: () => {}, onLogout: () => {} },
      h(windowStub.AuditScreen, { route: { parts: ['audit'], query: {} }, navigate })),
    'AuditScreen',
    ['Журнал действий', 'project.updated', 'Расчёт завершён', 'Новое']
  );

  // Full app shell through the real router (already mounted into #app by app.jsx).
  await flush(120);
  const appText = appHost.textContent;
  if (!appText || appText.length < 50) {
    failures += 1;
    console.error('FAIL App mount: #app is empty (' + appText.length + ' chars)');
  } else if (appText.indexOf('Ошибка интерфейса') !== -1 || appText.indexOf('не удалось запустить') !== -1) {
    failures += 1;
    console.error('FAIL App mount: error state rendered: ' + appText.slice(0, 300));
  } else {
    console.log('OK   App mount через router (' + appText.length + ' chars, "Проект"=' + (appText.indexOf('Оценка жилого дома') !== -1) + ')');
  }

  /* Empty state: no projects returned by the server. */
  overrides['/projects'] = { status: 200, body: { items: [], next_cursor: null } };
  await renderInto(
    h(windowStub.Layout.AppShell, { route: { path: '/projects', parts: ['projects'], query: {} }, navigate, onNewProject: () => {}, onLogout: () => {} },
      h(windowStub.ProjectsScreen, { route: { parts: ['projects'], query: {} }, navigate })),
    'ProjectsScreen empty state',
    ['Проектов пока нет', 'Создать проект', 'Создайте первый проект оценки']
  );
  delete overrides['/projects'];

  /* Error state: project is not available (404). */
  overrides['/projects/' + PROJECT_ID] = { status: 404, body: { title: 'Не найдено', status: 404, code: 'not_found', trace_id: 'trace-404' } };
  await renderInto(
    h(windowStub.ProjectScreen, { route: { parts: ['projects', PROJECT_ID], query: {} }, navigate }),
    'ProjectScreen 404 state',
    ['Проект недоступен', 'Проект не найден или принадлежит другой организации', 'trace-404']
  );
  delete overrides['/projects/' + PROJECT_ID];

  // Unknown route must not crash.
  await renderInto(
    h(windowStub.ProjectScreen, { route: { parts: ['projects', 'not-a-uuid'], query: {} }, navigate }),
    'ProjectScreen invalid id'
  );

  /* ---------------------- interaction checks ---------------------- */

  function allNodes(start) {
    const out = [];
    const stack = [start];
    while (stack.length) {
      const node = stack.pop();
      out.push(node);
      for (const child of node.childNodes || []) stack.push(child);
    }
    return out;
  }

  function fire(node, type, extra) {
    const event = Object.assign(
      {
        type,
        target: node,
        currentTarget: null,
        bubbles: true,
        cancelable: true,
        defaultPrevented: false,
        timeStamp: Date.now(),
        button: 0,
        buttons: 0,
        detail: 1,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() { this._stopped = true; },
        isPropagationStopped() { return !!this._stopped; },
        persist() {}
      },
      extra || {}
    );
    let current = node;
    while (current) {
      const listeners = ((current._listeners && current._listeners[type]) || []).slice();
      for (const listener of listeners) {
        event.currentTarget = current;
        listener(event);
      }
      if (event._stopped) break;
      current = current.parentNode;
    }
    return event;
  }

  function buttonsIn(scope, label) {
    return allNodes(scope).filter(
      (node) => node.nodeType === 1 && node.nodeName === 'BUTTON' && (label == null || node.textContent.trim().indexOf(label) !== -1)
    );
  }

  function dialog() {
    return allNodes(documentStub.body).find((node) => node.nodeType === 1 && node.getAttribute && node.getAttribute('role') === 'dialog') || null;
  }

  function clickButton(label, scope) {
    const found = buttonsIn(scope || documentStub.body, label).find((node) => !node.disabled) || buttonsIn(scope || documentStub.body, label)[0];
    if (!found) throw new Error('button not found: ' + label);
    fire(found, 'click');
    return found;
  }

  function setInput(selectorId, value) {
    const input = allNodes(documentStub.body).find(
      (node) => node.nodeType === 1 && (node.nodeName === 'INPUT' || node.nodeName === 'TEXTAREA') && node.getAttribute('id') === selectorId
    );
    if (!input) throw new Error('input not found: ' + selectorId);
    const descriptor = Object.getOwnPropertyDescriptor(input, 'value');
    if (descriptor && typeof descriptor.set === 'function' && typeof descriptor.get === 'function') {
      /* React's value tracker owns the property; bypass it so the change is seen. */
      Object.defineProperty(input, 'value', { configurable: true, writable: true, value: String(value) });
    } else {
      input.value = String(value);
    }
    fire(input, 'input', { target: input });
    /* React decides at load time whether the browser supports the 'input'
       event; in this stub DOM it falls back to the polyfill path, so also
       dispatch 'change'. Both are irrelevant for real browsers. */
    fire(input, 'change', { target: input });
    return input;
  }

  const navigateCalls = [];
  const captureNavigate = (target) => navigateCalls.push(target);

  async function interaction(label, fn) {
    const before = failures;
    try {
      await fn();
      if (failures === before) console.log('OK   interaction ' + label);
    } catch (error) {
      failures += 1;
      console.error('FAIL interaction ' + label + ': ' + error.message);
      if (error.stack) console.error(String(error.stack).split('\n').slice(0, 8).join('\n'));
    }
  }

  function expect(condition, message) {
    if (!condition) throw new Error(message);
  }

  function mountAppShell(screenElement, route) {
    const host = container();
    const root = ReactDOM.createRoot(host);
    root.render(
      h(windowStub.Layout.AppShell, { route: route, navigate: captureNavigate, onNewProject: () => {}, onLogout: () => {} },
        screenElement)
    );
    return {
      host,
      unmount() {
        try { root.unmount(); } catch (error) { /* stub */ }
        host.remove();
      }
    };
  }

  await interaction('проекты: открыть форму создания и отправить', async () => {
    const route = { parts: ['projects'], path: '/projects', query: {}, raw: 'projects' };
    const view = mountAppShell(h(windowStub.ProjectsScreen, { route, navigate: captureNavigate }), route);
    await flush(120);
    clickButton('Создать проект');
    await flush(60);
    expect(dialog() != null, 'диалог создания проекта не открылся');
    expect(dialog().textContent.indexOf('Новый проект оценки') !== -1, 'заголовок диалога не найден');
    setInput('project-title', 'Проект из теста');
    const before = calls.filter((call) => call === 'POST /projects').length;    clickButton('Создать проект', dialog());
    await flush(200);
    expect(calls.filter((call) => call === 'POST /projects').length === before + 1, 'POST /projects не вызван');
    expect(navigateCalls.some((target) => target.indexOf('/projects/') === 0), 'после создания не было перехода в проект');
    view.unmount();
  });

  await interaction('документы: запуск извлечения', async () => {
    const route = { parts: ['projects', PROJECT_ID, 'documents'], path: '/projects', query: {}, raw: 'projects/' + PROJECT_ID + '/documents' };
    const view = mountAppShell(h(windowStub.ProjectScreen, { route, navigate: captureNavigate }), route);
    await flush(120);
    const before = calls.filter((call) => /\/extract$/.test(call)).length;
    clickButton('Извлечь');
    await flush(120);
    expect(calls.filter((call) => /\/extract$/.test(call)).length === before + 1, 'POST /extract не вызван');
    view.unmount();
  });

  await interaction('факты: утверждение через модальное окно', async () => {
    const route = { parts: ['projects', PROJECT_ID, 'evidence'], path: '/projects', query: {}, raw: 'projects/' + PROJECT_ID + '/evidence' };
    const view = mountAppShell(h(windowStub.ProjectScreen, { route, navigate: captureNavigate }), route);
    await flush(120);
    clickButton('Утвердить');
    await flush(60);
    expect(dialog() != null, 'диалог утверждения факта не открылся');
    expect(dialog().textContent.indexOf('Утвердить факт') !== -1, 'заголовок диалога утверждения не найден');
    setInput('evidence-note', 'Проверено по документу');
    const before = calls.filter((call) => call.indexOf('PATCH') === 0 && /\/evidence\//.test(call)).length;
    clickButton('Утвердить', dialog());
    await flush(150);
    expect(calls.filter((call) => call.indexOf('PATCH') === 0 && /\/evidence\//.test(call)).length === before + 1, 'PATCH /evidence не вызван');
    view.unmount();
  });

  await interaction('аналоги: запуск поиска (202 + job)', async () => {
    const route = { parts: ['projects', PROJECT_ID, 'comparables'], path: '/projects', query: {}, raw: 'projects/' + PROJECT_ID + '/comparables' };
    const view = mountAppShell(h(windowStub.ProjectScreen, { route, navigate: captureNavigate }), route);
    await flush(120);
    clickButton('Запустить поиск');
    await flush(60);
    expect(dialog() != null, 'диалог поиска аналогов не открылся');
    const before = calls.filter((call) => /\/comparables\/search$/.test(call)).length;
    clickButton('Запустить поиск', dialog());
    await flush(150);
    expect(calls.filter((call) => /\/comparables\/search$/.test(call)).length === before + 1, 'POST /comparables/search не вызван');
    view.unmount();
  });

  await interaction('проверка: финализация заблокирована ошибками', async () => {
    const route = { parts: ['projects', PROJECT_ID, 'validation'], path: '/projects', query: {}, raw: 'projects/' + PROJECT_ID + '/validation' };
    const view = mountAppShell(h(windowStub.ProjectScreen, { route, navigate: captureNavigate }), route);
    await flush(120);
    const finalize = buttonsIn(documentStub.body, 'Финализировать ревизию')[0];
    expect(finalize != null, 'кнопка финализации не найдена');
    expect(finalize.disabled === true, 'кнопка финализации должна быть disabled при ошибках проверки');
    expect(view.host.textContent.indexOf('Финализация заблокирована') !== -1, 'нет объяснения блокировки');
    view.unmount();
  });

  await interaction('навигация по вкладкам проекта', async () => {
    const route = { parts: ['projects', PROJECT_ID], path: '/projects', query: {}, raw: 'projects/' + PROJECT_ID };
    const view = mountAppShell(h(windowStub.ProjectScreen, { route, navigate: captureNavigate }), route);
    await flush(120);
    const before = navigateCalls.length;
    clickButton('Объект оценки');
    await flush(40);
    expect(navigateCalls.length > before, 'клик по вкладке не вызвал navigate');
    expect(navigateCalls[navigateCalls.length - 1].indexOf('/object') !== -1, 'navigate не содержит /object: ' + navigateCalls[navigateCalls.length - 1]);
    view.unmount();
  });

  console.log('\nHTTP calls made: ' + Array.from(new Set(calls)).length + ' distinct endpoints');
  console.log(failures ? 'FAILED: ' + failures : 'ALL RENDER CHECKS PASSED');
  process.exit(failures ? 1 : 0);
})();
