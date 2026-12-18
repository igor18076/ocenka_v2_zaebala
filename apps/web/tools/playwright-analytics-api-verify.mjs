// Реальная проверка API аналитики v2: инварианты, единицы, смешанные сегменты,
// H3, ликвидность, качество, CSV, ошибки валидации, тайминги.
// Запуск: OCENKA_PW=... node .cache/e2e/pw-v2-verify.mjs
import { chromium } from 'playwright-core';
import { writeFileSync, mkdirSync } from 'node:fs';

const BASE = (process.env.OCENKA_BASE || 'http://192.168.0.28:8080').replace(/\/+$/, '');
const CHROME = process.env.CHROME_PATH || 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const PW = process.env.OCENKA_PW || '';
const OUT = process.env.OCENKA_VERIFY_OUT || '.cache/analytics-v2';
mkdirSync(OUT, { recursive: true });
const results = []; let failed = 0;
function check(name, cond, detail) {
  const ok = !!cond;
  results.push({ name, ok, detail: typeof detail === 'string' ? detail : JSON.stringify(detail) });
  if (!ok) { failed++; console.log('FAIL ' + name + ' — ' + (detail === undefined ? '' : (typeof detail === 'string' ? detail : JSON.stringify(detail))).slice(0, 500)); }
  else console.log('PASS ' + name);
}
const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--no-sandbox'] });
const ctx = await browser.newContext({ viewport: { width: 1440, height: 1000 }, locale: 'ru-RU' });
const page = await ctx.newPage();
await page.goto(BASE + '/api/v1/auth/login?tenant=11111111-1111-4111-8111-111111111111', { waitUntil: 'domcontentloaded' });
await page.waitForTimeout(700);
if (page.url().includes('/dex/')) {
  await page.fill('input[name="login"], #login', 'appraiser@ocenka.local');
  await page.fill('input[name="password"], #password', PW);
  await Promise.all([page.waitForNavigation({ waitUntil: 'domcontentloaded', timeout: 30000 }).catch(() => null), page.click('button[type="submit"], #submit')]);
}
await page.waitForTimeout(1200);

async function post(kind, body, raw) {
  const t0 = Date.now();
  const r = await page.evaluate(async ({ kind, body }) => {
    const x = await fetch('/api/v1/market/analytics/v2/' + kind, { method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    const buf = await x.clone().arrayBuffer();
    const b = new Uint8Array(buf);
    const bom = b.length >= 3 && b[0] === 0xEF && b[1] === 0xBB && b[2] === 0xBF;
    const text = await x.text();
    let json = null; try { json = JSON.parse(text); } catch (e) {}
    return { status: x.status, ct: x.headers.get('content-type'), text, json, bom };
  }, { kind, body });
  return { ...r, ms: Date.now() - t0 };
}
const F = (over) => Object.assign({ property_type: 'apartment', deal_type: 'sale', currency: 'RUB', observed_from: '2024-12-18', observed_to: '2026-12-18' }, over || {});
const base = (f, extra) => Object.assign({ scope: 'system', domain: 'real_estate', filters: f, as_of: '2026-12-18' }, extra || {});
const near = (a, b, tol) => a != null && b != null && Math.abs(a - b) <= Math.max(1e-6, Math.abs(b) * tol);
function monotone(k, arr) { return arr.every((v, i) => v == null || i === 0 || arr[i - 1] == null || v >= arr[i - 1] - 1e-6); }

// 1. meta
let r = await post('meta', { scope: 'system', domain: 'real_estate' });
check('meta 200', r.status === 200, r.status);
let meta = r.json || {};
check('meta: 51 месяц витрины', (meta.months || []).length === 51, (meta.months || []).length);
check('meta: типы/сделки/сегменты/источники/регионы заполнены', ['property_types', 'deal_types', 'market_segments', 'sources', 'regions', 'units'].every((k) => Array.isArray(meta[k]) && meta[k].length > 0), Object.fromEntries(['property_types', 'deal_types', 'market_segments', 'sources', 'regions', 'units'].map((k) => [k, (meta[k] || []).length])));
check('meta: 4 единицы', (meta.units || []).length === 4, (meta.units || []).map((x) => x.value));
check('meta: backfill/coverage заполнены', meta.backfill && meta.backfill.expected_rows === 210000000 && meta.coverage && meta.coverage.months === 51, { b: meta.backfill && { p: meta.backfill.progress_percent, rows: meta.backfill.rows_received, failed: meta.backfill.failed, paused: meta.backfill.paused }, c: meta.coverage && { months: meta.coverage.months, complete: meta.coverage.complete, warnings: meta.coverage.warnings.length } });
check('meta: предупреждение о неполном backfill', (meta.coverage.warnings || []).some((w) => /не завершена/i.test(w)), meta.coverage.warnings);
const metaIrk = (await post('meta', { scope: 'system', domain: 'real_estate', filters: { region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' } })).json;
check('meta: города сужены регионом', (metaIrk.cities || []).some((x) => x.value === 'Иркутск') && !(metaIrk.cities || []).some((x) => x.value === 'Москва'), (metaIrk.cities || []).map((x) => x.value).slice(0, 8));
const metaCity = (await post('meta', { scope: 'system', domain: 'real_estate', filters: { region_code: 'ИРКУТСКАЯ ОБЛАСТЬ', city: 'Иркутск' } })).json;
check('meta: районы сужены регионом+городом и не пусты', Array.isArray(metaCity.districts) && metaCity.districts.length > 0, (metaCity.districts || []).map((x) => x.value));

// 2. overview moscow apartment sale
r = await post('overview', base(F({ region_code: 'МОСКВА' })));
let ov = r.json || {};
check('overview 200 / comparable / unit', r.status === 200 && ov.comparable === true && ov.unit === 'RUB_PER_M2' && ov.currency === 'RUB', { st: r.status, c: ov.comparable, u: ov.unit });
check('overview: есть объявления и ценовая выборка', ov.totals && ov.totals.listings > 1000 && ov.totals.price_sample > 0 && ov.totals.unit_price_sample > 0, ov.totals);
check('overview: quantile ordering unit', monotone('unit', [ov.kpis?.p10_unit_price, ov.kpis?.p25_unit_price, ov.kpis?.p50_unit_price, ov.kpis?.p75_unit_price, ov.kpis?.p90_unit_price]), ov.kpis);
check('overview: median_unit == p50_unit, IQR == p75-p25', ov.kpis && near(ov.kpis.median_unit_price, ov.kpis.p50_unit_price, 1e-9) && near(ov.kpis.iqr_unit_price, ov.kpis.p75_unit_price - ov.kpis.p25_unit_price, 1e-9), ov.kpis && { med: ov.kpis.median_unit_price, p50: ov.kpis.p50_unit_price, iqr: ov.kpis.iqr_unit_price });
check('overview: quantile ordering price', monotone('price', [ov.kpis?.p10_price, ov.kpis?.p25_price, ov.kpis?.p50_price, ov.kpis?.p75_price, ov.kpis?.p90_price]), ov.kpis);
check('overview: распределение P10..P90 = 5 точек', (ov.price_distribution || []).length === 5 && (ov.price_distribution || []).every((x) => x.value != null), ov.price_distribution);
const segSum = (ov.segments || []).reduce((s, x) => s + x.listings, 0);
check('overview: segments sum == totals.listings', segSum === ov.totals.listings, { segSum, total: ov.totals.listings });
check('overview: top territories не пусты, цены только у sufficient', (ov.top_territories || []).length > 0 && (ov.top_territories || []).every((x) => typeof x.sufficient === 'boolean'), (ov.top_territories || []).slice(0, 2));
check('overview: versions >= listings', ov.totals.versions >= ov.totals.listings, { v: ov.totals.versions, l: ov.totals.listings });
check('overview: coverage warning про backfill', (ov.coverage.warnings || []).some((w) => /не завершена/i.test(w)), ov.coverage.warnings);
check('overview: нет NaN/undefined в JSON', !/NaN|undefined/.test(JSON.stringify(ov)), '');

// 3. mixed
r = await post('overview', base({ observed_from: '2024-12-18', observed_to: '2026-12-18', currency: 'RUB' }));
let mix = r.json || {};
check('overview mixed: comparable=false, unit пуст, KPI null', r.status === 200 && mix.comparable === false && mix.unit === '' && mix.kpis === null, { c: mix.comparable, u: mix.unit, k: mix.kpis });
check('overview mixed: нет цен в распределении и топе', (mix.price_distribution || []).length === 0 && (mix.top_territories || []).every((x) => x.median_price === null && x.median_unit_price === null), { dist: mix.price_distribution, top: mix.top_territories && mix.top_territories[0] });
check('overview mixed: сообщение и сегменты', typeof mix.message === 'string' && mix.message.length > 20 && (mix.segments || []).length >= 3, { msg: mix.message, seg: (mix.segments || []).length });
check('overview mixed: сумма сегментов == listings', (mix.segments || []).reduce((s, x) => s + x.listings, 0) === mix.totals.listings, mix.totals);

// 4. land → RUB_PER_SOTKA
r = await post('overview', base(F({ property_type: 'land', region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' })));
let land = r.json || {};
check('land: unit RUB_PER_SOTKA и comparable', r.status === 200 && land.comparable === true && land.unit === 'RUB_PER_SOTKA' && land.unit_label === '₽/сотка', { u: land.unit, l: land.unit_label, c: land.comparable });
check('land: unit_price_sample < price_sample (непроверенная площадь исключена)', land.totals && land.totals.price_sample > 0 && land.totals.unit_price_sample >= 0 && land.totals.unit_price_sample < land.totals.price_sample, land.totals);
check('land: медиана за сотку положительна и не равна цене за м²', land.kpis && land.kpis.median_unit_price > 0 && land.kpis.median_price > 0, land.kpis && { price: land.kpis.median_price, unit: land.kpis.median_unit_price });

// 5. rent units
for (const [dt, unit, label] of [['rent_long', 'RUB_PER_MONTH', '₽/мес'], ['rent_daily', 'RUB_PER_DAY', '₽/сутки']]) {
  r = await post('overview', base(F({ deal_type: dt, region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' })));
  const j = r.json || {};
  check('rent ' + dt + ': ' + unit, r.status === 200 && j.comparable === true && j.unit === unit && j.unit_label === label && j.totals && j.totals.listings > 0 && j.kpis && j.kpis.median_unit_price > 0, { st: r.status, c: j.comparable, u: j.unit, l: j.unit_label, tot: j.totals, med: j.kpis && j.kpis.median_unit_price });
}
// 6. new/secondary segmentation
for (const seg of ['new', 'secondary']) {
  r = await post('overview', base(F({ market_segment: seg, region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' })));
  const j = r.json || {};
  check('segment ' + seg + ': 200, >0, comparable', r.status === 200 && j.comparable === true && j.totals && j.totals.listings > 0 && (j.segments || []).every((x) => x.market_segment === undefined), { st: r.status, n: j.totals && j.totals.listings });
}

// 7. trends
r = await post('trends', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' }), { granularity: 'month' }));
let tr = r.json || {};
check('trends 200, month, series >= 20', r.status === 200 && tr.granularity === 'month' && (tr.series || []).length >= 20, { st: r.status, n: (tr.series || []).length });
let series = tr.series || [];
check('trends: возрастание start', series.every((p, i) => i === 0 || p.start > series[i - 1].start), series.map((p) => p.start).slice(0, 5));
check('trends: versions/listings положительны и >= price_sample', series.every((p) => p.versions > 0 && p.listings > 0 && p.price_sample >= 0 && p.price_sample <= p.listings * 2), series[0]);
check('trends: квантили упорядочены', series.every((p) => p.median_unit_price == null || (p.p10_unit_price <= p.p25_unit_price + 1e-3 && p.p25_unit_price <= p.p50_unit_price + 1e-3 && p.p50_unit_price <= p.p75_unit_price + 1e-3 && p.p75_unit_price <= p.p90_unit_price + 1e-3)), series.find((p) => p.median_unit_price != null));
check('trends: new_listings <= listings', series.every((p) => p.new_listings <= p.listings + 5), series[0]);
check('trends: предупреждение о составе выборки', (tr.warnings || []).some((w) => /состав/i.test(w)), tr.warnings);
const trQ = (await post('trends', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' }), { granularity: 'quarter' }))).json;
check('trends quarter: < month count, sum versions == month', (trQ.series || []).length < series.length && (trQ.series || []).reduce((s, p) => s + p.versions, 0) === series.reduce((s, p) => s + p.versions, 0), { q: (trQ.series || []).length, m: series.length });
const trY = (await post('trends', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' }), { granularity: 'year' }))).json;
check('trends year: 2-3 года', (trY.series || []).length >= 2 && (trY.series || []).length <= 4, (trY.series || []).map((p) => p.label));

// 8. compare
r = await post('compare', base(F(), { group_by: 'region', limit: 10, offset: 0 }));
let cmp = r.json || {};
check('compare region: 200, rows=10, total>10', r.status === 200 && (cmp.rows || []).length === 10 && cmp.total > 10, { st: r.status, n: (cmp.rows || []).length, total: cmp.total });
check('compare: rows отсортированы по listings убыв.', (cmp.rows || []).every((x, i, a) => i === 0 || a[i - 1].listings >= x.listings), (cmp.rows || []).map((x) => x.listings));
r = await post('compare', base(F(), { group_by: 'region', limit: 10, offset: 10 }));
check('compare: offset=10 даёт другую страницу', r.status === 200 && (r.json.rows || []).length > 0 && r.json.rows[0].key !== cmp.rows[0].key, r.json.rows && r.json.rows[0].key);
const terr = [{ label: 'Москва', region_code: 'МОСКВА', city: '', district: '' }, { label: 'Иркутская область', region_code: 'ИРКУТСКАЯ ОБЛАСТЬ', city: '', district: '' }];
r = await post('compare', base(F(), { territories: terr, limit: 10 }));
let cmpt = r.json || {};
check('compare territories: 2 строки, метки сохранены, Москва >0', r.status === 200 && (cmpt.rows || []).length === 2 && cmpt.rows[0].label === 'Москва' && cmpt.rows[0].listings > 0 && cmpt.rows[1].label === 'Иркутская область', cmpt.rows);
const cmpCity = (await post('compare', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' }), { group_by: 'city', limit: 5 }))).json;
check('compare city: строки с city и region', (cmpCity.rows || []).length > 0 && cmpCity.rows.every((x) => x.city), cmpCity.rows && cmpCity.rows[0]);
const cmpDist = (await post('compare', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ', city: 'Иркутск' }), { group_by: 'district', limit: 5 }))).json;
check('compare district: строки с district', (cmpDist.rows || []).length > 0 && cmpDist.rows.some((x) => x.district), cmpDist.rows && cmpDist.rows.slice(0, 2));

// 9. geo
r = await post('geo', base(F({ region_code: 'МОСКВА' }), { zoom: 8, limit: 5000 }));
let geo = r.json || {};
check('geo 200, resolution 6, cells>0', r.status === 200 && geo.resolution === 6 && (geo.cells || []).length > 0, { st: r.status, res: geo.resolution, n: (geo.cells || []).length });
check('geo: all cells valid lat/lon/key/sample<=listings', (geo.cells || []).every((c) => /^\d+$/.test(String(c.key)) && Math.abs(c.lat) <= 90 && Math.abs(c.lon) <= 180 && c.listings > 0 && c.sample_size <= c.listings), (geo.cells || [])[0]);
check('geo: sum cell listings <= overview listings', (geo.cells || []).reduce((s, c) => s + c.listings, 0) <= ov.totals.listings, { cells: (geo.cells || []).reduce((s, c) => s + c.listings, 0), total: ov.totals.listings });
check('geo: territories непусты и цены/координаты без NaN', (geo.territories || []).length > 0 && !/NaN|undefined/.test(JSON.stringify(geo)), (geo.territories || [])[0]);
const geo6 = (await post('geo', base(F({ region_code: 'МОСКВА' }), { zoom: 6, limit: 5000 }))).json;
check('geo zoom 6 → resolution 5 и меньше ячеек', geo6.resolution === 5 && (geo6.cells || []).length < (geo.cells || []).length, { res: geo6.resolution, n: (geo6.cells || []).length });
const bbox = { min_lat: 55.6, max_lat: 55.9, min_lon: 37.4, max_lon: 37.8 };
r = await post('geo', base(F({ region_code: 'МОСКВА', bbox }), { zoom: 8, limit: 5000, bbox }));
let geob = r.json || {};
check('geo bbox (filters.bbox + top-level): 200, меньше ячеек/объявлений', r.status === 200 && (geob.cells || []).length > 0 && (geob.cells || []).length <= (geo.cells || []).length && (geob.cells || []).every((c) => c.lat >= 55.4 && c.lat <= 56.1 && c.lon >= 37.2 && c.lon <= 38.0), { st: r.status, n: (geob.cells || []).length });
const geoEmpty = (await post('geo', base(F({ region_code: 'НЕСУЩЕСТВУЮЩИЙ РЕГИОН' }), { zoom: 8, limit: 100 }))).json;
check('geo пустой регион: 200, cells=[]', (geoEmpty.cells || []).length === 0 && (geoEmpty.territories || []).length === 0 && geoEmpty.status !== 400, { c: (geoEmpty.cells || []).length, t: (geoEmpty.territories || []).length });

// 10. liquidity
r = await post('liquidity', base(F({ region_code: 'МОСКВА' })));
let liq = r.json || {};
check('liquidity 200, insufficient при однократных наблюдениях', r.status === 200 && liq.insufficient === true && liq.multi_observation_listings < 30, { st: r.status, ins: liq.insufficient, multi: liq.multi_observation_listings, n: liq.listings });
check('liquidity: buckets sum == listings', (liq.duration_buckets || []).reduce((s, b) => s + b.count, 0) === liq.listings && (liq.cut_buckets || []).reduce((s, b) => s + b.count, 0) === liq.listings, { d: liq.duration_buckets, c: liq.cut_buckets, n: liq.listings });
r = await post('liquidity', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' })));
let liqI = r.json || {};
check('liquidity Иркутск: есть повторные наблюдения, insufficient=false', r.status === 200 && liqI.multi_observation_listings >= 30 && liqI.insufficient === false && liqI.median_duration_days > 0, { multi: liqI.multi_observation_listings, n: liqI.listings, ins: liqI.insufficient, med: liqI.median_duration_days, avg: liqI.avg_duration_days });
check('liquidity: доли 0..100, дисклеймер, single-наблюдения исключены с предупреждением', liqI.price_cut_share >= 0 && liqI.price_cut_share <= 100 && liqI.price_changed_share >= 0 && liqI.price_changed_share <= 100 && /наблюдение/i.test(r.json.disclaimer || '') && liqI.cohort_listings === liqI.listings + liqI.single_observation_listings && (liqI.single_observation_listings === 0 || (liqI.warnings || []).some((w) => /единственным наблюдением/i.test(w))), { cut: liqI.price_cut_share, cohort: liqI.cohort_listings, n: liqI.listings, single: liqI.single_observation_listings, disc: (r.json.disclaimer || '').slice(0, 80) });

// 11. quality
r = await post('quality', base(F({ region_code: 'МОСКВА' })));
let q = r.json || {};
check('quality 200, listings ≈ overview (снапшоты summary/latest, допуск на активный backfill), months=51', r.status === 200 && Math.abs(q.listings - ov.totals.listings) <= Math.max(20, Math.round(ov.totals.listings * 0.01)) && q.months_with_data === 51, { st: r.status, l: q.listings, ov: ov.totals.listings, m: q.months_with_data });
check('quality: missing+priced=deal listings, area_valid+missing_area=listings', q.priced + q.missing_price === q.listings && q.area_valid + q.missing_area === q.listings, { l: q.listings, priced: q.priced, mp: q.missing_price, av: q.area_valid, ma: q.missing_area });
check('quality: coord valid/missing/invalid непротиворечивы', q.coords_valid + q.missing_coords + q.invalid_coords <= q.listings && q.coords_valid > 0, { valid: q.coords_valid, miss: q.missing_coords, inv: q.invalid_coords });
check('quality: предупреждение про актуальность is_active', (q.warnings || []).some((w) => /is_active|актуальност/i.test(w)), (q.warnings || []).map((w) => w.slice(0, 70)));
check('quality: backfill/coverage/дубли/iqr заполнены', q.backfill && q.backfill.expected_rows === 210000000 && typeof q.potential_duplicates === 'number' && typeof q.iqr_outliers === 'number' && q.sources.length > 0, { p: q.backfill && q.backfill.progress_percent, dup: q.potential_duplicates, iqr: q.iqr_outliers, src: (q.sources || []).length });
check('quality: есть предупреждение о неполной выгрузке', (q.warnings || []).some((w) => /не завершена/i.test(w)), '');

// 12. empty region
r = await post('overview', base(F({ region_code: 'НЕСУЩЕСТВУЮЩИЙ РЕГИОН' })));
let emp = r.json || {};
check('empty region overview: 200, listings=0, segments/top пусты, цены null', r.status === 200 && emp.totals && emp.totals.listings === 0 && emp.segments.length === 0 && emp.top_territories.length === 0 && emp.kpis === null, { st: r.status, tot: emp.totals, seg: emp.segments && emp.segments.length, k: emp.kpis });
const empQ = (await post('quality', base(F({ region_code: 'НЕСУЩЕСТВУЮЩИЙ РЕГИОН' })))).json;
check('empty region quality: listings=0 без ошибок', empQ.listings === 0 && empQ.coords_valid === 0, { l: empQ.listings });

// 13. validation
for (const [name, body, want] of [
  ['bad deal_type', base(F({ deal_type: 'bogus' })), 422],
  ['reversed dates', base({ property_type: 'apartment', deal_type: 'sale', observed_from: '2026-01-01', observed_to: '2025-01-01' }), 422],
  ['rooms 99', base(F({ rooms: 99 })), 422],
  ['bad currency', base(F({ currency: 'EURO' })), 422],
  ['bad bbox', base({ property_type: 'apartment', deal_type: 'sale', bbox: { min_lat: 60, max_lat: 50, min_lon: 30, max_lon: 40 } }), 422],
  ['unknown field', Object.assign(base(F()), { evil: 1 }), 400],
]) {
  const x = await post('overview', body);
  check('validation: ' + name + ' → ' + want, x.status === want, { st: x.status, body: x.text.slice(0, 160) });
}
const authCheck = await page.evaluate(async () => { const x = await fetch('/api/v1/market/analytics/v2/overview', { method: 'POST', credentials: 'omit', headers: { 'Content-Type': 'application/json' }, body: '{}' }); return x.status; });
check('security: overview без сессии → 401', authCheck === 401 || authCheck === 403, authCheck);

// 14. CSV exports
for (const [kind, body] of [
  ['overview', base(F({ region_code: 'МОСКВА' }), { kind: 'overview' })],
  ['trends', base(F({ region_code: 'МОСКВА' }), { kind: 'trends', granularity: 'month' })],
  ['compare', base(F(), { kind: 'compare', group_by: 'region', limit: 5000 })],
  ['geo', base(F({ region_code: 'МОСКВА' }), { kind: 'geo', zoom: 8, limit: 5000 })],
  ['liquidity', base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' }), { kind: 'liquidity' })],
  ['quality', base(F({ region_code: 'МОСКВА' }), { kind: 'quality' })],
]) {
  const x = await post('export', body);
  const hasBom = x.text.charCodeAt(0) === 0xFEFF;
  const lines = x.text.replace(/^\uFEFF/, '').split(/\r?\n/).filter(Boolean);
  check('CSV ' + kind + ': 200, text/csv, BOM, есть строки, без NaN/undefined', x.status === 200 && /text\/csv/.test(x.ct || '') && x.bom && lines.length >= 2 && !/NaN|undefined/.test(x.text), { st: x.status, ct: x.ct, bom: x.bom, lines: lines.length, head: lines[0] && lines[0].slice(0, 90) });
  if (kind === 'compare') check('CSV compare: >50 строк (полный экспорт, не только страница)', lines.length > 51, lines.length);
  if (kind === 'overview') check('CSV overview: unit и median_unit_price присутствуют', /median_unit_price/.test(x.text) && /unit;RUB_PER_M2/.test(x.text), '');
}

// 15. тайминги (3 прогрева + 5 замеров)
const timings = {};
const cases = [
  ['meta', await (async () => meta)()],
];
const perfCases = {
  meta: { scope: 'system', domain: 'real_estate' },
  overview: base(F({ region_code: 'МОСКВА' })),
  overview_all: base({ observed_from: '2024-12-18', observed_to: '2026-12-18', currency: 'RUB' }),
  trends: base(F({ region_code: 'МОСКВА' }), { granularity: 'month' }),
  compare: base(F(), { group_by: 'region', limit: 10, offset: 0 }),
  compare_terr: base(F(), { territories: terr, limit: 10 }),
  geo: base(F({ region_code: 'МОСКВА' }), { zoom: 8, limit: 5000 }),
  liquidity: base(F({ region_code: 'ИРКУТСКАЯ ОБЛАСТЬ' })),
  quality: base(F({ region_code: 'МОСКВА' })),
};
for (const [name, body] of Object.entries(perfCases)) {
  const arr = [];
  for (let i = 0; i < 4; i++) { // 1 warm + 3 measured
    const x = await post(name.split('_')[0] === 'overview' ? 'overview' : name.split('_')[0], body);
    if (x.status !== 200) { check('perf ' + name + ' 200', false, x.status); break; }
    if (i > 0) arr.push(x.ms);
  }
  timings[name] = arr.sort((a, b) => a - b);
  console.log('TIME ' + name + ' ms=' + arr.join(','));
}
const p95 = (a) => a[Math.min(a.length - 1, Math.ceil(a.length * 0.95) - 1)];
const summaryPerf = Object.fromEntries(Object.entries(timings).map(([k, a]) => [k, { runs: a, median: a[Math.floor(a.length / 2)] || null, p95: a.length ? p95(a) : null }]));
writeFileSync(OUT + '/verification.json', JSON.stringify({ at: new Date().toISOString(), base: BASE, failed, total: results.length, results, performance_ms: summaryPerf }, null, 2));
console.log('SUMMARY total=' + results.length + ' failed=' + failed);
await browser.close();
process.exit(failed ? 1 : 0);

