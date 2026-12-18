/* =====================================================================
   Ocenka Platform — pure helpers for the "Поиск аналогов" screen.
   Plain ES2019, no build step. Attached to window.SearchUtils.

   Everything here is deterministic and side-effect free except the small
   localStorage/sessionStorage wrappers (which never throw and never store
   anything sensitive). The screen calls these helpers; contract-shaped
   knowledge about POST /market/search, /market/search/map and
   /projects/{id}/comparables/from-object lives here so it can be tested
   and kept in one place.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;

  /* ------------------------------------------------------------------ */
  /* Constants                                                          */
  /* ------------------------------------------------------------------ */

  var DOMAIN = 'real_estate';
  var SCOPE = 'system';
  var LOW_SCORE_THRESHOLD = 0.5;

  var PROPERTY_TYPES = [
    { value: 'apartment', label: 'Квартира' },
    { value: 'house', label: 'Жилой дом' },
    { value: 'land', label: 'Земельный участок' },
    { value: 'commercial', label: 'Коммерческая недвижимость' },
    { value: 'room', label: 'Комната' },
    { value: 'garage', label: 'Гараж' },
    { value: 'parking', label: 'Машиноместо' },
    { value: 'other', label: 'Другое' },
    { value: 'unknown', label: 'Категория не указана' }
  ];

  var ASSET_KIND_TO_PROPERTY_TYPE = {
    apartment: 'apartment',
    residential_house: 'house',
    house: 'house',
    land: 'land',
    commercial: 'commercial',
    room: 'room',
    garage: 'garage',
    parking: 'parking',
    other: 'other'
  };

  var DEAL_TYPES = [
    { value: 'sale', label: 'Продажа' },
    { value: 'rent', label: 'Аренда' }
  ];

  var SOURCE_OPTIONS = [
    { value: '', label: 'Любой источник' },
    { value: 'ads:avito', label: 'Avito' },
    { value: 'ads:cian', label: 'ЦИАН' },
    { value: 'ads:youla', label: 'Юла' },
    { value: 'ads:yandex_realty', label: 'Яндекс Недвижимость' },
    { value: 'ads:domclick', label: 'Домклик' },
    { value: 'ads:sob', label: 'SOB' }
  ];

  var SOURCE_LABELS = {
    'ads:avito': 'Avito',
    'ads:cian': 'ЦИАН',
    'ads:youla': 'Юла',
    'ads:yandex_realty': 'Яндекс Недвижимость',
    'ads:domclick': 'Домклик',
    'ads:sob': 'SOB',
    manual: 'Ручной ввод',
    market: 'Рынок'
  };

  /* wall_material в БД — свободный текст; известные значения по данным market. */
  var WALL_OPTIONS = [
    'Кирпичный', 'Панельный', 'Монолитный', 'Монолитно-кирпичный', 'Брус', 'Бревно',
    'Деревянный', 'Блочный', 'Пеноблоки', 'Ж/б панели', 'Сэндвич-панели', 'Кирпич',
    'Сталинский', 'Экспериментальные материалы', 'Металл', 'Неизвестный'
  ];

  var MARKET_SEGMENTS = [
    { value: '', label: 'Любой' },
    { value: 'new', label: 'Новостройка' },
    { value: 'secondary', label: 'Вторичка' },
    { value: 'unknown', label: 'Не определён' },
    { value: 'not_applicable', label: 'Не применимо' }
  ];

  var CURRENCY_OPTIONS = [
    { value: '', label: 'Любая валюта' },
    { value: 'RUB', label: '₽ RUB' },
    { value: 'USD', label: '$ USD' },
    { value: 'EUR', label: '€ EUR' }
  ];

  var REGION_SUGGESTIONS = [
    'ИРКУТСКАЯ ОБЛАСТЬ', 'МОСКВА', 'МОСКОВСКАЯ ОБЛАСТЬ', 'САНКТ-ПЕТЕРБУРГ',
    'НОВОСИБИРСКАЯ ОБЛАСТЬ', 'КРАСНОДАРСКИЙ КРАЙ', 'СВЕРДЛОВСКАЯ ОБЛАСТЬ',
    'РЕСПУБЛИКА ТАТАРСТАН', 'РОСТОВСКАЯ ОБЛАСТЬ', 'ЧЕЛЯБИНСКАЯ ОБЛАСТЬ'
  ];

  /* Server sort values (wf-market-search: первый элемент массива). */
  var SORT_OPTIONS = [
    { value: 'score_desc', label: 'По сходству (сначала лучшие)', short: 'Сходство ↓', field: 'score', needsSubject: true },
    { value: 'observed_at_desc', label: 'Дата наблюдения: сначала новые', short: 'Дата ↓', field: 'observed_at', dir: 'desc' },
    { value: 'observed_at_asc', label: 'Дата наблюдения: сначала старые', short: 'Дата ↑', field: 'observed_at', dir: 'asc' },
    { value: 'price_asc', label: 'Цена: сначала дешёвые', short: 'Цена ↑', field: 'price', dir: 'asc' },
    { value: 'price_desc', label: 'Цена: сначала дорогие', short: 'Цена ↓', field: 'price', dir: 'desc' },
    { value: 'price_per_m2_asc', label: 'Цена за м²: сначала дешёвые', short: 'Цена/м² ↑', field: 'price_per_m2', dir: 'asc' },
    { value: 'price_per_m2_desc', label: 'Цена за м²: сначала дорогие', short: 'Цена/м² ↓', field: 'price_per_m2', dir: 'desc' },
    { value: 'area_asc', label: 'Площадь: сначала меньшие', short: 'Площадь ↑', field: 'area_m2', dir: 'asc' },
    { value: 'area_desc', label: 'Площадь: сначала большие', short: 'Площадь ↓', field: 'area_m2', dir: 'desc' },
    { value: 'distance_asc', label: 'Расстояние: сначала ближние', short: 'Расстояние ↑', field: 'distance_m', needsSubject: true },
    { value: 'relevance', label: 'По релевантности (алгоритм)', short: 'Релевантность', debug: true }
  ];

  var DEFAULT_SORT = 'score_desc';

  /* Список колонок таблицы. object/actions/select — фиксированные. */
  var COLUMN_DEFS = [
    { key: 'address', label: 'Адрес', defaultVisible: true },
    { key: 'price', label: 'Цена', defaultVisible: true, numeric: true, sortField: 'price' },
    { key: 'price_per_m2', label: 'Цена за м²', defaultVisible: true, numeric: true, sortField: 'price_per_m2' },
    { key: 'area_m2', label: 'Площадь', defaultVisible: true, numeric: true, sortField: 'area_m2' },
    { key: 'rooms', label: 'Комнат', defaultVisible: true },
    { key: 'floor', label: 'Этаж', defaultVisible: true },
    { key: 'floors_total', label: 'Этажность', defaultVisible: false },
    { key: 'year_built', label: 'Год', defaultVisible: false },
    { key: 'wall_material', label: 'Стены', defaultVisible: false },
    { key: 'condition', label: 'Состояние', defaultVisible: false },
    { key: 'district', label: 'Район', defaultVisible: false },
    { key: 'source', label: 'Источник', defaultVisible: false },
    { key: 'observed_at', label: 'Дата', defaultVisible: true },
    { key: 'distance_m', label: 'Расстояние', defaultVisible: false },
    { key: 'score', label: 'Сходство', defaultVisible: true, numeric: true, sortField: 'score' },
    { key: 'status', label: 'Статус', defaultVisible: true },
    { key: 'quality', label: 'Качество и флаги', defaultVisible: false }
  ];

  var DEFAULT_COLUMNS = COLUMN_DEFS.filter(function (c) { return c.defaultVisible; }).map(function (c) { return c.key; });

  var ALL_KEYS = [
    'property_type', 'deal_type', 'region_code', 'city', 'district',
    'address', 'metro', 'lat', 'lon', 'radius_km',
    'lat_min', 'lat_max', 'lon_min', 'lon_max',
    'price_min', 'price_max', 'price_per_m2_min', 'price_per_m2_max', 'price_deviation_pct',
    'area_min', 'area_max', 'area_living_min', 'area_living_max', 'area_kitchen_min', 'area_kitchen_max',
    'rooms_min', 'rooms_max', 'floor_min', 'floor_max', 'floors_total_min', 'floors_total_max',
    'wall_material', 'market_segment',
    'published_from', 'published_to', 'observed_from', 'observed_to',
    'source_code', 'currency', 'only_active',
    'has_coords', 'area_valid', 'quality_min', 'has_anomalies', 'has_price_cut', 'min_score'
  ];
  var KNOWN_KEYS = {};
  ALL_KEYS.forEach(function (k) { KNOWN_KEYS[k] = true; });

  var BOOL_KEYS = ['only_active', 'has_coords', 'area_valid', 'has_anomalies', 'has_price_cut'];
  var DATE_KEYS = ['published_from', 'published_to', 'observed_from', 'observed_to'];
  var INT_KEYS = ['rooms_min', 'rooms_max', 'floor_min', 'floor_max', 'floors_total_min', 'floors_total_max', 'quality_min'];
  var DECIMAL_KEYS = ['price_min', 'price_max', 'price_per_m2_min', 'price_per_m2_max', 'area_min', 'area_max', 'area_living_min', 'area_living_max', 'area_kitchen_min', 'area_kitchen_max'];
  var FLOAT_KEYS = ['price_deviation_pct', 'min_score', 'lat', 'lon', 'radius_km', 'lat_min', 'lat_max', 'lon_min', 'lon_max'];
  var STRING_KEYS = ['property_type', 'deal_type', 'region_code', 'city', 'district', 'address', 'metro', 'wall_material', 'market_segment', 'source_code', 'currency'];

  var BOOL_SET = toSet(BOOL_KEYS);
  var INT_SET = toSet(INT_KEYS);
  var DATE_SET = toSet(DATE_KEYS);

  var FIELD_LABELS = {
    property_type: 'Категория', deal_type: 'Сделка', region_code: 'Регион', city: 'Город', district: 'Район',
    address: 'Адрес / улица', metro: 'Метро', lat: 'Широта центра', lon: 'Долгота центра', radius_km: 'Радиус, км',
    lat_min: 'Широта мин.', lat_max: 'Широта макс.', lon_min: 'Долгота мин.', lon_max: 'Долгота макс.',
    price_min: 'Цена от', price_max: 'Цена до', price_per_m2_min: 'Цена за м² от', price_per_m2_max: 'Цена за м² до',
    price_deviation_pct: 'Отклонение цены, %', area_min: 'Площадь от', area_max: 'Площадь до',
    area_living_min: 'Жилая площадь от', area_living_max: 'Жилая площадь до',
    area_kitchen_min: 'Площадь кухни от', area_kitchen_max: 'Площадь кухни до',
    rooms_min: 'Комнат от', rooms_max: 'Комнат до', floor_min: 'Этаж от', floor_max: 'Этаж до',
    floors_total_min: 'Этажность от', floors_total_max: 'Этажность до',
    wall_material: 'Тип дома / стены', market_segment: 'Сегмент рынка',
    published_from: 'Публикация с', published_to: 'Публикация по',
    observed_from: 'Наблюдение с', observed_to: 'Наблюдение по',
    source_code: 'Источник', currency: 'Валюта', only_active: 'Только активные',
    has_coords: 'Только с координатами', area_valid: 'Только с корректной площадью',
    quality_min: 'Качество не ниже', has_anomalies: 'Только с аномалиями', has_price_cut: 'Только со снижением цены',
    min_score: 'Минимальное сходство'
  };

  var CRITERIA_LABELS = {
    type: 'Тип объекта', area: 'Площадь', distance: 'Расстояние', geo: 'География', rooms: 'Комнаты',
    recency: 'Давность', price: 'Цена', floor: 'Этаж', floors_total: 'Этажность', year: 'Год постройки',
    building: 'Дом', condition: 'Состояние', completeness: 'Полнота данных', market: 'Рынок',
    price_per_m2: 'Цена за м²', area_living: 'Жилая площадь', area_kitchen: 'Площадь кухни',
    wall: 'Стены', seller: 'Продавец', photos: 'Фотографии'
  };

  var COMP_STATUS_META = {
    proposed: { label: 'Предложен', tone: 'neutral' },
    approved: { label: 'Утверждён', tone: 'success' },
    rejected: { label: 'Отклонён', tone: 'danger' },
    selected: { label: 'Выбран', tone: 'info' },
    unapproved: { label: 'Снят с утверждения', tone: 'neutral' },
    excluded: { label: 'Исключён', tone: 'neutral' },
    not_used: { label: 'Не используется', tone: 'neutral' },
    conflict: { label: 'Конфликт', tone: 'warning' }
  };

  var QUALITY_FLAG_LABELS = {
    price_anomaly: 'Аномальная цена',
    price_per_m2_anomaly: 'Аномальная цена за м²',
    area_anomaly: 'Аномальная площадь',
    area_out_of_range: 'Площадь вне диапазона',
    invalid_area: 'Некорректная площадь',
    invalid_rooms: 'Некорректная комнатность',
    rooms_anomaly: 'Аномальная комнатность',
    land_area_unit_converted: 'Площадь участка пересчитана из соток',
    missing_coords: 'Нет координат',
    missing_address: 'Нет адреса',
    suspicious_price: 'Подозрительная цена'
  };

  var ANOMALY_FLAG_RE = /anomaly|out_of_range|invalid|suspicious/i;

  var MAP_H3_AREA_KM2 = { 0: 4250540, 1: 607220, 2: 86745, 3: 12393, 4: 1770, 5: 252.9, 6: 36.1, 7: 5.16, 8: 0.737, 9: 0.105 };

  /* ------------------------------------------------------------------ */
  /* Small utilities                                                    */
  /* ------------------------------------------------------------------ */

  function toSet(list) {
    var out = {};
    (list || []).forEach(function (item) { out[item] = true; });
    return out;
  }

  function has(obj, key) {
    return Object.prototype.hasOwnProperty.call(obj || {}, key);
  }

  function isNonEmpty(value) {
    if (value == null) return false;
    if (typeof value === 'boolean') return true;
    if (typeof value === 'number') return isFinite(value);
    return String(value).trim() !== '';
  }

  function toNumber(value) {
    if (value == null || value === '') return null;
    if (typeof value === 'number') return isFinite(value) ? value : null;
    var text = String(value).trim().replace(/\s+/g, '').replace(',', '.');
    if (!text) return null;
    var num = Number(text);
    return isFinite(num) ? num : null;
  }

  function toInt(value) {
    var num = toNumber(value);
    if (num == null) return null;
    return Math.round(num);
  }

  function trimStr(value) {
    if (value == null) return '';
    return String(value).trim();
  }

  function humanize(value) {
    if (value == null || value === '') return '';
    var text = String(value).replace(/[_.]+/g, ' ').trim();
    if (!text) return '';
    return text.charAt(0).toUpperCase() + text.slice(1);
  }

  function plural(count, one, few, many) {
    if (U && typeof U.plural === 'function') return U.plural(count, one, few, many);
    return many;
  }

  function safeUrl(value) {
    if (!value) return '';
    if (U && typeof U.safeExternalUrl === 'function') return U.safeExternalUrl(value);
    return '';
  }

  function propertyTypeLabel(value) {
    var found = null;
    PROPERTY_TYPES.forEach(function (item) { if (item.value === value) found = item; });
    return found ? found.label : (value ? humanize(value) : '—');
  }

  function dealTypeLabel(value) {
    var found = null;
    DEAL_TYPES.forEach(function (item) { if (item.value === value) found = item; });
    return found ? found.label : (value ? humanize(value) : '—');
  }

  function sourceLabel(value) {
    if (!value) return '—';
    var key = String(value);
    if (SOURCE_LABELS[key]) return SOURCE_LABELS[key];
    if (key.indexOf('ads:') === 0) {
      var tail = key.slice(4);
      return tail.charAt(0).toUpperCase() + tail.slice(1);
    }
    return humanize(key);
  }

  function flagLabel(flag) {
    if (!flag) return '';
    if (QUALITY_FLAG_LABELS[flag]) return QUALITY_FLAG_LABELS[flag];
    return humanize(String(flag).replace(/^ads[_:]/i, ''));
  }

  function isAnomalyFlag(flag) {
    return ANOMALY_FLAG_RE.test(String(flag || ''));
  }

  function statusMeta(status) {
    if (!status) return { key: '', label: 'Не в аналогах', tone: 'outline' };
    var meta = COMP_STATUS_META[status];
    if (meta) return { key: status, label: meta.label, tone: meta.tone };
    return { key: status, label: (U && U.REVIEW_STATUS && U.REVIEW_STATUS[status]) || humanize(status), tone: 'neutral' };
  }

  function sortOption(value) {
    var found = null;
    SORT_OPTIONS.forEach(function (item) { if (item.value === value) found = item; });
    return found;
  }

  function normalizeSort(value) {
    return sortOption(value) ? value : DEFAULT_SORT;
  }

  function sortLabel(value) {
    var found = sortOption(normalizeSort(value));
    return found ? found.label : String(value || '');
  }

  /* ------------------------------------------------------------------ */
  /* Formatting                                                         */
  /* ------------------------------------------------------------------ */

  function fmtNum(value, digits) {
    if (value == null || value === '') return '—';
    var num = toNumber(value);
    if (num == null) return '—';
    if (U && typeof U.fmtNumber === 'function') return U.fmtNumber(num, digits == null ? 2 : digits);
    return String(num);
  }

  function fmtMoney(value, currency) {
    if (value == null || value === '') return '—';
    var num = toNumber(value);
    if (num == null) return '—';
    if (U && typeof U.fmtMoney === 'function') return U.fmtMoney(num, currency || undefined);
    return fmtNum(num, 2) + (currency ? ' ' + currency : '');
  }

  function fmtArea(value) {
    if (value == null || value === '') return '—';
    var num = toNumber(value);
    if (num == null) return '—';
    return fmtNum(num, 2) + '\u00A0м²';
  }

  function fmtRooms(value) {
    if (value == null || value === '') return '—';
    var num = toNumber(value);
    if (num == null) return '—';
    if (num === 0) return 'Студия';
    return String(num) + '\u00A0' + plural(num, 'комната', 'комнаты', 'комнат');
  }

  function fmtFloor(floor, floorsTotal) {
    var f = toNumber(floor);
    var t = toNumber(floorsTotal);
    if (f == null && t == null) return '—';
    if (f == null) return t == null ? '—' : '? / ' + t + ' эт.';
    if (t == null) return f + ' эт.';
    return f + ' / ' + t + ' эт.';
  }

  function fmtDistance(meters) {
    var num = toNumber(meters);
    if (num == null) return '—';
    if (num < 1000) return Math.round(num) + '\u00A0м';
    if (num < 10000) return fmtNum(num / 1000, 2) + '\u00A0км';
    return fmtNum(num / 1000, 1) + '\u00A0км';
  }

  function fmtScorePct(score) {
    var num = toNumber(score);
    if (num == null) return '—';
    var pct = num <= 1.0000001 ? num * 100 : num;
    return Math.round(pct) + '%';
  }

  function fmtDate(value) {
    if (!value) return '—';
    if (U && typeof U.fmtDate === 'function') return U.fmtDate(value);
    return String(value).slice(0, 10);
  }

  function fmtDateTime(value) {
    if (!value) return '—';
    if (U && typeof U.fmtDateTime === 'function') return U.fmtDateTime(value);
    return String(value).slice(0, 16).replace('T', ' ');
  }

  function scoreNumber(score) {
    var num = toNumber(score);
    if (num == null) return null;
    return num > 1.0000001 ? num / 100 : num;
  }

  /* ------------------------------------------------------------------ */
  /* Explanation / warnings                                             */
  /* ------------------------------------------------------------------ */

  function explanationComponents(explanation) {
    if (!explanation || typeof explanation !== 'object') return [];
    if (!Array.isArray(explanation.components)) return [];
    return explanation.components.filter(function (item) { return item && typeof item === 'object'; });
  }

  /* Top contributing criteria that actually participated in the score. */
  function explanationTop(explanation, limit) {
    var list = explanationComponents(explanation).filter(function (c) {
      if (c.available === false) return false;
      var contribution = toNumber(c.contribution);
      var value = toNumber(c.value);
      return (contribution != null && contribution > 0) || (value != null && value > 0);
    });
    list.sort(function (a, b) {
      var ca = toNumber(a.contribution);
      var cb = toNumber(b.contribution);
      if (ca == null) ca = toNumber(a.value) || 0;
      if (cb == null) cb = toNumber(b.value) || 0;
      return cb - ca;
    });
    return list.slice(0, limit == null ? 3 : limit).map(function (c) {
      var value = toNumber(c.value);
      return {
        name: String(c.name || ''),
        label: CRITERIA_LABELS[c.name] || humanize(c.name),
        pct: value == null ? null : Math.round(Math.max(0, Math.min(1, value)) * 100),
        contribution: toNumber(c.contribution),
        detail: c.detail ? String(c.detail) : '',
        available: c.available !== false
      };
    });
  }

  function explanationAll(explanation) {
    return explanationComponents(explanation).map(function (c) {
      var value = toNumber(c.value);
      return {
        name: String(c.name || ''),
        label: CRITERIA_LABELS[c.name] || humanize(c.name),
        pct: value == null ? null : Math.round(Math.max(0, Math.min(1, value)) * 100),
        contribution: toNumber(c.contribution),
        weight: toNumber(c.weight),
        detail: c.detail ? String(c.detail) : '',
        available: c.available !== false
      };
    });
  }

  function flagsOf(hit) {
    return Array.isArray(hit && hit.quality_flags) ? hit.quality_flags.filter(Boolean).map(String) : [];
  }

  /*
     Warnings do not hide a hit. They explain why a result may be a weak
     analogue: low similarity, a category different from the valuation
     object, or market quality flags.
  */
  function warningsForHit(hit, ctx) {
    var out = [];
    if (!hit) return out;
    var c = ctx || {};
    var wanted = c.propertyType || '';
    if (wanted && hit.property_type && hit.property_type !== wanted) {
      out.push({ code: 'type_mismatch', text: 'Категория не совпадает: ' + propertyTypeLabel(hit.property_type) + ' вместо «' + propertyTypeLabel(wanted) + '»' });
    }
    var score = scoreNumber(hit.score);
    if (score != null && score < (c.threshold == null ? LOW_SCORE_THRESHOLD : c.threshold)) {
      out.push({ code: 'low_score', text: 'Низкое сходство — ' + Math.round(score * 100) + '%. Проверьте объяснение и характеристики.' });
    }
    var flags = flagsOf(hit);
    var anomalies = flags.filter(isAnomalyFlag);
    if (anomalies.length) {
      out.push({ code: 'anomaly', text: 'Аномалии в данных: ' + anomalies.map(flagLabel).join(', ') });
    }
    return out;
  }

  /* ------------------------------------------------------------------ */
  /* Asset -> auto defaults                                             */
  /* ------------------------------------------------------------------ */

  function assetAttributes(asset) {
    var attrs = asset && asset.attributes;
    var out = {};
    if (!attrs) return out;
    if (Array.isArray(attrs)) {
      attrs.forEach(function (item) {
        if (item && item.key != null) out[String(item.key).toLowerCase()] = item.value != null ? item.value : item.value_text;
      });
    } else if (typeof attrs === 'object') {
      Object.keys(attrs).forEach(function (key) { out[String(key).toLowerCase()] = attrs[key]; });
    }
    return out;
  }

  function firstDefined() {
    for (var i = 0; i < arguments.length; i += 1) {
      if (arguments[i] != null && arguments[i] !== '') return arguments[i];
    }
    return null;
  }

  function attrPick(attrs, names) {
    for (var i = 0; i < names.length; i += 1) {
      var key = String(names[i]).toLowerCase();
      if (attrs[key] != null && attrs[key] !== '') return attrs[key];
    }
    return null;
  }

  /* Normalizes an asset response item into the handful of facts the screen
     needs. Never invents values: missing facts stay null. */
  function assetInfo(asset) {
    if (!asset) return null;
    var attrs = assetAttributes(asset);
    var rawKind = trimStr(asset.kind);
    var propertyType = ASSET_KIND_TO_PROPERTY_TYPE[rawKind] || (rawKind || '');
    var area = toNumber(firstDefined(asset.area_m2, attrPick(attrs, ['area_m2', 'площадь', 'общая площадь'])));
    var roomsRaw = firstDefined(asset.rooms, attrPick(attrs, ['rooms', 'комнатность', 'комнаты', 'число комнат']));
    var rooms = roomsRaw == null || roomsRaw === '' ? null : toInt(String(roomsRaw).replace(/[^\d-]/g, ''));
    var lat = toNumber(firstDefined(asset.lat, attrPick(attrs, ['lat', 'широта'])));
    var lon = toNumber(firstDefined(asset.lon, attrPick(attrs, ['lon', 'долгота'])));
    var region = trimStr(firstDefined(asset.region, attrPick(attrs, ['region', 'регион'])));
    var city = trimStr(firstDefined(asset.city, attrPick(attrs, ['city', 'город'])));
    var district = trimStr(firstDefined(asset.district, attrPick(attrs, ['district', 'район'])));
    var address = trimStr(firstDefined(asset.address, attrPick(attrs, ['address', 'адрес'])));
    var floor = toNumber(firstDefined(asset.floor, attrPick(attrs, ['floor', 'этаж'])));
    var floorsTotal = toNumber(firstDefined(asset.floors_total, asset.floors, attrPick(attrs, ['floors_total', 'этажность'])));
    var yearBuilt = toNumber(firstDefined(asset.year_built, attrPick(attrs, ['year_built', 'год постройки'])));
    var walls = trimStr(firstDefined(asset.walls, asset.wall_material, attrPick(attrs, ['walls', 'стены', 'материал стен'])));
    var condition = trimStr(firstDefined(asset.condition, attrPick(attrs, ['condition', 'состояние'])));
    return {
      propertyType: propertyType,
      areaM2: area,
      rooms: rooms != null && isFinite(rooms) ? rooms : null,
      lat: lat,
      lon: lon,
      hasCoords: lat != null && lon != null,
      region: region,
      regionCode: region ? region.toUpperCase() : '',
      city: city,
      district: district,
      address: address,
      floor: floor,
      floorsTotal: floorsTotal,
      yearBuilt: yearBuilt,
      walls: walls,
      condition: condition
    };
  }

  function roundArea(value, digits) {
    var factor = Math.pow(10, digits == null ? 2 : digits);
    return Math.round(value * factor) / factor;
  }

  /*
     Auto filters for the valuation object: category, sale, geography,
     area ±20% (the lead's agreed corridor), rooms when known, coordinates
     when known, plus the subject for explainable scoring.
     If the asset has no usable data the result is empty and the screen must
     ask the user to choose filters instead of running a heavy unfiltered search.
  */
  function assetDefaults(asset) {
    var info = assetInfo(asset);
    var values = {};
    if (!info) return { values: values, asset: null, hasDefaults: false };
    if (info.propertyType) values.property_type = info.propertyType;
    values.deal_type = 'sale';
    if (info.regionCode) values.region_code = info.regionCode;
    if (info.city) values.city = info.city;
    if (info.district) values.district = info.district;
    if (info.areaM2 != null && info.areaM2 > 0) {
      var low = Math.max(0, info.areaM2 * 0.8);
      var high = info.areaM2 * 1.2;
      values.area_min = String(roundArea(low, low < 10 ? 2 : 0));
      values.area_max = String(roundArea(high, high < 10 ? 2 : 0));
    }
    if (info.rooms != null) {
      values.rooms_min = String(info.rooms);
      values.rooms_max = String(info.rooms);
    }
    if (info.hasCoords) {
      values.lat = String(info.lat);
      values.lon = String(info.lon);
    }
    var usable = !!(values.property_type || values.region_code || values.city || values.area_min || values.area_max || values.lat != null);
    return { values: values, asset: info, hasDefaults: usable };
  }

  function hasAnyFilter(values) {
    if (!values) return false;
    for (var i = 0; i < ALL_KEYS.length; i += 1) {
      if (isNonEmpty(values[ALL_KEYS[i]])) return true;
    }
    return false;
  }

  /* ------------------------------------------------------------------ */
  /* Applicability of fields by property_type                           */
  /* ------------------------------------------------------------------ */

  function roomsApplicable(values) {
    var pt = values && values.property_type;
    return !pt || (pt !== 'land' && pt !== 'garage' && pt !== 'parking');
  }

  function buildingApplicable(values) {
    var pt = values && values.property_type;
    return !pt || pt !== 'land';
  }

  function marketSegmentApplicable(values) {
    var pt = values && values.property_type;
    return !pt || ['apartment', 'house', 'room', 'other', 'unknown'].indexOf(pt) !== -1;
  }

  function residentialExtrasApplicable(values) {
    var pt = values && values.property_type;
    return !pt || ['apartment', 'house', 'room'].indexOf(pt) !== -1;
  }

  function hiddenFieldsFor(values) {
    var hidden = {};
    if (!roomsApplicable(values)) { hidden.rooms_min = true; hidden.rooms_max = true; }
    if (!buildingApplicable(values)) {
      hidden.floor_min = true; hidden.floor_max = true;
      hidden.floors_total_min = true; hidden.floors_total_max = true;
      hidden.wall_material = true;
    }
    if (!marketSegmentApplicable(values)) hidden.market_segment = true;
    if (!residentialExtrasApplicable(values)) {
      hidden.area_living_min = true; hidden.area_living_max = true;
      hidden.area_kitchen_min = true; hidden.area_kitchen_max = true;
    }
    return hidden;
  }

  /* Removes fields that have no meaning for the chosen property_type. */
  function pruneValues(values) {
    var src = values || {};
    var hidden = hiddenFieldsFor(src);
    var out = {};
    Object.keys(src).forEach(function (key) {
      if (hidden[key]) return;
      if (!KNOWN_KEYS[key]) return; /* allowlist: never forward unknown filter keys */
      if (key === 'radius_km') {
        if (isNonEmpty(src[key])) out[key] = src[key];
        return;
      }
      if (BOOL_SET[key]) {
        if (src[key] === true) out[key] = true;
        return;
      }
      if (!isNonEmpty(src[key])) return;
      out[key] = typeof src[key] === 'string' ? src[key].trim() : src[key];
    });
    return out;
  }

  /* Normalizes string form values: trims, replaces decimal commas, drops
     empty fields and false booleans. Does not validate ranges. */
  function normalizeValues(values) {
    var out = {};
    var src = values || {};
    ALL_KEYS.forEach(function (key) {
      var value = src[key];
      if (BOOL_SET[key]) {
        if (value === true) out[key] = true;
        return;
      }
      if (value == null) return;
      if (typeof value === 'number') {
        if (isFinite(value)) out[key] = String(value);
        return;
      }
      var text = String(value).trim();
      if (!text) return;
      if (DECIMAL_KEYS.indexOf(key) !== -1 || FLOAT_KEYS.indexOf(key) !== -1) text = text.replace(/\s+/g, '').replace(',', '.');
      if (key === 'region_code') text = text.toUpperCase();
      out[key] = text;
    });
    return out;
  }

  function valueKey(value) {
    if (value === true) return '1';
    return String(value);
  }

  function sortedValueEntries(values) {
    var out = [];
    Object.keys(values || {}).forEach(function (key) {
      if (isNonEmpty(values[key]) || values[key] === true) out.push([key, valueKey(values[key])]);
    });
    out.sort(function (a, b) { return a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0; });
    return out;
  }

  function signature(values, sort, limit) {
    return JSON.stringify({ v: sortedValueEntries(pruneValues(normalizeValues(values))), s: normalizeSort(sort), l: limit || 20 });
  }

  function valuesEqual(a, b) {
    var aa = sortedValueEntries(normalizeValues(a));
    var bb = sortedValueEntries(normalizeValues(b));
    return JSON.stringify(aa) === JSON.stringify(bb);
  }

  /* ------------------------------------------------------------------ */
  /* Validation                                                         */
  /* ------------------------------------------------------------------ */

  var NUMBER_RE = /^-?\d+(\.\d+)?$/;
  var INT_RE = /^\d+$/;
  var DATE_RE = /^\d{4}-\d{2}-\d{2}$/;

  function checkPair(values, a, b, errors) {
    var av = toNumber(values[a]);
    var bv = toNumber(values[b]);
    if (av != null && bv != null && av > bv && !errors[b]) {
      errors[b] = 'Должно быть не меньше значения «' + FIELD_LABELS[a] + '».';
    }
  }

  function validateValues(values, ctx) {
    var v = values || {};
    var errors = {};
    var i;

    for (i = 0; i < DECIMAL_KEYS.length; i += 1) {
      var dk = DECIMAL_KEYS[i];
      if (!isNonEmpty(v[dk])) continue;
      var dText = String(v[dk]).trim().replace(',', '.').replace(/\s+/g, '');
      if (!NUMBER_RE.test(dText) || Number(dText) < 0) errors[dk] = 'Введите неотрицательное число.';
    }
    for (i = 0; i < INT_KEYS.length; i += 1) {
      var ik = INT_KEYS[i];
      if (!isNonEmpty(v[ik])) continue;
      var iText = String(v[ik]).trim();
      if (!INT_RE.test(iText)) { errors[ik] = 'Введите целое число.'; continue; }
      var iv = Number(iText);
      if (ik === 'quality_min' && iv > 100) errors[ik] = 'Качество — от 0 до 100.';
    }
    if (isNonEmpty(v.price_deviation_pct)) {
      var pd = toNumber(v.price_deviation_pct);
      if (pd == null || pd < 0 || pd > 100) errors.price_deviation_pct = 'От 0 до 100 %.';
      else if (!isNonEmpty(v.price_min) || !isNonEmpty(v.price_max)) {
        errors.price_deviation_pct = 'Для отклонения цены заполните «Цена от» и «Цена до»: сервер считает ±% от середины диапазона (или от цены объекта оценки).';
      }
    }
    if (isNonEmpty(v.min_score)) {
      var ms = toNumber(v.min_score);
      if (ms == null || ms < 0 || ms > 1) errors.min_score = 'От 0 до 1 (например 0,5).';
    }
    ['lat', 'lat_min', 'lat_max'].forEach(function (latKey) {
      if (!isNonEmpty(v[latKey])) return;
      var lv = toNumber(v[latKey]);
      if (lv == null || lv < -90 || lv > 90) errors[latKey] = 'Широта — от −90 до 90.';
    });
    ['lon', 'lon_min', 'lon_max'].forEach(function (lonKey) {
      if (!isNonEmpty(v[lonKey])) return;
      var og = toNumber(v[lonKey]);
      if (og == null || og < -180 || og > 180) errors[lonKey] = 'Долгота — от −180 до 180.';
    });
    if (isNonEmpty(v.radius_km)) {
      var rk = toNumber(v.radius_km);
      if (rk == null || rk <= 0) errors.radius_km = 'Радиус — положительное число, км.';
      else if (rk > 100) errors.radius_km = 'Не больше 100 км.';
      else {
        var hasLat = isNonEmpty(v.lat);
        var hasLon = isNonEmpty(v.lon);
        var assetCoords = !!(ctx && ctx.assetCoords);
        if (hasLat !== hasLon) {
          if (!hasLat) errors.lat = 'Укажите широту центра для радиуса.';
          if (!hasLon) errors.lon = 'Укажите долготу центра для радиуса.';
        } else if (!hasLat && !hasLon && !assetCoords) {
          errors.radius_km = 'Для радиуса укажите координаты центра в расширенных фильтрах (или координаты объекта оценки).';
        }
      }
    } else if (isNonEmpty(v.lat) !== isNonEmpty(v.lon)) {
      if (!isNonEmpty(v.lat)) errors.lat = 'Укажите широту вместе с долготой.';
      if (!isNonEmpty(v.lon)) errors.lon = 'Укажите долготу вместе с широтой.';
    }

    var bboxKeys = ['lat_min', 'lat_max', 'lon_min', 'lon_max'];
    var bboxFilled = bboxKeys.filter(function (k) { return isNonEmpty(v[k]); }).length;
    if (bboxFilled > 0 && bboxFilled < 4) {
      bboxKeys.forEach(function (k) { if (!isNonEmpty(v[k])) errors[k] = 'Заполните все 4 границы области (bbox).'; });
    }
    if (bboxFilled === 4) {
      var bMinLat = toNumber(v.lat_min);
      var bMaxLat = toNumber(v.lat_max);
      var bMinLon = toNumber(v.lon_min);
      var bMaxLon = toNumber(v.lon_max);
      if (bMinLat != null && bMaxLat != null && bMinLat >= bMaxLat) errors.lat_max = 'Должна быть больше «Широта мин.».';
      if (bMinLon != null && bMaxLon != null && bMinLon >= bMaxLon) errors.lon_max = 'Должна быть больше «Долгота мин.».';
    }

    for (i = 0; i < DATE_KEYS.length; i += 1) {
      var dateKey = DATE_KEYS[i];
      if (isNonEmpty(v[dateKey]) && !DATE_RE.test(String(v[dateKey]).trim())) errors[dateKey] = 'Дата в формате ГГГГ-ММ-ДД.';
    }
    checkPair(values, 'price_min', 'price_max', errors);
    checkPair(values, 'area_min', 'area_max', errors);
    checkPair(values, 'price_per_m2_min', 'price_per_m2_max', errors);
    checkPair(values, 'rooms_min', 'rooms_max', errors);
    checkPair(values, 'floor_min', 'floor_max', errors);
    checkPair(values, 'floors_total_min', 'floors_total_max', errors);
    checkPair(values, 'area_living_min', 'area_living_max', errors);
    checkPair(values, 'area_kitchen_min', 'area_kitchen_max', errors);

    /* Date range ordering (lexicographic ISO dates compare correctly). */
    if (isNonEmpty(v.published_from) && isNonEmpty(v.published_to) && String(v.published_from) > String(v.published_to) && !errors.published_to) {
      errors.published_to = 'Должна быть не раньше даты «Публикация с».';
    }
    if (isNonEmpty(v.observed_from) && isNonEmpty(v.observed_to) && String(v.observed_from) > String(v.observed_to) && !errors.observed_to) {
      errors.observed_to = 'Должна быть не раньше даты «Наблюдение с».';
    }

    return errors;
  }

  function firstErrorField(errors) {
    var keys = Object.keys(errors || {});
    return keys.length ? keys[0] : '';
  }

  /* ------------------------------------------------------------------ */
  /* values -> API payloads                                             */
  /* ------------------------------------------------------------------ */

  function isoStart(date) { return String(date).trim() + 'T00:00:00Z'; }
  function isoEnd(date) { return String(date).trim() + 'T23:59:59Z'; }

  /* Builds the `filters` object of POST /market/search (and map). Only
     allowlisted fields are emitted, and empty values are never sent. */
  function buildFilters(values) {
    var v = pruneValues(normalizeValues(values));
    var out = {};
    STRING_KEYS.forEach(function (key) {
      if (!isNonEmpty(v[key])) return;
      var text = trimStr(v[key]);
      if (key === 'region_code') text = text.toUpperCase();
      if (text) out[key] = text;
    });
    DECIMAL_KEYS.forEach(function (key) {
      if (isNonEmpty(v[key])) out[key] = String(v[key]).trim().replace(',', '.');
    });
    INT_KEYS.forEach(function (key) {
      if (isNonEmpty(v[key])) {
        var num = toInt(v[key]);
        if (num != null) out[key] = num;
      }
    });
    ['price_deviation_pct', 'min_score', 'lat', 'lon', 'lat_min', 'lat_max', 'lon_min', 'lon_max'].forEach(function (key) {
      if (!isNonEmpty(v[key])) return;
      var num = toNumber(v[key]);
      if (num != null) out[key] = num;
    });
    if (isNonEmpty(v.radius_km)) {
      var km = toNumber(v.radius_km);
      if (km != null && km > 0) out.radius_m = Math.round(km * 1000);
    }
    BOOL_KEYS.forEach(function (key) {
      if (v[key] === true) out[key] = true;
    });
    if (isNonEmpty(v.published_from)) out.published_from = isoStart(v.published_from);
    if (isNonEmpty(v.published_to)) out.published_to = isoEnd(v.published_to);
    if (isNonEmpty(v.observed_from)) out.observed_from = isoStart(v.observed_from);
    if (isNonEmpty(v.observed_to)) out.observed_to = isoEnd(v.observed_to);
    return out;
  }

  /*
     Subject of the valuation object for explainable scoring. Facts come
     from the asset (area, type, rooms, coords); if the asset has no coords
     but the user set an explicit search centre, the centre is used.
  */
  function buildSubject(values, asset) {
    var info = assetInfo(asset);
    var v = pruneValues(normalizeValues(values));
    var subject = {};
    var propertyType = info && info.propertyType ? info.propertyType : (v.property_type || '');
    if (propertyType) subject.property_type = propertyType;
    var area = info && info.areaM2 != null ? info.areaM2 : null;
    if (area == null) {
      var amin = toNumber(v.area_min);
      var amax = toNumber(v.area_max);
      if (amin != null && amax != null) area = (amin + amax) / 2;
      else if (amin != null) area = amin;
      else if (amax != null) area = amax;
    }
    if (area != null && area > 0) subject.area_m2 = String(roundArea(area, 2));
    if (info && info.rooms != null) subject.rooms = info.rooms;
    if (info && info.floor != null && info.floor > 0) subject.floor = info.floor;
    if (info && info.floorsTotal != null && info.floorsTotal > 0) subject.floors_total = info.floorsTotal;
    if (info && info.yearBuilt != null && info.yearBuilt > 0) subject.year_built = info.yearBuilt;
    if (info && info.walls) subject.wall_material = info.walls;
    if (info && info.condition) subject.condition = info.condition;
    if (info && info.hasCoords) {
      subject.lat = info.lat;
      subject.lon = info.lon;
    } else if (isNonEmpty(v.lat) && isNonEmpty(v.lon)) {
      var lat = toNumber(v.lat);
      var lon = toNumber(v.lon);
      if (lat != null && lon != null) { subject.lat = lat; subject.lon = lon; }
    }
    if (subject.lat != null && subject.lon != null && isNonEmpty(v.radius_km)) {
      var km = toNumber(v.radius_km);
      if (km != null && km > 0) subject.radius_m = Math.round(km * 1000);
    }
    return subject;
  }

  function hasSubjectInfo(subject) {
    return !!(subject && (subject.area_m2 != null || subject.rooms != null || (subject.lat != null && subject.lon != null) || subject.property_type));
  }

  function buildSearchPayload(values, options) {
    var opts = options || {};
    var payload = {
      domain: DOMAIN,
      scope: SCOPE,
      filters: buildFilters(values),
      limit: Math.max(1, Math.min(200, Math.round(opts.limit || 20))),
      sort: [normalizeSort(opts.sort)]
    };
    if (opts.cursor) payload.cursor = opts.cursor;
    if (opts.count !== false) payload.count = true;
    if (opts.subject && Object.keys(opts.subject).length) payload.subject = opts.subject;
    return payload;
  }

  function clampZoom(zoom) {
    var num = toNumber(zoom);
    if (num == null) return 10;
    return Math.max(4, Math.min(13, Math.round(num)));
  }

  function buildMapPayload(values, zoom, viewBbox, limit) {
    var filters = buildFilters(values);
    var payload = {
      domain: DOMAIN,
      scope: SCOPE,
      filters: filters,
      zoom: clampZoom(zoom),
      limit: Math.max(1, Math.min(2000, Math.round(limit || 600)))
    };
    var bbox = normalizeBBox(viewBbox);
    if (bbox) {
      /* Contract: map accepts bbox either in body OR in filters, not both.
         The viewport bbox goes to the body; bbox is removed from filters. */
      delete filters.lat_min;
      delete filters.lat_max;
      delete filters.lon_min;
      delete filters.lon_max;
      payload.bbox = {
        min_lat: roundCoord(bbox.min_lat), min_lon: roundCoord(bbox.min_lon),
        max_lat: roundCoord(bbox.max_lat), max_lon: roundCoord(bbox.max_lon)
      };
    }
    return payload;
  }

  /* POST /market/search wrapper with graceful degradation for an older
     backend: if `count` / `subject.rooms` / a sort is rejected as unknown,
     the request is retried without that capability and the caller is told
     (local sorting + a visible note). Any *user-chosen filter* rejected as
     unknown is NOT silently dropped: a readable ApiError is thrown. */
  async function fetchSearch(API, options) {
    var opts = options || {};
    var requestedSort = normalizeSort(opts.sort);
    var effectiveSort = requestedSort;
    var localSort = false;
    var caps = opts.caps || {};
    if (caps.count !== false) caps.count = true;
    if (caps.sort !== false) caps.sort = true;

    var filters = buildFilters(opts.values);
    var subject = opts.subject ? Object.assign({}, opts.subject) : null;
    var payload = {
      domain: DOMAIN,
      scope: SCOPE,
      filters: filters,
      sort: [effectiveSort],
      limit: Math.max(1, Math.min(200, Math.round(opts.limit || 20)))
    };
    if (opts.cursor) payload.cursor = opts.cursor;
    if (caps.count !== false) payload.count = true;
    if (subject && Object.keys(subject).length) payload.subject = subject;

    var autoDropped = [];
    var attempts = 0;
    var transientRetries = 0;
    var isTransient = function (err) {
      return !!err && (err.status === 502 || err.status === 503 || err.status === 504 || err.status === 429);
    };

    while (attempts < 12) {
      attempts += 1;
      try {
        var data = await API.post('/market/search', payload, { signal: opts.signal, timeoutMs: opts.timeoutMs || 30000 });
        return { data: data || {}, requestedSort: requestedSort, effectiveSort: effectiveSort, localSort: localSort, caps: caps, autoDropped: autoDropped };
      } catch (error) {
        if (API.isAbort(error)) throw error;
        /* Search is read-only: a brief 502/503/504/429 (deploy, restart, throttling)
           is worth a short retry before showing the error banner. 500 is not retried. */
        if (isTransient(error) && transientRetries < 2) {
          transientRetries += 1;
          await new Promise(function (resolve) { setTimeout(resolve, 450 * transientRetries + Math.floor(Math.random() * 200)); });
          continue;
        }
        if (!error || (error.status !== 400 && error.status !== 422)) throw error;
        var text = [error.detail, error.message, error.title].filter(Boolean).join(' ');
        var unknown = /unknown field "([^"]+)"/i.exec(text);
        if (unknown) {
          var field = unknown[1];
          var removed = false;
          if (field === 'count' && has(payload, 'count')) {
            delete payload.count;
            caps.count = false;
            autoDropped.push('count');
            removed = true;
          } else if (Array.isArray(payload.sort) && field === 'sort') {
            delete payload.sort;
            caps.sort = false;
            autoDropped.push('sort');
            removed = true;
          } else if (payload.subject && has(payload.subject, field)) {
            delete payload.subject[field];
            autoDropped.push('subject.' + field);
            removed = true;
          } else if (payload.filters && has(payload.filters, field)) {
            var label = FIELD_LABELS[field] || field;
            var friendly = new API.ApiError({
              code: 'unsupported_filter',
              title: 'Фильтр не поддерживается сервером',
              message: 'Фильтр «' + label + '» пока не поддерживается сервером. Сбросьте его или обновите backend.'
            }, { status: error.status, code: 'unsupported_filter' });
            friendly.field = field;
            throw friendly;
          }
          if (removed) continue;
        }
        var badSort = /unsupported sort "([^"]+)"/i.exec(text);
        if (badSort) {
          if (effectiveSort !== 'observed_at_desc' && effectiveSort !== 'relevance') {
            effectiveSort = 'observed_at_desc';
            payload.sort = [effectiveSort];
            localSort = requestedSort !== effectiveSort;
            caps.sort = false;
            autoDropped.push('sort:' + requestedSort);
            continue;
          }
          if (effectiveSort === 'observed_at_desc') {
            effectiveSort = 'relevance';
            payload.sort = ['relevance'];
            localSort = requestedSort !== effectiveSort;
            continue;
          }
        }
        if (/sort/i.test(text) && error.code === 'invalid_request') {
          /* Another backend wording for an unsupported sort. */
          if (effectiveSort !== 'observed_at_desc') {
            effectiveSort = 'observed_at_desc';
            payload.sort = [effectiveSort];
            localSort = requestedSort !== effectiveSort;
            caps.sort = false;
            autoDropped.push('sort:' + requestedSort);
            continue;
          }
        }
        throw error;
      }
    }
    throw new Error('Не удалось согласовать параметры поиска с сервером.');
  }

  /* ------------------------------------------------------------------ */
  /* Local sort fallback                                                */
  /* ------------------------------------------------------------------ */

  function compareNullable(a, b, dir) {
    var an = toNumber(a);
    var bn = toNumber(b);
    if (an == null && bn == null) return 0;
    if (an == null) return 1; /* missing values always at the end */
    if (bn == null) return -1;
    return (an - bn) * (dir === 'desc' ? -1 : 1);
  }

  function localSort(items, sortId) {
    var list = (items || []).slice();
    var opt = sortOption(normalizeSort(sortId));
    if (!opt || !opt.field) return list;
    var field = opt.field;
    var dir = opt.dir || 'desc';
    var decorated = list.map(function (item, index) { return { item: item, index: index }; });
    decorated.sort(function (a, b) {
      var av = a.item[field];
      var bv = b.item[field];
      var cmp;
      if (field === 'observed_at') {
        var at = av ? Date.parse(av) : NaN;
        var bt = bv ? Date.parse(bv) : NaN;
        if (isNaN(at) && isNaN(bt)) cmp = 0;
        else if (isNaN(at)) return 1;
        else if (isNaN(bt)) return -1;
        else cmp = (at - bt) * (dir === 'desc' ? -1 : 1);
      } else {
        cmp = compareNullable(av, bv, dir);
      }
      return cmp !== 0 ? cmp : a.index - b.index;
    });
    return decorated.map(function (entry) { return entry.item; });
  }

  /* Next server sort value for a clickable table header. */
  function nextSortForColumn(column, currentSort) {
    var cur = normalizeSort(currentSort);
    if (column === 'score') return 'score_desc';
    if (column === 'distance_m') return cur === 'distance_asc' ? 'score_desc' : 'distance_asc';
    var fields = { price: 'price', price_per_m2: 'price_per_m2', area_m2: 'area', observed_at: 'observed_at' };
    var prefix = fields[column];
    if (!prefix) return null;
    if (cur === prefix + '_asc') return prefix + '_desc';
    if (cur === prefix + '_desc') {
      if (prefix === 'observed_at') return 'observed_at_asc';
      return prefix + '_asc';
    }
    if (prefix === 'observed_at') return 'observed_at_desc';
    return prefix + '_asc';
  }

  function sortDirectionFor(column, currentSort) {
    var cur = normalizeSort(currentSort);
    var fields = { price: 'price', price_per_m2: 'price_per_m2', area_m2: 'area', observed_at: 'observed_at' };
    if (column === 'score') return cur === 'score_desc' ? 'desc' : null;
    if (column === 'distance_m') return cur === 'distance_asc' ? 'asc' : null;
    var prefix = fields[column];
    if (!prefix || cur.indexOf(prefix + '_') !== 0) return null;
    return cur.slice(prefix.length + 1) === 'asc' ? 'asc' : 'desc';
  }

  /* ------------------------------------------------------------------ */
  /* Hits: enrichment, matching comparables, statuses                   */
  /* ------------------------------------------------------------------ */

  function haversine(lat1, lon1, lat2, lon2) {
    if ([lat1, lon1, lat2, lon2].some(function (x) { return toNumber(x) == null; })) return null;
    var a1 = toNumber(lat1); var o1 = toNumber(lon1); var a2 = toNumber(lat2); var o2 = toNumber(lon2);
    var rad = Math.PI / 180;
    var dLat = (a2 - a1) * rad;
    var dLon = (o2 - o1) * rad;
    var s = Math.sin(dLat / 2) * Math.sin(dLat / 2) + Math.cos(a1 * rad) * Math.cos(a2 * rad) * Math.sin(dLon / 2) * Math.sin(dLon / 2);
    return 2 * 6371000 * Math.atan2(Math.sqrt(s), Math.sqrt(1 - s));
  }

  function hitId(hit) {
    if (!hit) return '';
    return String(hit.observation_id || hit.listing_id || '');
  }

  function hitKey(hit) {
    return hitId(hit);
  }

  /*
     Merges a search hit with the optional short object card (batch) and
     derives display-only fields. The raw hit is never mutated.
  */
  function decorateHit(hit, enrich, ctx) {
    var raw = hit || {};
    var e = enrich && raw.listing_id != null ? enrich[String(raw.listing_id)] : null;
    var lat = toNumber(raw.lat);
    var lon = toNumber(raw.lon);
    if (lat == null && e) lat = toNumber(e.lat);
    if (lon == null && e) lon = toNumber(e.lon);
    var distance = toNumber(raw.distance_m);
    if (distance == null && ctx && ctx.centerLat != null && ctx.centerLon != null && lat != null && lon != null) {
      distance = haversine(ctx.centerLat, ctx.centerLon, lat, lon);
    }
    var address = trimStr(raw.address) || trimStr(e && e.address);
    var city = trimStr(raw.city) || trimStr(e && e.city);
    var district = trimStr(raw.district) || trimStr(e && e.district);
    var title = trimStr(e && e.title) || trimStr(raw.title);
    var score = scoreNumber(raw.score);
    return Object.assign({}, raw, {
      _id: hitId(raw),
      _title: title,
      _address: address,
      _city: city,
      _district: district,
      _photo: trimStr(e && e.main_photo),
      _photoCount: e && e.photo_count != null ? Number(e.photo_count) || 0 : 0,
      _lat: lat,
      _lon: lon,
      _distance: distance,
      _score: score,
      _sourceUrl: safeUrl(raw.source_url || (e && e.source_url) || ''),
      _price: toNumber(raw.price),
      _pricePerM2: toNumber(raw.price_per_m2),
      _area: toNumber(raw.area_m2),
      _region: trimStr(raw.region_code) || trimStr(e && e.region)
    });
  }

  function compSnapshot(comp) {
    return comp && comp.snapshot && typeof comp.snapshot === 'object' ? comp.snapshot : {};
  }

  /* Index comparables by observation_id and by listing_id (snapshot). */
  function indexComparables(items) {
    var byObs = {};
    var byListing = {};
    var byId = {};
    (items || []).forEach(function (comp) {
      if (!comp) return;
      var snap = compSnapshot(comp);
      if (comp.id) byId[String(comp.id)] = comp;
      if (comp.observation_id) byObs[String(comp.observation_id)] = comp;
      if (snap.observation_id) byObs[String(snap.observation_id)] = comp;
      if (snap.listing_id) byListing[String(snap.listing_id)] = comp;
      if (comp.listing_id) byListing[String(comp.listing_id)] = comp;
    });
    return { byObs: byObs, byListing: byListing, byId: byId };
  }

  function comparableForHit(hit, index) {
    if (!hit || !index) return null;
    if (hit.observation_id && index.byObs[String(hit.observation_id)]) return index.byObs[String(hit.observation_id)];
    if (hit.listing_id && index.byListing[String(hit.listing_id)]) return index.byListing[String(hit.listing_id)];
    return null;
  }

  /* Listing ids worth asking the batch endpoint about for a list of hits. */
  function listingIdsFor(items, limit) {
    var seen = {};
    var out = [];
    (items || []).forEach(function (hit) {
      if (!hit || !hit.listing_id) return;
      var id = String(hit.listing_id);
      if (seen[id]) return;
      seen[id] = true;
      out.push(id);
    });
    return limit ? out.slice(0, limit) : out;
  }

  /* ------------------------------------------------------------------ */
  /* Selection (persistable summaries of hits)                         */
  /* ------------------------------------------------------------------ */

  function selectionEntry(hit) {
    return {
      id: hitId(hit),
      observation_id: hit.observation_id || '',
      listing_id: hit.listing_id || '',
      address: trimStr(hit.address),
      city: trimStr(hit.city),
      district: trimStr(hit.district),
      price: hit.price == null ? null : String(hit.price),
      currency: hit.currency || '',
      price_per_m2: hit.price_per_m2 == null ? null : String(hit.price_per_m2),
      area_m2: hit.area_m2 == null ? null : String(hit.area_m2),
      rooms: hit.rooms == null ? null : hit.rooms,
      floor: hit.floor == null ? null : hit.floor,
      lat: toNumber(hit._lat != null ? hit._lat : hit.lat),
      lon: toNumber(hit._lon != null ? hit._lon : hit.lon),
      score: hit.score == null ? null : hit.score,
      property_type: hit.property_type || '',
      deal_type: hit.deal_type || '',
      source: hit.source || '',
      source_url: hit.source_url || '',
      observed_at: hit.observed_at || ''
    };
  }

  /* ------------------------------------------------------------------ */
  /* BBox, projection, H3 cells                                         */
  /* ------------------------------------------------------------------ */

  function roundCoord(value) {
    var num = toNumber(value);
    if (num == null) return null;
    return Math.round(num * 1e6) / 1e6;
  }

  function normalizeBBox(box) {
    if (!box || typeof box !== 'object') return null;
    var minLat = toNumber(firstDefined(box.min_lat, box.lat_min));
    var minLon = toNumber(firstDefined(box.min_lon, box.lon_min));
    var maxLat = toNumber(firstDefined(box.max_lat, box.lat_max));
    var maxLon = toNumber(firstDefined(box.max_lon, box.lon_max));
    if (minLat == null || minLon == null || maxLat == null || maxLon == null) return null;
    if (!(maxLat > minLat) || !(maxLon > minLon)) return null;
    return { min_lat: minLat, min_lon: minLon, max_lat: maxLat, max_lon: maxLon };
  }

  function filterBBox(values) {
    if (!values) return null;
    return normalizeBBox({ min_lat: values.lat_min, min_lon: values.lon_min, max_lat: values.lat_max, max_lon: values.lon_max });
  }

  function bboxToParam(box) {
    var b = normalizeBBox(box);
    if (!b) return '';
    return [roundCoord(b.min_lat), roundCoord(b.min_lon), roundCoord(b.max_lat), roundCoord(b.max_lon)].join(',');
  }

  function parseBBoxParam(text) {
    var parts = String(text || '').split(',');
    if (parts.length !== 4) return null;
    return normalizeBBox({
      min_lat: parts[0], min_lon: parts[1], max_lat: parts[2], max_lon: parts[3]
    });
  }

  function bboxEquals(a, b) {
    var na = normalizeBBox(a);
    var nb = normalizeBBox(b);
    if (!na || !nb) return !na && !nb;
    return Math.abs(na.min_lat - nb.min_lat) < 1e-6 && Math.abs(na.min_lon - nb.min_lon) < 1e-6 &&
      Math.abs(na.max_lat - nb.max_lat) < 1e-6 && Math.abs(na.max_lon - nb.max_lon) < 1e-6;
  }

  function bboxWithValues(values, box) {
    var out = Object.assign({}, values || {});
    ['lat_min', 'lat_max', 'lon_min', 'lon_max'].forEach(function (k) { delete out[k]; });
    var b = normalizeBBox(box);
    if (b) {
      out.lat_min = String(roundCoord(b.min_lat));
      out.lat_max = String(roundCoord(b.max_lat));
      out.lon_min = String(roundCoord(b.min_lon));
      out.lon_max = String(roundCoord(b.max_lon));
    }
    return out;
  }

  function hasGeoScope(values) {
    if (!values) return false;
    if (isNonEmpty(values.region_code) || isNonEmpty(values.city) || isNonEmpty(values.district)) return true;
    if (filterBBox(values)) return true;
    if (isNonEmpty(values.lat) && isNonEmpty(values.lon)) return true;
    return false;
  }

  function geoChanged(oldValues, newValues) {
    var keys = ['region_code', 'city', 'district', 'lat', 'lon', 'radius_km', 'lat_min', 'lat_max', 'lon_min', 'lon_max'];
    var a = pruneValues(normalizeValues(oldValues));
    var b = pruneValues(normalizeValues(newValues));
    for (var i = 0; i < keys.length; i += 1) {
      if (String(a[keys[i]] == null ? '' : a[keys[i]]) !== String(b[keys[i]] == null ? '' : b[keys[i]])) return true;
    }
    return false;
  }

  function padBBox(box, factor) {
    var b = normalizeBBox(box);
    if (!b) return null;
    var latPad = Math.max((b.max_lat - b.min_lat) * (factor == null ? 0.25 : factor), 0.002);
    var lonPad = Math.max((b.max_lon - b.min_lon) * (factor == null ? 0.25 : factor), 0.002);
    return {
      min_lat: Math.max(-90, b.min_lat - latPad), max_lat: Math.min(90, b.max_lat + latPad),
      min_lon: Math.max(-180, b.min_lon - lonPad), max_lon: Math.min(180, b.max_lon + lonPad)
    };
  }

  /* Equirectangular projection with aspect-ratio correction, fitted into
     the SVG viewport with a small padding. Pure math; no DOM. */
  function projectionFor(bounds, width, height, padFraction) {
    var b = normalizeBBox(bounds);
    if (!b) return null;
    var pad = padFraction == null ? 0.05 : padFraction;
    var midLat = (b.min_lat + b.max_lat) / 2;
    var cos = Math.cos(midLat * Math.PI / 180) || 0.0001;
    var wKm = (b.max_lon - b.min_lon) * cos;
    var hKm = b.max_lat - b.min_lat;
    if (!(wKm > 0) || !(hKm > 0)) return null;
    var scale = Math.min((width * (1 - 2 * pad)) / wKm, (height * (1 - 2 * pad)) / hKm);
    var usedW = wKm * scale;
    var usedH = hKm * scale;
    var offX = (width - usedW) / 2;
    var offY = (height - usedH) / 2;
    return {
      width: width,
      height: height,
      cos: cos,
      scale: scale,
      bounds: b,
      project: function (lat, lon) {
        return [offX + (lon - b.min_lon) * cos * scale, offY + (b.max_lat - lat) * scale];
      },
      unproject: function (x, y) {
        return { lat: b.max_lat - (y - offY) / scale, lon: b.min_lon + (x - offX) / (cos * scale) };
      }
    };
  }

  function fitPointsBBox(points) {
    var latMin = Infinity; var latMax = -Infinity; var lonMin = Infinity; var lonMax = -Infinity;
    var count = 0;
    (points || []).forEach(function (p) {
      var lat = toNumber(p && p.lat);
      var lon = toNumber(p && p.lon);
      if (lat == null || lon == null) return;
      count += 1;
      if (lat < latMin) latMin = lat;
      if (lat > latMax) latMax = lat;
      if (lon < lonMin) lonMin = lon;
      if (lon > lonMax) lonMax = lon;
    });
    if (!count) return null;
    if (latMax - latMin < 0.01) { latMin -= 0.005; latMax += 0.005; }
    if (lonMax - lonMin < 0.01) { lonMin -= 0.005; lonMax += 0.005; }
    return { min_lat: latMin, min_lon: lonMin, max_lat: latMax, max_lon: lonMax };
  }

  function pointInBBox(lat, lon, box) {
    var b = normalizeBBox(box);
    var la = toNumber(lat); var lo = toNumber(lon);
    if (!b || la == null || lo == null) return false;
    return la >= b.min_lat && la <= b.max_lat && lo >= b.min_lon && lo <= b.max_lon;
  }

  /* Approximate geographic bounds of an H3 cell using the average cell
     area for its resolution. Used only to turn a click on a schematic cell
     into a bbox filter; it is intentionally approximate. */
  function cellBBox(lat, lon, resolution) {
    var la = toNumber(lat); var lo = toNumber(lon);
    if (la == null || lo == null) return null;
    var res = Math.round(toNumber(resolution));
    var area = MAP_H3_AREA_KM2[res] || MAP_H3_AREA_KM2[8];
    var sideKm = Math.sqrt(area / 2.598);
    var halfKm = sideKm * 0.62;
    var dLat = halfKm / 111.32;
    var cos = Math.cos(la * Math.PI / 180) || 0.0001;
    var dLon = halfKm / (111.32 * cos);
    return { min_lat: la - dLat, max_lat: la + dLat, min_lon: lo - dLon, max_lon: lo + dLon };
  }

  function shiftBBox(box, dLonFraction, dLatFraction) {
    var b = normalizeBBox(box);
    if (!b) return null;
    var dLon = (b.max_lon - b.min_lon) * dLonFraction;
    var dLat = (b.max_lat - b.min_lat) * dLatFraction;
    return {
      min_lat: b.min_lat + dLat, max_lat: b.max_lat + dLat,
      min_lon: b.min_lon + dLon, max_lon: b.max_lon + dLon
    };
  }

  function zoomBounds(zoom) {
    var z = clampZoom(zoom);
    var res = z <= 5 ? 4 : z <= 7 ? 5 : z === 8 ? 6 : z === 9 ? 7 : z <= 11 ? 8 : 9;
    return res;
  }

  /* ------------------------------------------------------------------ */
  /* Hash query <-> state                                               */
  /* ------------------------------------------------------------------ */

  var HASH_TOP_KEYS = { mode: 1, sort: 1, limit: 1, page: 1, adv: 1, zoom: 1, mbbox: 1 };

  function buildHashQuery(q) {
    var state = q || {};
    var parts = [];
    var values = normalizeValues(state.values || {});
    parts.push('mode=' + encodeURIComponent(state.mode || 'cards'));
    parts.push('sort=' + encodeURIComponent(normalizeSort(state.sort)));
    parts.push('limit=' + encodeURIComponent(String(state.limit || 20)));
    if (state.page) parts.push('page=' + encodeURIComponent(String(state.page)));
    if (state.advOpen) parts.push('adv=1');
    if ((state.mode || 'cards') === 'map') {
      var view = state.mapView || {};
      if (view.zoom) parts.push('zoom=' + encodeURIComponent(String(clampZoom(view.zoom))));
      var bbox = normalizeBBox(view.bbox);
      if (bbox) parts.push('mbbox=' + encodeURIComponent(bboxToParam(bbox)));
    }
    Object.keys(values).sort().forEach(function (key) {
      var value = values[key];
      if (value === true) parts.push('f_' + key + '=1');
      else if (isNonEmpty(value)) parts.push('f_' + key + '=' + encodeURIComponent(String(value)));
    });
    return parts.join('&');
  }

  function parseHashQuery(query) {
    if (!query || typeof query !== 'object') return null;
    var keys = Object.keys(query);
    var hasAny = keys.some(function (key) { return HASH_TOP_KEYS[key] || key.indexOf('f_') === 0; });
    if (!hasAny) return null;
    var values = {};
    keys.forEach(function (key) {
      if (key.indexOf('f_') !== 0) return;
      var field = key.slice(2);
      if (!KNOWN_KEYS[field]) return;
      var raw = query[key];
      if (raw == null) return;
      if (BOOL_SET[field]) {
        var text = String(raw).toLowerCase();
        if (text === '1' || text === 'true' || text === 'on' || text === 'да') values[field] = true;
        return;
      }
      if (String(raw).trim() !== '') values[field] = String(raw);
    });
    var mode = ['cards', 'table', 'map'].indexOf(query.mode) !== -1 ? query.mode : 'cards';
    var limit = Number(query.limit) === 50 ? 50 : 20;
    var page = Math.max(0, Math.floor(Number(query.page) || 0));
    var zoom = clampZoom(query.zoom || 10);
    var mbbox = parseBBoxParam(query.mbbox);
    return {
      values: values,
      sort: normalizeSort(query.sort),
      mode: mode,
      limit: limit,
      page: page,
      advOpen: query.adv === '1' || query.adv === 'true',
      mapView: { zoom: zoom, bbox: mbbox }
    };
  }

  /* ------------------------------------------------------------------ */
  /* Session / localStorage persistence (never throws)                  */
  /* ------------------------------------------------------------------ */

  var SESSION_PREFIX = 'ocenka.search.v1:';
  var SAVED_PREFIX = 'ocenka.search.sets.v1:';

  function sessionKey(projectId) { return SESSION_PREFIX + projectId; }
  function savedKey(projectId) { return SAVED_PREFIX + projectId; }

  function readSession(projectId) {
    try {
      var raw = window.sessionStorage.getItem(sessionKey(projectId));
      if (!raw) return null;
      var data = JSON.parse(raw);
      if (!data || data.v !== 1 || typeof data !== 'object') return null;
      return data;
    } catch (error) {
      return null;
    }
  }

  function writeSession(projectId, snapshot) {
    try {
      window.sessionStorage.setItem(sessionKey(projectId), JSON.stringify(snapshot));
    } catch (error) {
      /* storage may be unavailable or full; the screen keeps working */
    }
  }

  function readSavedSets(projectId) {
    try {
      var raw = window.localStorage.getItem(savedKey(projectId));
      if (!raw) return [];
      var parsed = JSON.parse(raw);
      if (!Array.isArray(parsed)) return [];
      return parsed.filter(function (item) { return item && typeof item === 'object' && item.id && item.name && item.state; });
    } catch (error) {
      return [];
    }
  }

  function writeSavedSets(projectId, sets) {
    try {
      window.localStorage.setItem(savedKey(projectId), JSON.stringify(Array.isArray(sets) ? sets : []));
      return true;
    } catch (error) {
      return false;
    }
  }

  function newId(prefix) {
    return (prefix || 'id') + '-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 8);
  }

  /* ------------------------------------------------------------------ */
  /* CSV                                                                */
  /* ------------------------------------------------------------------ */

  var CSV_COLUMNS = [
    ['observation_id', 'observation_id'], ['listing_id', 'listing_id'], ['title', 'Название'],
    ['address', 'Адрес'], ['region', 'Регион'], ['city', 'Город'], ['district', 'Район'],
    ['property_type', 'Категория'], ['deal_type', 'Сделка'], ['price', 'Цена'], ['currency', 'Валюта'],
    ['price_per_m2', 'Цена за м²'], ['area_m2', 'Площадь, м²'], ['rooms', 'Комнат'], ['floor', 'Этаж'],
    ['floors_total', 'Этажность'], ['year_built', 'Год постройки'], ['wall_material', 'Стены'],
    ['condition', 'Состояние'], ['lat', 'Широта'], ['lon', 'Долгота'], ['distance_m', 'Расстояние, м'],
    ['score', 'Сходство (0–1)'], ['status', 'Статус в проекте'], ['source', 'Источник'],
    ['source_url', 'Ссылка'], ['observed_at', 'Дата наблюдения'], ['published_at', 'Дата публикации'],
    ['is_active', 'Активно'], ['quality_score', 'Качество'], ['quality_flags', 'Флаги качества']
  ];

  function csvSafeString(value) {
    var text = value == null ? '' : String(value);
    /* Neutralize spreadsheet formula injection for text cells. */
    if (/^[=+@\t\r]/.test(text) || /^-[^\d.]/.test(text)) text = "'" + text;
    return text;
  }

  function csvCell(value) {
    if (value == null) return '';
    if (typeof value === 'number') return isFinite(value) ? String(value) : '';
    if (typeof value === 'boolean') return value ? 'да' : 'нет';
    var text = csvSafeString(value);
    if (/[;"\r\n]/.test(text) || /^\s|\s$/.test(text)) return '"' + text.replace(/"/g, '""') + '"';
    return text;
  }

  function csvValueFor(hit, key) {
    if (key === 'source') return hit.source || '';
    if (key === 'district') return hit._district || hit.district || '';
    if (key === 'region') return hit._region || hit.region_code || '';
    if (key === 'status') return hit._statusLabel || '';
    return hit[key];
  }

  /*
     CSV of the currently loaded result set (one page). `ctx`:
       { enrich, compIndex, centerLat, centerLon }
     Uses BOM + ';' so Excel (ru-RU) opens it correctly.
  */
  function buildCsv(items, ctx) {
    var c = ctx || {};
    var lines = [CSV_COLUMNS.map(function (col) { return csvCell(col[1]); }).join(';')];
    (items || []).forEach(function (item) {
      var hit = decorateHit(item, c.enrich, c);
      var comp = comparableForHit(hit, c.compIndex);
      hit._statusLabel = comp ? statusMeta(comp.status).label : 'Не в аналогах';
      var row = CSV_COLUMNS.map(function (col) {
        var key = col[0];
        if (key === 'quality_flags') {
          var flags = flagsOf(hit);
          return csvCell(flags.length ? flags.map(flagLabel).join(', ') : '');
        }
        if (key === 'distance_m' && hit._distance != null) return csvCell(Math.round(hit._distance * 10) / 10);
        if (key === 'lat') return csvCell(hit._lat);
        if (key === 'lon') return csvCell(hit._lon);
        if (key === 'title') return csvCell(hit._title || '');
        if (key === 'address') return csvCell(hit._address || '');
        if (key === 'source_url') return csvCell(hit._sourceUrl || '');
        var value = csvValueFor(hit, key);
        return csvCell(value);
      });
      lines.push(row.join(';'));
    });
    return '\uFEFF' + lines.join('\r\n') + '\r\n';
  }

  /* ------------------------------------------------------------------ */
  /* Misc                                                               */
  /* ------------------------------------------------------------------ */

  function formatFilterCount(values) {
    var v = normalizeValues(pruneValues(values));
    var count = 0;
    Object.keys(v).forEach(function (key) {
      if (isNonEmpty(v[key])) count += 1;
    });
    return count;
  }

  function placeLabel(hit) {
    var parts = [];
    if (hit._district || hit.district) parts.push('р-н ' + String(hit._district || hit.district).replace(/^р-н\s+/i, ''));
    if (hit._city || hit.city) parts.push(String(hit._city || hit.city));
    if (hit._region || hit.region_code) parts.push(String(hit._region || hit.region_code));
    return parts.join(', ');
  }

  window.SearchUtils = {
    DOMAIN: DOMAIN,
    SCOPE: SCOPE,
    LOW_SCORE_THRESHOLD: LOW_SCORE_THRESHOLD,
    PROPERTY_TYPES: PROPERTY_TYPES,
    DEAL_TYPES: DEAL_TYPES,
    SOURCE_OPTIONS: SOURCE_OPTIONS,
    WALL_OPTIONS: WALL_OPTIONS,
    MARKET_SEGMENTS: MARKET_SEGMENTS,
    CURRENCY_OPTIONS: CURRENCY_OPTIONS,
    REGION_SUGGESTIONS: REGION_SUGGESTIONS,
    SORT_OPTIONS: SORT_OPTIONS,
    DEFAULT_SORT: DEFAULT_SORT,
    COLUMN_DEFS: COLUMN_DEFS,
    DEFAULT_COLUMNS: DEFAULT_COLUMNS,
    ALL_KEYS: ALL_KEYS,
    FIELD_LABELS: FIELD_LABELS,
    CRITERIA_LABELS: CRITERIA_LABELS,
    CSV_COLUMNS: CSV_COLUMNS,
    assetInfo: assetInfo,
    assetDefaults: assetDefaults,
    hasAnyFilter: hasAnyFilter,
    hiddenFieldsFor: hiddenFieldsFor,
    pruneValues: pruneValues,
    normalizeValues: normalizeValues,
    valuesEqual: valuesEqual,
    signature: signature,
    validateValues: validateValues,
    firstErrorField: firstErrorField,
    buildFilters: buildFilters,
    buildSubject: buildSubject,
    hasSubjectInfo: hasSubjectInfo,
    buildSearchPayload: buildSearchPayload,
    buildMapPayload: buildMapPayload,
    fetchSearch: fetchSearch,
    clampZoom: clampZoom,
    localSort: localSort,
    nextSortForColumn: nextSortForColumn,
    sortDirectionFor: sortDirectionFor,
    toNumber: toNumber,
    toInt: toInt,
    isNonEmpty: isNonEmpty,
    propertyTypeLabel: propertyTypeLabel,
    dealTypeLabel: dealTypeLabel,
    sourceLabel: sourceLabel,
    flagLabel: flagLabel,
    isAnomalyFlag: isAnomalyFlag,
    statusMeta: statusMeta,
    sortOption: sortOption,
    normalizeSort: normalizeSort,
    sortLabel: sortLabel,
    fmtNum: fmtNum,
    fmtMoney: fmtMoney,
    fmtArea: fmtArea,
    fmtRooms: fmtRooms,
    fmtFloor: fmtFloor,
    fmtDistance: fmtDistance,
    fmtScorePct: fmtScorePct,
    fmtDate: fmtDate,
    fmtDateTime: fmtDateTime,
    scoreNumber: scoreNumber,
    explanationComponents: explanationComponents,
    explanationTop: explanationTop,
    explanationAll: explanationAll,
    flagsOf: flagsOf,
    warningsForHit: warningsForHit,
    haversine: haversine,
    hitId: hitId,
    hitKey: hitKey,
    decorateHit: decorateHit,
    compSnapshot: compSnapshot,
    indexComparables: indexComparables,
    comparableForHit: comparableForHit,
    listingIdsFor: listingIdsFor,
    selectionEntry: selectionEntry,
    normalizeBBox: normalizeBBox,
    filterBBox: filterBBox,
    bboxToParam: bboxToParam,
    parseBBoxParam: parseBBoxParam,
    bboxEquals: bboxEquals,
    bboxWithValues: bboxWithValues,
    hasGeoScope: hasGeoScope,
    geoChanged: geoChanged,
    padBBox: padBBox,
    projectionFor: projectionFor,
    fitPointsBBox: fitPointsBBox,
    pointInBBox: pointInBBox,
    cellBBox: cellBBox,
    shiftBBox: shiftBBox,
    zoomResolution: zoomBounds,
    roundCoord: roundCoord,
    buildHashQuery: buildHashQuery,
    parseHashQuery: parseHashQuery,
    readSession: readSession,
    writeSession: writeSession,
    readSavedSets: readSavedSets,
    writeSavedSets: writeSavedSets,
    newId: newId,
    buildCsv: buildCsv,
    formatFilterCount: formatFilterCount,
    placeLabel: placeLabel,
    safeUrl: safeUrl,
    humanize: humanize
  };
})();
