/* =====================================================================
   Market analytics v2 — pure helpers for the UI.

   Plain ES5/ES2019, no JSX, checked by apps/web/tools/check-syntax.cjs.
   Contract source of truth: docs/architecture/ANALYTICS_V2_API.md.
   Attached as window.AnalyticsCore.
   ===================================================================== */
(function () {
  'use strict';

  var SCOPE = 'system';
  var DOMAIN = 'real_estate';
  var API_PREFIX = '/market/analytics/v2';
  var PAGE_SIZE = 10;
  var COMPARE_INITIAL_LIMIT = 100;
  var COMPARE_EXPORT_LIMIT = 5000;
  var GEO_LIMIT = 5000;
  var GEO_ZOOM_MIN = 5;
  var GEO_ZOOM_MAX = 12;
  var GEO_ZOOM_DEFAULT = 7;
  var DEFAULT_PERIOD = '24';
  var MAX_COMPARE_TERRITORIES = 4;

  var TABS = [
    { value: 'overview', label: 'Обзор рынка', icon: 'bar-chart-3' },
    { value: 'geo', label: 'Геоаналитика', icon: 'map' },
    { value: 'trends', label: 'Динамика цен', icon: 'trending-up' },
    { value: 'compare', label: 'Сравнение территорий', icon: 'git-compare' },
    { value: 'liquidity', label: 'Ликвидность', icon: 'activity' },
    { value: 'quality', label: 'Качество данных', icon: 'shield-check' }
  ];
  var TAB_VALUES = TABS.map(function (item) { return item.value; });

  var DEFAULT_FILTERS = {
    property_type: 'apartment',
    deal_type: 'sale',
    market_segment: '',
    region_code: '',
    city: '',
    district: '',
    source_code: '',
    is_active: '',
    period: DEFAULT_PERIOD,
    currency: 'RUB'
  };
  var FILTER_KEYS = Object.keys(DEFAULT_FILTERS);

  var CURRENCY_SYMBOLS = { RUB: '₽', USD: '$', EUR: '€', KZT: '₸', BYN: 'Br' };
  var CURRENCY_OPTIONS = [
    { value: 'RUB', label: 'RUB — российский рубль' },
    { value: 'USD', label: 'USD — доллар США' },
    { value: 'EUR', label: 'EUR — евро' },
    { value: 'KZT', label: 'KZT — тенге' },
    { value: 'BYN', label: 'BYN — белорусский рубль' }
  ];

  var FALLBACKS = {
    property_types: [
      { value: 'apartment', label: 'Квартира' },
      { value: 'room', label: 'Комната' },
      { value: 'house', label: 'Дом' },
      { value: 'land', label: 'Земля' },
      { value: 'garage', label: 'Гараж' },
      { value: 'commercial', label: 'Коммерческая недвижимость' },
      { value: 'parking', label: 'Паркинг' },
      { value: 'other', label: 'Другое' }
    ],
    deal_types: [
      { value: 'sale', label: 'Продажа' },
      { value: 'rent_long', label: 'Долгосрочная аренда' },
      { value: 'rent_daily', label: 'Посуточная аренда' }
    ],
    market_segments: [
      { value: 'new', label: 'Новостройки' },
      { value: 'secondary', label: 'Вторичный рынок' },
      { value: 'unknown', label: 'Сегмент не определён' }
    ],
    is_active: [
      { value: 'active', label: 'Актуальные' },
      { value: 'inactive', label: 'Неактуальные' }
    ],
    periods: [
      { value: '12', label: '12 месяцев' },
      { value: '24', label: '24 месяца' },
      { value: '36', label: '36 месяцев' },
      { value: '60', label: '60 месяцев' },
      { value: '', label: 'Всё время' }
    ],
    currencies: CURRENCY_OPTIONS,
    sources: [
      { value: 'avito', label: 'Avito' },
      { value: 'cian', label: 'Циан' },
      { value: 'domclick', label: 'Домклик' },
      { value: 'yandex_realty', label: 'Яндекс Недвижимость' }
    ]
  };

  var LABEL_MAPS = {
    property_type: {
      apartment: 'Квартира', room: 'Комната', house: 'Дом', land: 'Земля',
      garage: 'Гараж', commercial: 'Коммерческая недвижимость', other: 'Другое',
      parking: 'Паркинг'
    },
    deal_type: {
      sale: 'Продажа', rent_long: 'Долгосрочная аренда', rent_daily: 'Посуточная аренда'
    },
    market_segment: {
      new: 'Новостройки', secondary: 'Вторичный рынок', unknown: 'Сегмент не определён'
    },
    is_active: { active: 'Актуальные', inactive: 'Неактуальные' },
    period: { '12': '12 месяцев', '24': '24 месяца', '36': '36 месяцев', '60': '60 месяцев', '': 'Всё время' }
  };

  /* Source codes returned by meta may come from feed/ADS datasets without a
     label (e.g. "ads:cian"). The backend/contract may add labels later; these
     are only friendly fallbacks when meta does not provide one. */
  var SOURCE_LABELS = {
    avito: 'Avito',
    cian: 'Циан',
    domclick: 'Домклик',
    yandex_realty: 'Яндекс Недвижимость',
    manual: 'Ручной ввод',
    ads: 'ADS',
    domofond: 'Домофонд',
    mirkvartir: 'Мир квартир'
  };

  function sourceCodeLabel(code) {
    var raw = str(code);
    if (!raw) return '';
    var ads = /^ads:(.+)$/i.exec(raw);
    var base = ads ? ads[1] : raw;
    var label = SOURCE_LABELS[base.toLowerCase()] || SOURCE_LABELS[raw.toLowerCase()] || null;
    if (label) return ads ? label + ' (ADS)' : label;
    return raw;
  }

  function withKnownLabels(options, kind) {
    return (options || []).map(function (item) {
      var label = item.label;
      var value = String(item.value);
      if (kind === 'source_code') {
        if (!label || label === value) label = sourceCodeLabel(value);
      } else if ((!label || label === value) && LABEL_MAPS[kind] && LABEL_MAPS[kind][value]) {
        label = LABEL_MAPS[kind][value];
      }
      return { value: item.value, label: label || value, count: item.count };
    });
  }

  function has(obj, key) {
    return Object.prototype.hasOwnProperty.call(obj || {}, key);
  }

  function str(value) {
    return value == null ? '' : String(value);
  }

  function num(value) {
    if (value == null || value === '') return null;
    var n = typeof value === 'number' ? value : Number(value);
    return isFinite(n) ? n : null;
  }

  function clamp(value, min, max) {
    return Math.min(Math.max(value, min), max);
  }

  function unique(list) {
    var seen = {};
    var out = [];
    (list || []).forEach(function (item) {
      var key = String(item);
      if (seen[key]) return;
      seen[key] = true;
      out.push(item);
    });
    return out;
  }

  /* ------------------------------------------------------------------ */
  /* Dates / period                                                     */
  /* ------------------------------------------------------------------ */

  function pad2(value) { return String(value).padStart(2, '0'); }

  function todayLocal() {
    var now = new Date();
    return now.getFullYear() + '-' + pad2(now.getMonth() + 1) + '-' + pad2(now.getDate());
  }

  function datePart(value) {
    if (!value) return null;
    var text = String(value).trim();
    var match = /^(\d{4})-(\d{2})-(\d{2})/.exec(text);
    if (match) {
      var y = Number(match[1]);
      var m = Number(match[2]);
      var d = Number(match[3]);
      var check = new Date(Date.UTC(y, m - 1, d));
      if (check.getUTCFullYear() === y && check.getUTCMonth() === m - 1 && check.getUTCDate() === d) {
        return match[1] + '-' + match[2] + '-' + match[3];
      }
      return null;
    }
    var parsed = new Date(value);
    if (isNaN(parsed.getTime())) return null;
    return parsed.getFullYear() + '-' + pad2(parsed.getMonth() + 1) + '-' + pad2(parsed.getDate());
  }

  function shiftMonths(dateStr, months) {
    var parts = String(dateStr || '').split('-');
    if (parts.length !== 3) return null;
    var year = Number(parts[0]);
    var month = Number(parts[1]) - 1;
    var day = Number(parts[2]);
    if (!isFinite(year) || !isFinite(month) || !isFinite(day)) return null;
    var target = new Date(Date.UTC(year, month + months, 1));
    var lastDay = new Date(Date.UTC(target.getUTCFullYear(), target.getUTCMonth() + 1, 0)).getUTCDate();
    return target.getUTCFullYear() + '-' + pad2(target.getUTCMonth() + 1) + '-' + pad2(Math.min(day, lastDay));
  }

  function metaAnchor(meta) {
    var m = meta || {};
    var anchor = datePart(m.date_max) || datePart(m.latest_observed_at) || todayLocal();
    return {
      anchor: anchor,
      date_min: datePart(m.date_min),
      date_max: datePart(m.date_max),
      latest_observed_at: m.latest_observed_at || null,
      today: todayLocal()
    };
  }

  function observedRange(period, anchorDate) {
    var p = str(period);
    if (p === '') return { from: null, to: null };
    if (['12', '24', '36', '60'].indexOf(p) === -1) return { from: null, to: null };
    var to = datePart(anchorDate) || todayLocal();
    var from = shiftMonths(to, -Number(p));
    return { from: from, to: to };
  }

  function parsePeriod(value) {
    var text = str(value);
    if (text === '') return '';
    return ['12', '24', '36', '60'].indexOf(text) !== -1 ? text : DEFAULT_PERIOD;
  }

  function fmtDate(value) {
    if (value == null || value === '') return '—';
    var text = String(value);
    var d = null;
    if (/^\d{4}-\d{2}-\d{2}$/.test(text)) {
      var parts = text.split('-');
      d = new Date(Number(parts[0]), Number(parts[1]) - 1, Number(parts[2]));
    } else {
      d = new Date(value);
    }
    if (!d || isNaN(d.getTime())) return '—';
    return new Intl.DateTimeFormat('ru-RU', { day: '2-digit', month: '2-digit', year: 'numeric' }).format(d);
  }

  function fmtDateTime(value) {
    if (value == null || value === '') return '—';
    var d = new Date(value);
    if (isNaN(d.getTime())) return '—';
    return new Intl.DateTimeFormat('ru-RU', {
      day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit'
    }).format(d);
  }

  function fmtDateNoData(value) {
    if (value == null || value === '') return 'нет данных';
    var formatted = fmtDate(value);
    return formatted === '—' ? 'нет данных' : formatted;
  }

  function fmtDateTimeNoData(value) {
    if (value == null || value === '') return 'нет данных';
    var formatted = fmtDateTime(value);
    return formatted === '—' ? 'нет данных' : formatted;
  }

  /* ------------------------------------------------------------------ */
  /* Formatting                                                         */
  /* ------------------------------------------------------------------ */

  function fmtInt(value) {
    var n = num(value);
    if (n === null) return '—';
    return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 0 }).format(n);
  }

  function fmtIntNoData(value) {
    var n = num(value);
    if (n === null) return 'нет данных';
    return fmtInt(n);
  }

  function fmtNumber(value, digits) {
    var n = num(value);
    if (n === null) return '—';
    return new Intl.NumberFormat('ru-RU', {
      maximumFractionDigits: digits == null ? 2 : digits
    }).format(n);
  }

  function fmtCompact(value) {
    var n = num(value);
    if (n === null) return '—';
    try {
      return new Intl.NumberFormat('ru-RU', {
        notation: 'compact', maximumFractionDigits: 1
      }).format(n);
    } catch (error) {
      return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 0 }).format(n);
    }
  }

  function currencySymbol(currency) {
    var code = str(currency).toUpperCase();
    return CURRENCY_SYMBOLS[code] || code;
  }

  function fmtPrice(value, currency) {
    var n = num(value);
    if (n === null) return '—';
    var digits = Math.abs(n) >= 100 ? 0 : 2;
    var text = fmtNumber(n, digits);
    var symbol = currencySymbol(currency);
    return symbol ? text + '\u00A0' + symbol : text;
  }

  function unitLabelFor(unit, currency) {
    var code = str(unit);
    if (!code) return '';
    var parts = code.split('_PER_');
    if (parts.length === 2) {
      /* The response currency is authoritative when it is present; a unit
         code such as RUB_PER_M2 is only a fallback for the symbol. */
      var cur = currency || parts[0] || '';
      var symbol = currencySymbol(cur);
      var suffix = { M2: 'м²', SOTKA: 'сотка', MONTH: 'мес', DAY: 'сутки' }[parts[1]] || parts[1].toLowerCase();
      return (symbol || cur) + '/' + suffix;
    }
    return code;
  }

  function fmtUnit(value, unit, currency, apiLabel) {
    var n = num(value);
    if (n === null) return '—';
    var label = apiLabel || unitLabelFor(unit, currency);
    var digits = Math.abs(n) >= 100 ? 0 : 2;
    var text = fmtNumber(n, digits);
    return label ? text + '\u00A0' + label : text;
  }

  /* The response `unit_label` from the backend describes RUB_* unit codes.
     If a non-RUB currency is filtered, prefer a symbol derived from the
     response currency; for RUB (and unknown units with a human label) keep
     the server-provided label. */
  function responseUnitLabel(data) {
    var d = data || {};
    var computed = unitLabelFor(d.unit, d.currency || '');
    if (d.unit_label && (!computed || computed === d.unit)) return String(d.unit_label);
    return computed || (d.unit_label ? String(d.unit_label) : '');
  }

  function fmtPercent(value, digits) {
    var n = num(value);
    if (n === null) return '—';
    return new Intl.NumberFormat('ru-RU', {
      maximumFractionDigits: digits == null ? 1 : digits
    }).format(n) + '%';
  }

  function fmtPercentNoData(value, digits) {
    if (num(value) === null) return 'нет данных';
    return fmtPercent(value, digits);
  }

  /* Backend v2 computes price_changed_share / price_cut_share as percentages
     (count / listings * 100). Use the value as a percentage; the contract
     does not spell out the unit, so this is noted in the hand-off notes. */
  function shareToPercent(value) {
    return num(value);
  }

  function fmtShare(value) {
    var pct = shareToPercent(value);
    if (pct === null) return '—';
    return fmtPercent(pct, 1);
  }

  function fmtCountOrNoData(value) {
    var n = num(value);
    if (n === null) return 'нет данных';
    return fmtInt(n);
  }

  function plural(count, one, few, many) {
    var n = Math.abs(Number(count) || 0);
    var mod10 = n % 10;
    var mod100 = n % 100;
    if (mod10 === 1 && mod100 !== 11) return one;
    if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) return few;
    return many;
  }

  function fmtDateTimeOr(value, fallback) {
    var text = fmtDateTime(value);
    return text === '—' ? (fallback || 'нет данных') : text;
  }

  /* ------------------------------------------------------------------ */
  /* Query <-> view state                                               */
  /* ------------------------------------------------------------------ */

  function normalizeTab(value) {
    return TAB_VALUES.indexOf(value) !== -1 ? value : 'overview';
  }

  function normalizeGranularity(value) {
    return ['month', 'quarter', 'year'].indexOf(value) !== -1 ? value : 'month';
  }

  function normalizeMetric(value) {
    return value === 'price' ? 'price' : 'unit';
  }

  function normalizeCompareGroup(value) {
    return ['region', 'city', 'district'].indexOf(value) !== -1 ? value : 'region';
  }

  function normalizeZoom(value) {
    var n = parseInt(value, 10);
    if (!isFinite(n)) return GEO_ZOOM_DEFAULT;
    return clamp(n, GEO_ZOOM_MIN, GEO_ZOOM_MAX);
  }

  function normalizeBbox(raw) {
    if (!raw || typeof raw !== 'object') return null;
    var minLat = num(raw.min_lat);
    var minLon = num(raw.min_lon);
    var maxLat = num(raw.max_lat);
    var maxLon = num(raw.max_lon);
    if (minLat === null || minLon === null || maxLat === null || maxLon === null) return null;
    if (minLat < -90 || maxLat > 90 || minLon < -180 || maxLon > 180) return null;
    if (!(minLat < maxLat)) return null;
    if (!(minLon < maxLon)) return null;
    return { min_lat: minLat, min_lon: minLon, max_lat: maxLat, max_lon: maxLon };
  }

  function parseBboxParam(value) {
    if (!value) return null;
    var parts = String(value).split(',');
    if (parts.length !== 4) return null;
    return normalizeBbox({ min_lat: parts[0], min_lon: parts[1], max_lat: parts[2], max_lon: parts[3] });
  }

  function roundCoord(value, digits) {
    var factor = Math.pow(10, digits == null ? 5 : digits);
    return Math.round(Number(value) * factor) / factor;
  }

  function cleanBbox(bbox) {
    var normalized = normalizeBbox(bbox);
    if (!normalized) return null;
    return {
      min_lat: roundCoord(normalized.min_lat, 6),
      min_lon: roundCoord(normalized.min_lon, 6),
      max_lat: roundCoord(normalized.max_lat, 6),
      max_lon: roundCoord(normalized.max_lon, 6)
    };
  }

  function formatBboxParam(bbox) {
    var b = cleanBbox(bbox);
    if (!b) return '';
    return [b.min_lat, b.min_lon, b.max_lat, b.max_lon].join(',');
  }

  function formatBboxText(bbox) {
    var b = cleanBbox(bbox);
    if (!b) return '';
    return 'широта ' + b.min_lat.toFixed(4) + '…' + b.max_lat.toFixed(4) +
      ', долгота ' + b.min_lon.toFixed(4) + '…' + b.max_lon.toFixed(4);
  }

  function cleanTerritory(raw) {
    if (!raw || typeof raw !== 'object') return null;
    var region = str(raw.region_code).trim().slice(0, 160);
    var city = str(raw.city).trim().slice(0, 160);
    var district = str(raw.district).trim().slice(0, 160);
    if (!region && !city && !district) return null;
    var label = str(raw.label).trim().slice(0, 240);
    if (!label) {
      label = [region, city, district].filter(function (x, i, arr) { return x && arr.indexOf(x) === i; }).join(' · ');
    }
    return { label: label, region_code: region, city: city, district: district };
  }

  function territoryKey(t) {
    if (!t) return '';
    return [str(t.region_code), str(t.city), str(t.district)].join('|');
  }

  function parseTerritories(value) {
    if (!value) return [];
    var raw = value;
    if (typeof raw === 'string') {
      try { raw = JSON.parse(raw); } catch (error) { return []; }
    }
    if (!Array.isArray(raw)) return [];
    var seen = {};
    var out = [];
    for (var i = 0; i < raw.length && out.length < MAX_COMPARE_TERRITORIES; i += 1) {
      var t = cleanTerritory(raw[i]);
      if (!t) continue;
      var key = territoryKey(t);
      if (seen[key]) continue;
      seen[key] = true;
      out.push(t);
    }
    return out;
  }

  function parseFilters(query) {
    var q = query || {};
    function pick(key) {
      if (!has(q, key)) return DEFAULT_FILTERS[key];
      if (q[key] == null) return '';
      return String(q[key]);
    }
    var out = {
      property_type: pick('property_type'),
      deal_type: pick('deal_type'),
      market_segment: pick('market_segment'),
      region_code: pick('region_code'),
      city: pick('city'),
      district: pick('district'),
      source_code: pick('source_code'),
      is_active: pick('is_active'),
      period: parsePeriod(pick('period')),
      currency: pick('currency')
    };
    if (['sale', 'rent_long', 'rent_daily', ''].indexOf(out.deal_type) === -1) out.deal_type = DEFAULT_FILTERS.deal_type;
    if (['new', 'secondary', 'unknown', ''].indexOf(out.market_segment) === -1) out.market_segment = '';
    if (['active', 'inactive', ''].indexOf(out.is_active) === -1) out.is_active = '';
    if (!out.currency) out.currency = DEFAULT_FILTERS.currency;
    return out;
  }

  function parseView(query) {
    var q = query || {};
    return {
      tab: normalizeTab(q.tab),
      filters: parseFilters(q),
      granularity: normalizeGranularity(q.granularity),
      metric: normalizeMetric(q.metric),
      geoZoom: normalizeZoom(q.geo_zoom),
      geoBbox: parseBboxParam(q.geo_bbox),
      compareMode: q.cmp_mode === 'territories' ? 'territories' : 'group',
      compareGroup: normalizeCompareGroup(q.cmp_group),
      compareTerritories: parseTerritories(q.cmp_territories)
    };
  }

  function buildQuery(state) {
    var s = state || {};
    var filters = s.filters || DEFAULT_FILTERS;
    var q = { tab: normalizeTab(s.tab) };
    FILTER_KEYS.forEach(function (key) {
      var value = has(filters, key) ? filters[key] : DEFAULT_FILTERS[key];
      if (value == null) value = '';
      if (String(value) !== String(DEFAULT_FILTERS[key])) q[key] = String(value);
    });
    if (s.granularity && s.granularity !== 'month') q.granularity = normalizeGranularity(s.granularity);
    if (s.metric && s.metric !== 'unit') q.metric = normalizeMetric(s.metric);
    if (num(s.geoZoom) !== null && Number(s.geoZoom) !== GEO_ZOOM_DEFAULT) q.geo_zoom = String(normalizeZoom(s.geoZoom));
    var bbox = cleanBbox(s.geoBbox);
    if (bbox) q.geo_bbox = formatBboxParam(bbox);
    if (s.compareMode === 'territories') q.cmp_mode = 'territories';
    if (s.compareGroup && s.compareGroup !== 'region') q.cmp_group = normalizeCompareGroup(s.compareGroup);
    var territories = parseTerritories(s.compareTerritories);
    if (territories.length) q.cmp_territories = JSON.stringify(territories);
    return q;
  }

  function queryString(query) {
    return Object.keys(query || {}).map(function (key) {
      return encodeURIComponent(key) + '=' + encodeURIComponent(query[key] == null ? '' : query[key]);
    }).join('&');
  }

  function buildHash(state) {
    var qs = queryString(buildQuery(state));
    return '/analytics' + (qs ? '?' + qs : '');
  }

  function isComparableFilters(filters) {
    var f = filters || {};
    return !!f.property_type && ['sale', 'rent_long', 'rent_daily'].indexOf(f.deal_type) !== -1;
  }

  /* ------------------------------------------------------------------ */
  /* Options from meta + safe fallbacks                                 */
  /* ------------------------------------------------------------------ */

  function normalizeOptionList(list, valueField, labelField) {
    if (!Array.isArray(list)) return [];
    var seen = {};
    var out = [];
    list.forEach(function (item) {
      if (item == null) return;
      var value = '';
      var label = '';
      var count = null;
      if (typeof item === 'string' || typeof item === 'number') {
        value = String(item);
        label = value;
      } else {
        value = item[valueField] != null ? String(item[valueField]) : (item.value != null ? String(item.value) : '');
        label = item[labelField] != null ? String(item[labelField]) : (item.label != null ? String(item.label) : value);
        count = num(item.count);
      }
      value = value.trim();
      if (!value || seen[value]) return;
      seen[value] = true;
      out.push({ value: value, label: label || value, count: count });
    });
    return out;
  }

  function optionLabel(options, value, fallback) {
    for (var i = 0; i < (options || []).length; i += 1) {
      if (String(options[i].value) === String(value)) return options[i].label;
    }
    return fallback == null ? str(value) : fallback;
  }

  function ensureOption(options, value, label) {
    var list = (options || []).slice();
    if (value == null || value === '') return list;
    var exists = list.some(function (item) { return String(item.value) === String(value); });
    if (!exists) list.push({ value: String(value), label: label || String(value), count: null });
    return list;
  }

  function labelFor(kind, value, meta) {
    var v = str(value);
    if (kind === 'region_code') {
      if (!v) return 'Все регионы';
      var regions = normalizeOptionList(meta && meta.regions, 'region_code', 'label');
      return optionLabel(regions, v, v);
    }
    if (kind === 'city') return v || 'Все города';
    if (kind === 'district') return v || 'Все районы';
    if (kind === 'source_code') {
      if (!v) return 'Все источники';
      var sources = normalizeOptionList(meta && meta.sources, 'source_code', 'label');
      var found = optionLabel(sources, v, v);
      return !found || found === v ? sourceCodeLabel(v) : found;
    }
    if (kind === 'currency') return v || 'RUB';
    if (LABEL_MAPS[kind]) return LABEL_MAPS[kind][v] || v || 'Все';
    return v || '—';
  }

  function buildFilterOptions(meta, dependentMeta, dependentIsCurrent, filters, cityMeta) {
    var root = meta || {};
    var f = filters || DEFAULT_FILTERS;
    var dep = dependentIsCurrent ? dependentMeta : null;

    var regions = normalizeOptionList(root.regions, 'region_code', 'label');
    var rootCities = normalizeOptionList(root.cities, 'city', 'label');
    var rootDistricts = normalizeOptionList(root.districts, 'district', 'label');

    var cities;
    if (cityMeta && Array.isArray(cityMeta.cities)) {
      /* A region-level meta request keeps the whole city list available while
         a city is selected; the region+city request only narrows districts. */
      cities = normalizeOptionList(cityMeta.cities, 'city', 'label');
    } else if (dep && Array.isArray(dep.cities) && (!f.city || dep.cities.length > 1 || !rootCities.length)) {
      cities = normalizeOptionList(dep.cities, 'city', 'label');
    } else {
      cities = rootCities;
    }
    var districts = dep && Array.isArray(dep.districts) ? normalizeOptionList(dep.districts, 'district', 'label') : rootDistricts;
    if (root === null || meta == null) {
      cities = [];
      districts = [];
    }

    var propertyTypes = withKnownLabels(normalizeOptionList(root.property_types, 'value', 'label'), 'property_type');
    if (!propertyTypes.length && meta == null) propertyTypes = FALLBACKS.property_types.slice();
    /* meta.deal_types is grouped by deal_bucket and may include
       rent_unknown/unknown; those values are not accepted by the v2 filter
       (only sale / rent_long / rent_daily are). Keep the filter UI valid. */
    var dealTypes = withKnownLabels(normalizeOptionList(root.deal_types, 'value', 'label'), 'deal_type')
      .filter(function (item) { return ['sale', 'rent_long', 'rent_daily'].indexOf(item.value) !== -1; });
    if (!dealTypes.length && meta == null) dealTypes = FALLBACKS.deal_types.slice();
    var segments = withKnownLabels(normalizeOptionList(root.market_segments, 'value', 'label'), 'market_segment')
      .filter(function (item) { return ['new', 'secondary', 'unknown'].indexOf(item.value) !== -1; });
    if (!segments.length && meta == null) segments = FALLBACKS.market_segments.slice();
    var sources = withKnownLabels(normalizeOptionList(root.sources, 'source_code', 'label'), 'source_code');
    if (!sources.length && meta == null) sources = FALLBACKS.sources.slice();

    var currencies = [];
    if (Array.isArray(root.currencies) && root.currencies.length) {
      currencies = normalizeOptionList(root.currencies, 'value', 'label');
    } else {
      /* The meta contract exposes only a default `currency`, not a list.
         Keep the UI filter usable with fallback constants; the default/meta
         currency goes first. */
      currencies = FALLBACKS.currencies.slice();
      if (root.currency) {
        var metaCurrency = String(root.currency);
        var knownCurrency = null;
        for (var ci = 0; ci < currencies.length; ci += 1) {
          if (currencies[ci].value === metaCurrency) { knownCurrency = currencies[ci]; break; }
        }
        currencies = [knownCurrency || { value: metaCurrency, label: metaCurrency }].concat(
          currencies.filter(function (item) { return item.value !== metaCurrency; })
        );
      }
    }
    if (!currencies.length) currencies = FALLBACKS.currencies.slice();
    currencies = ensureOption(currencies, f.currency, f.currency);

    var periods = FALLBACKS.periods.map(function (item) { return { value: item.value, label: item.label, count: null }; });

    return {
      regions: [{ value: '', label: 'Все регионы', count: null }].concat(ensureOption(regions, f.region_code, f.region_code)),
      cities: [{ value: '', label: 'Все города', count: null }].concat(ensureOption(cities, f.city, f.city)),
      districts: [{ value: '', label: 'Все районы', count: null }].concat(ensureOption(districts, f.district, f.district)),
      property_types: [{ value: '', label: 'Все типы объектов', count: null }].concat(ensureOption(propertyTypes, f.property_type, labelFor('property_type', f.property_type, meta))),
      deal_types: [{ value: '', label: 'Все типы сделок', count: null }].concat(ensureOption(dealTypes, f.deal_type, labelFor('deal_type', f.deal_type, meta))),
      market_segments: [{ value: '', label: 'Все сегменты', count: null }].concat(ensureOption(segments, f.market_segment, labelFor('market_segment', f.market_segment, meta))),
      sources: [{ value: '', label: 'Все источники', count: null }].concat(ensureOption(sources, f.source_code, f.source_code)),
      is_active: [{ value: '', label: 'Все объявления', count: null }].concat(FALLBACKS.is_active),
      periods: periods,
      currencies: currencies
    };
  }

  function filterSummary(filters, meta, anchor) {
    var f = filters || DEFAULT_FILTERS;
    var parts = [
      labelFor('property_type', f.property_type, meta),
      labelFor('deal_type', f.deal_type, meta)
    ];
    if (f.market_segment) parts.push(labelFor('market_segment', f.market_segment, meta));
    if (f.region_code) parts.push(labelFor('region_code', f.region_code, meta));
    if (f.city) parts.push(f.city);
    if (f.district) parts.push(f.district);
    if (f.source_code) parts.push(labelFor('source_code', f.source_code, meta));
    if (f.is_active) parts.push(labelFor('is_active', f.is_active, meta));
    parts = unique(parts);
    var p = f.period === '' ? 'всё время' : (f.period + ' мес.');
    var range = observedRange(f.period, anchor || todayLocal());
    if (range.from && range.to) p += ' (' + fmtDate(range.from) + '–' + fmtDate(range.to) + ')';
    parts.push(p);
    if (f.currency) parts.push(f.currency);
    return parts.join(' · ');
  }

  /* ------------------------------------------------------------------ */
  /* Request builders                                                   */
  /* ------------------------------------------------------------------ */

  function buildMetaRequest(regionCode, city) {
    var filters = {};
    if (regionCode) filters.region_code = str(regionCode);
    if (city) filters.city = str(city);
    return { scope: SCOPE, domain: DOMAIN, filters: filters };
  }

  function cleanBaseFilters(filters, meta) {
    var f = filters || {};
    var out = {};
    ['property_type', 'deal_type', 'market_segment', 'region_code', 'city', 'district', 'source_code', 'is_active'].forEach(function (key) {
      if (f[key] != null && String(f[key]) !== '') out[key] = String(f[key]);
    });
    if (f.currency) out.currency = String(f.currency);
    var anchor = metaAnchor(meta).anchor;
    var range = observedRange(f.period, anchor);
    if (range.from && range.to) {
      out.observed_from = range.from;
      out.observed_to = range.to;
    }
    return out;
  }

  function buildBaseRequest(filters, meta, bbox) {
    var clean = cleanBaseFilters(filters, meta);
    var b = cleanBbox(bbox);
    if (b) clean.bbox = b;
    return {
      scope: SCOPE,
      domain: DOMAIN,
      filters: clean,
      as_of: metaAnchor(meta).anchor
    };
  }

  function compareBase(filters, meta, view) {
    var v = view || {};
    var base = buildBaseRequest(filters, meta);
    if (v.compareMode === 'territories') {
      var territories = parseTerritories(v.compareTerritories);
      if (!territories.length) return null;
      return Object.assign({}, base, { territories: territories });
    }
    return Object.assign({}, base, { group_by: normalizeCompareGroup(v.compareGroup) });
  }

  function buildTabRequest(kind, filters, meta, view, options) {
    var v = view || {};
    var opts = options || {};
    if (kind === 'meta') {
      return { endpoint: 'meta', body: buildMetaRequest(filters && filters.region_code, filters && filters.city), skip: false };
    }
    if (kind === 'compare') {
      var base = compareBase(filters, meta, v);
      if (!base) return { endpoint: 'compare', body: null, skip: true, reason: 'no-territories' };
      if (v.compareMode === 'group') {
        var page = Math.max(1, parseInt(opts.page, 10) || 1);
        if (page > 1) {
          base = Object.assign({}, base, { limit: PAGE_SIZE, offset: (page - 1) * PAGE_SIZE });
        } else {
          base = Object.assign({}, base, { limit: COMPARE_INITIAL_LIMIT });
        }
      }
      return { endpoint: 'compare', body: base, skip: false };
    }
    if (kind === 'geo') {
      var geo = buildBaseRequest(filters, meta, v.geoBbox);
      var bbox = cleanBbox(v.geoBbox);
      var geoBody = Object.assign({}, geo, { zoom: normalizeZoom(v.geoZoom), limit: GEO_LIMIT });
      if (bbox) geoBody.bbox = bbox;
      return { endpoint: 'geo', body: geoBody, skip: false };
    }
    if (kind === 'trends') {
      var trendsBody = Object.assign({}, buildBaseRequest(filters, meta), {
        granularity: normalizeGranularity(v.granularity)
      });
      return { endpoint: 'trends', body: trendsBody, skip: false };
    }
    if (kind === 'overview' || kind === 'liquidity' || kind === 'quality') {
      return { endpoint: kind, body: buildBaseRequest(filters, meta), skip: false };
    }
    return { endpoint: normalizeTab(kind), body: buildBaseRequest(filters, meta), skip: false };
  }

  function buildExportBody(kind, filters, meta, view) {
    var v = view || {};
    var k = normalizeTab(kind);
    if (k === 'compare') {
      var base = compareBase(filters, meta, v);
      if (base && (v.compareMode === 'group' || !base.territories)) {
        base = Object.assign({}, base, { limit: COMPARE_EXPORT_LIMIT });
      }
      if (!base) {
        /* Export is disabled for an empty compare selection; keep a valid
           group_by fallback for programmatic callers. */
        base = Object.assign({}, buildBaseRequest(filters, meta), {
          group_by: normalizeCompareGroup(v.compareGroup),
          limit: COMPARE_EXPORT_LIMIT
        });
      }
      return base;
    }
    var plan = buildTabRequest(k, filters, meta, v, { page: 1 });
    return plan.body || {};
  }

  function comparePaging(data) {
    if (!data) return { server: false, total: null, hasMore: null };
    var nested = data.pagination && typeof data.pagination === 'object' ? data.pagination : {};
    var totalRaw = data.total != null ? data.total : nested.total;
    var hasMoreRaw = data.has_more != null ? data.has_more : nested.has_more;
    var total = num(totalRaw);
    var hasMore = hasMoreRaw == null ? null : !!hasMoreRaw;
    return {
      server: total != null || hasMore != null,
      total: total,
      hasMore: hasMore
    };
  }

  /* ------------------------------------------------------------------ */
  /* Chart math                                                         */
  /* ------------------------------------------------------------------ */

  function niceDomain(values, targetTicks) {
    var nums = (values || []).map(num).filter(function (v) { return v !== null; });
    if (!nums.length) return null;
    var min = Math.min.apply(null, nums);
    var max = Math.max.apply(null, nums);
    if (min === max) {
      var pad = Math.max(Math.abs(min) * 0.05, 1);
      min -= pad;
      max += pad;
    }
    var ticksWanted = targetTicks || 4;
    var rawStep = (max - min) / ticksWanted;
    if (!(rawStep > 0)) rawStep = 1;
    var magnitude = Math.pow(10, Math.floor(Math.log(rawStep) / Math.LN10));
    var normalized = rawStep / magnitude;
    var niceNorm = normalized <= 1 ? 1 : normalized <= 2 ? 2 : normalized <= 2.5 ? 2.5 : normalized <= 5 ? 5 : 10;
    var step = niceNorm * magnitude;
    var niceMin = Math.floor(min / step) * step;
    var niceMax = Math.ceil(max / step) * step;
    if (niceMin === niceMax) niceMax = niceMin + step;
    var ticks = [];
    var safety = 0;
    for (var v = niceMin; v <= niceMax + step * 1e-6 && safety < 30; v += step, safety += 1) {
      ticks.push(Math.round(v * 1e9) / 1e9);
    }
    return { min: niceMin, max: niceMax, ticks: ticks, step: step };
  }

  function shortPeriod(label, granularity) {
    var text = str(label || '');
    var m;
    if (granularity === 'quarter') {
      m = /^(\d{4})[-–\s]?Q([1-4])$/i.exec(text);
      if (m) return m[2] + ' кв. ' + m[1].slice(2);
    }
    m = /^(\d{4})-(\d{2})(?:-\d{2})?/.exec(text);
    if (m) {
      var month = Number(m[2]);
      if (month >= 1 && month <= 12) {
        var names = ['янв', 'фев', 'мар', 'апр', 'май', 'июн', 'июл', 'авг', 'сен', 'окт', 'ноя', 'дек'];
        if (granularity === 'year') return m[1];
        return names[month - 1] + ' ' + m[1].slice(2);
      }
    }
    if (/^\d{4}$/.test(text)) return text;
    return text.length > 9 ? text.slice(0, 8) + '…' : text;
  }

  /* Picks evenly-spaced indices including the first and the last one. */
  function pickLabelIndices(count, maxLabels) {
    if (count <= 0) return [];
    var max = Math.max(2, maxLabels || 6);
    if (count <= max) {
      var all = [];
      for (var i = 0; i < count; i += 1) all.push(i);
      return all;
    }
    var set = {};
    for (var j = 0; j < max; j += 1) {
      set[Math.round(j * (count - 1) / (max - 1))] = true;
    }
    return Object.keys(set).map(Number).sort(function (a, b) { return a - b; });
  }

  /* ------------------------------------------------------------------ */
  /* Warnings / misc                                                    */
  /* ------------------------------------------------------------------ */

  function warningText(w) {
    if (w == null) return '';
    if (typeof w === 'string') return w.trim();
    if (typeof w === 'number' || typeof w === 'boolean') return String(w);
    if (typeof w === 'object') {
      var text = w.message || w.text || w.detail || w.title || w.code;
      if (text) return String(text).trim();
      try { return JSON.stringify(w); } catch (error) { return ''; }
    }
    return '';
  }

  function normalizeWarnings(value) {
    if (!value) return [];
    var list = Array.isArray(value) ? value : [value];
    var out = [];
    var seen = {};
    list.forEach(function (item) {
      var text = warningText(item);
      if (!text || seen[text]) return;
      seen[text] = true;
      out.push(text);
    });
    return out;
  }

  function countValue(value) {
    if (value == null || value === '') return null;
    if (typeof value === 'number') return isFinite(value) ? value : null;
    if (typeof value === 'string') {
      var n = Number(value);
      return isFinite(n) ? n : null;
    }
    if (typeof value === 'object') {
      var keys = ['count', 'value', 'total', 'listings', 'n'];
      for (var i = 0; i < keys.length; i += 1) {
        if (value[keys[i]] != null) {
          var n2 = Number(value[keys[i]]);
          if (isFinite(n2)) return n2;
        }
      }
    }
    return null;
  }

  function isBackfillWarning(text) {
    return /backfill|бэкфилл|неполн|незаверш|не заверш|заполнен|incomplete/i.test(str(text));
  }

  window.AnalyticsCore = {
    SCOPE: SCOPE,
    DOMAIN: DOMAIN,
    API_PREFIX: API_PREFIX,
    TABS: TABS,
    TAB_VALUES: TAB_VALUES,
    DEFAULT_FILTERS: DEFAULT_FILTERS,
    DEFAULT_PERIOD: DEFAULT_PERIOD,
    PAGE_SIZE: PAGE_SIZE,
    COMPARE_INITIAL_LIMIT: COMPARE_INITIAL_LIMIT,
    COMPARE_EXPORT_LIMIT: COMPARE_EXPORT_LIMIT,
    GEO_LIMIT: GEO_LIMIT,
    GEO_ZOOM_MIN: GEO_ZOOM_MIN,
    GEO_ZOOM_MAX: GEO_ZOOM_MAX,
    GEO_ZOOM_DEFAULT: GEO_ZOOM_DEFAULT,
    MAX_COMPARE_TERRITORIES: MAX_COMPARE_TERRITORIES,
    FALLBACKS: FALLBACKS,
    LABEL_MAPS: LABEL_MAPS,
    CURRENCY_SYMBOLS: CURRENCY_SYMBOLS,
    num: num,
    str: str,
    clamp: clamp,
    unique: unique,
    datePart: datePart,
    shiftMonths: shiftMonths,
    metaAnchor: metaAnchor,
    observedRange: observedRange,
    fmtDate: fmtDate,
    fmtDateTime: fmtDateTime,
    fmtDateNoData: fmtDateNoData,
    fmtDateTimeNoData: fmtDateTimeNoData,
    fmtInt: fmtInt,
    fmtIntNoData: fmtIntNoData,
    fmtNumber: fmtNumber,
    fmtCompact: fmtCompact,
    fmtPrice: fmtPrice,
    fmtUnit: fmtUnit,
    responseUnitLabel: responseUnitLabel,
    fmtPercent: fmtPercent,
    fmtPercentNoData: fmtPercentNoData,
    fmtShare: fmtShare,
    shareToPercent: shareToPercent,
    fmtCountOrNoData: fmtCountOrNoData,
    plural: plural,
    currencySymbol: currencySymbol,
    unitLabelFor: unitLabelFor,
    normalizeTab: normalizeTab,
    normalizeGranularity: normalizeGranularity,
    normalizeMetric: normalizeMetric,
    normalizeCompareGroup: normalizeCompareGroup,
    normalizeZoom: normalizeZoom,
    normalizeBbox: normalizeBbox,
    cleanBbox: cleanBbox,
    parseBboxParam: parseBboxParam,
    formatBboxParam: formatBboxParam,
    formatBboxText: formatBboxText,
    cleanTerritory: cleanTerritory,
    territoryKey: territoryKey,
    parseTerritories: parseTerritories,
    parseFilters: parseFilters,
    parseView: parseView,
    buildQuery: buildQuery,
    queryString: queryString,
    buildHash: buildHash,
    isComparableFilters: isComparableFilters,
    normalizeOptionList: normalizeOptionList,
    sourceCodeLabel: sourceCodeLabel,
    optionLabel: optionLabel,
    ensureOption: ensureOption,
    labelFor: labelFor,
    buildFilterOptions: buildFilterOptions,
    filterSummary: filterSummary,
    buildMetaRequest: buildMetaRequest,
    cleanBaseFilters: cleanBaseFilters,
    buildBaseRequest: buildBaseRequest,
    compareBase: compareBase,
    buildTabRequest: buildTabRequest,
    buildExportBody: buildExportBody,
    comparePaging: comparePaging,
    niceDomain: niceDomain,
    shortPeriod: shortPeriod,
    pickLabelIndices: pickLabelIndices,
    warningText: warningText,
    normalizeWarnings: normalizeWarnings,
    countValue: countValue,
    isBackfillWarning: isBackfillWarning
  };
})();
