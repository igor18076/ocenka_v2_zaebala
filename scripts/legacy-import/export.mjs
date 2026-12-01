// Экспорт данных существующего приложения (SQLite) в JSON для импортёра.
//
// Читает backend/db/ocenka.sqlite (node:sqlite, Node 22+) и пишет
// legacy-export.json со всеми доменными таблицами. Ничего не изменяет в
// исходной БД. Используется scripts/legacy-import (Go), который переносит
// данные в PostgreSQL платформы.
//
// Запуск: node scripts/legacy-import/export.mjs [--db path] [--out path]
import { DatabaseSync } from 'node:sqlite';
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = resolve(here, '..', '..');

function arg(name, fallback) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && process.argv[i + 1] ? process.argv[i + 1] : fallback;
}

const dbPath = resolve(repoRoot, arg('db', 'backend/db/ocenka.sqlite'));
const outPath = resolve(repoRoot, arg('out', '.cache/legacy-export/legacy-export.json'));

const db = new DatabaseSync(dbPath, { readOnly: true });
const tables = {
  users: 'SELECT id, name, role, initials, login FROM users',
  clients: 'SELECT name, kind, orders, contact, inn, legal_address FROM clients',
  requests: 'SELECT id, object, address, client, type, status, date, owner FROM requests ORDER BY id',
  appraisal_objects:
    'SELECT id, title, address, type, area, floors, year, cadastral, purpose, value_type, date, client, photos FROM appraisal_objects ORDER BY id',
  object_documents:
    'SELECT object_id, name, size, kind FROM object_documents ORDER BY object_id, sort_order',
  analogs:
    'SELECT id, request_id, addr, full_addr, source, url, active, price, area, per_m2, dist, cond, floors, year, wall_material, plot_area, adj, final, comp, description, photos, added_date FROM analogs ORDER BY sort_order',
  analog_adjustments:
    'SELECT analog_id, factor, pct FROM analog_adjustments ORDER BY analog_id, sort_order',
  analytics_properties:
    'SELECT id, addr, district, line, class, era, type, series, floors, wall_material, cond, use_type, comm_type, area, price, price_per_m2, rent_per_m2, year FROM analytics_properties ORDER BY sort_order',
  calculation_settings:
    'SELECT subject_area, weights, applied, income, cost FROM calculation_settings WHERE id = 1',
  calculation_comparable_rows:
    'SELECT id, name, src, price, area, w, adj_torg, adj_loc, adj_rep, adj_flr FROM calculation_comparable_rows ORDER BY sort_order',
  valuation_results: 'SELECT value, low, high, date FROM valuation_results WHERE id = 1',
  fso_items: 'SELECT label, done FROM fso_items ORDER BY sort_order',
  report_sections: 'SELECT label, done FROM report_sections ORDER BY sort_order'
};

const data = {};
const counts = {};
for (const [name, sql] of Object.entries(tables)) {
  try {
    data[name] = db.prepare(sql).all();
    counts[name] = data[name].length;
  } catch (error) {
    data[name] = [];
    counts[name] = 0;
    console.warn(`table ${name}: ${error.message}`);
  }
}
db.close();

mkdirSync(dirname(outPath), { recursive: true });
writeFileSync(
  outPath,
  JSON.stringify(
    {
      schema: 'ocenka-legacy-export.v1',
      exported_at: new Date().toISOString(),
      source_db: dbPath,
      counts,
      data
    },
    null,
    2
  ),
  'utf8'
);
console.log(`exported → ${outPath}`);
console.log(Object.entries(counts).map(([k, v]) => `${k}=${v}`).join(', '));
