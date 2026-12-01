/* =====================================================================
   Ocenka Platform — local syntax check for apps/web.
   Transpiles every .jsx with the vendored Babel standalone build (the same
   one the browser uses) and compiles every .js with Node's vm, so JSX
   syntax errors and broken plain JS are caught without a browser.

   Usage (from the repository root, no dependencies installed):
     node apps/web/tools/check-syntax.cjs
     node apps/web/tools/check-syntax.cjs apps/web /path/to/babel.min.js

   This is a developer tool; it is served as a static file but contains
   no data and performs no network access.
   ===================================================================== */
'use strict';

const fs = require('fs');
const path = require('path');
const vm = require('vm');

const target = path.resolve(process.argv[2] || path.join(__dirname, '..'));
const babelPath = path.resolve(
  process.argv[3] || path.join(target, '..', '..', 'ui_kits', 'ocenka-app-v2', 'vendor', 'babel.min.js')
);

if (!fs.existsSync(babelPath)) {
  console.error('Babel not found at ' + babelPath);
  process.exit(2);
}

const Babel = require(babelPath);

function walk(dir, out) {
  fs.readdirSync(dir, { withFileTypes: true }).forEach((entry) => {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === 'vendor' || entry.name === 'node_modules') return;
      walk(full, out);
    } else if (/\.(js|jsx)$/.test(entry.name)) {
      out.push(full);
    }
  });
  return out;
}

const files = walk(target, []).filter((file) => path.basename(file) !== path.basename(__filename));
let ok = 0;
let failed = 0;

for (const file of files) {
  const rel = path.relative(target, file);
  const source = fs.readFileSync(file, 'utf8');
  try {
    let code = source;
    if (file.endsWith('.jsx')) {
      code = Babel.transform(source, {
        presets: ['react'],
        filename: rel,
        sourceType: 'script',
        retainLines: true
      }).code;
    }
    // Compile without executing: catches syntax errors in JS and in the
    // transpiled JSX output.
    // eslint-disable-next-line no-new
    new vm.Script(code, { filename: rel });
    ok += 1;
    console.log('OK   ' + rel + '  (' + source.split('\n').length + ' lines)');
  } catch (error) {
    failed += 1;
    console.error('FAIL ' + rel + ': ' + String(error.message).split('\n')[0]);
  }
}

console.log('\nchecked files: ' + files.length + ', ok: ' + ok + ', failed: ' + failed);
process.exit(failed ? 1 : 0);
