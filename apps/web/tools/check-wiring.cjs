/* One-off load & wiring check (deleted after verification).
   Executes every app script in a stubbed browser environment, then checks
   that each P./U./L./Forms./Jobs./AppStore./API. reference resolves to a
   real export. Catches typos that syntax checking cannot. */
'use strict';
const fs = require('fs');
const path = require('path');
const vm = require('vm');

const root = path.resolve(__dirname, '..');
const repo = path.resolve(root, '..', '..');
const Babel = require(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/babel.min.js'));

const events = {};
function FakeElement() {
  return {
    style: {},
    dataset: {},
    children: [],
    childElementCount: 0,
    appendChild() {},
    append() {},
    removeChild() {},
    replaceChildren() {},
    replaceWith() {},
    querySelector() { return null; },
    querySelectorAll() { return []; },
    addEventListener() {},
    removeEventListener() {},
    setAttribute() {},
    removeAttribute() {},
    focus() {},
    remove() {},
    contains() { return false; }
  };
}
const documentStub = {
  body: FakeElement(),
  documentElement: FakeElement(),
  getElementById() { return FakeElement(); },
  createElement() { return FakeElement(); },
  createElementNS() { return FakeElement(); },
  createTextNode() { return {}; },
  addEventListener() {},
  removeEventListener() {},
  querySelector() { return null; },
  querySelectorAll() { return []; },
  activeElement: null,
  title: ''
};

const sandbox = {
  console,
  setTimeout,
  clearTimeout,
  setInterval,
  clearInterval,
  document: documentStub,
  navigator: { clipboard: { writeText: () => Promise.resolve() } },
  location: { hash: '', href: 'http://localhost:8080/', assign() {}, replace() {}, reload() {} },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {}, key: () => null, length: 0 },
  history: { replaceState() {} },
  fetch: () => Promise.reject(new Error('no network in load test')),
  XMLHttpRequest: function XMLHttpRequest() {},
  URL,
  URLSearchParams,
  AbortController,
  CustomEvent: function CustomEvent(type, init) { return { type, detail: init && init.detail }; },
  Event: function Event(type) { return { type }; },
  Intl,
  Math,
  JSON,
  Promise,
  Map,
  Set,
  Date,
  Number,
  String,
  Object,
  Array,
  RegExp,
  Boolean,
  isFinite,
  isNaN,
  parseInt,
  parseFloat,
  encodeURIComponent,
  decodeURIComponent,
  addEventListener(type, fn) { (events[type] = events[type] || []).push(fn); },
  removeEventListener(type, fn) {
    if (events[type]) events[type] = events[type].filter((f) => f !== fn);
  },
  dispatchEvent() { return true; }
};
sandbox.window = sandbox;
sandbox.self = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);

function run(file, transform) {
  const full = path.isAbsolute(file) ? file : path.join(root, file);
  const source = fs.readFileSync(full, 'utf8');
  const code = transform ? Babel.transform(source, { presets: ['react'], filename: file, sourceType: 'script' }).code : source;
  vm.runInContext(code, sandbox, { filename: file });
}

// Runtime libraries
run(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/react.development.js'));
run(path.join(repo, 'ui_kits/ocenka-app-v2/vendor/lucide.min.js'));
sandbox.React = sandbox.window.React;
sandbox.ReactDOM = { createRoot: () => ({ render() {} }) };

// App scripts in index.html order
run('js/util.js');
run('js/api.js');
run('js/state.js');
const jsx = [
  'js/components/primitives.jsx',
  'js/components/forms.jsx',
  'js/components/jobs.jsx',
  'js/components/layout.jsx',
  'js/screens/LoginScreen.jsx',
  'js/screens/ProjectsScreen.jsx',
  'js/screens/ProjectScreen.jsx',
  'js/screens/ProjectOverview.jsx',
  'js/screens/ProjectDocuments.jsx',
  'js/screens/ProjectEvidence.jsx',
  'js/screens/ProjectComparables.jsx',
  'js/screens/ProjectCalculation.jsx',
  'js/screens/ProjectDraft.jsx',
  'js/screens/ProjectValidation.jsx',
  'js/screens/ProjectReports.jsx',
  'js/screens/ProjectJobs.jsx',
  'js/screens/AdminScreen.jsx',
  'js/screens/AuditScreen.jsx',
  'js/app.jsx'
];
for (const file of jsx) run(file, true);

const namespaces = {
  P: sandbox.window.P,
  U: sandbox.window.U,
  L: sandbox.window.Layout,
  Forms: sandbox.window.Forms,
  Jobs: sandbox.window.Jobs,
  AppStore: sandbox.window.AppStore,
  API: sandbox.window.API
};

let failed = 0;
for (const [name, value] of Object.entries(namespaces)) {
  if (!value) {
    console.error('MISSING NAMESPACE ' + name);
    failed += 1;
    continue;
  }
  const keys = Object.keys(value);
  console.log(name + ': ' + keys.length + ' exports');
  if (!keys.length) failed += 1;
}

const sourceFiles = ['js/api.js', 'js/state.js', ...jsx];
const refRe = /\b(P|U|L|Forms|Jobs|AppStore|API)\.([A-Za-z_$][A-Za-z0-9_$]*)/g;
const reported = new Set();
for (const file of sourceFiles) {
  const source = fs.readFileSync(path.join(root, file), 'utf8');
  let match;
  while ((match = refRe.exec(source))) {
    const ns = match[1];
    const key = match[2];
    const target = namespaces[ns];
    if (!target) continue;
    if (!(key in target)) {
      const id = ns + '.' + key + ' @ ' + file;
      if (!reported.has(id)) {
        reported.add(id);
        console.error('UNRESOLVED ' + id);
        failed += 1;
      }
    }
  }
}

// Screen registration expected by ProjectScreen / app router.
const screens = ['ProjectOverview', 'ProjectDocuments', 'ProjectEvidence', 'ProjectComparables', 'ProjectCalculation', 'ProjectDraft', 'ProjectValidation', 'ProjectReports', 'ProjectJobs', 'ProjectScreen', 'ProjectsScreen', 'AdminScreen', 'AuditScreen', 'LoginScreen'];
for (const name of screens) {
  if (typeof sandbox.window[name] !== 'function') {
    console.error('MISSING SCREEN window.' + name);
    failed += 1;
  }
}

// React hook availability used by the app.
for (const hook of ['useState', 'useEffect', 'useRef', 'useCallback', 'useId']) {
  if (typeof sandbox.React[hook] !== 'function') {
    console.error('MISSING React.' + hook + ' (react version ' + sandbox.React.version + ')');
    failed += 1;
  }
}
console.log('React version: ' + sandbox.React.version);
console.log(failed ? '\nFAILED: ' + failed : '\nALL LOAD/WIRING CHECKS PASSED');
process.exit(failed ? 1 : 0);
