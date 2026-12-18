/* =====================================================================
   Ocenka Platform — pure helpers for the object card (window.CardUtils).
   Plain ES2019, no React, no DOM except localStorage / URL helpers.
   Loaded AFTER util.js and BEFORE components/object-card.jsx.

   The helpers are deliberately defensive: the Market object-card DTO is
   assembled from heterogeneous source data, so almost every field can be
   null / an empty string / a numeric string with a comma.  Nothing here
   invents missing facts: callers receive null and render «нет данных».
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U || {};

  var MISSING = 'нет данных';
  var DEFAULT_PHOTO_POLICY = 'Только ссылки на изображения источника; сервис не скачивает, не проксирует и не кэширует файлы. Доступность и права на изображения определяются источником.';
  var DEFAULT_DISCLAIMER = 'Данные собраны из локальной базы объявлений и носят справочный характер. Исчезновение объявления из выдачи или отсутствие проверки актуальности не означают продажу объекта. Карточка не является отчётом об оценке.';
  var SALE_CAVEAT = 'Не подтверждённая продажа';

  /* Ключи, которые нельзя показывать даже в «сыром» DTO (защита в глубину:
     backend уже фильтрует их, но карточка не должна доверять только ему). */
  var SENSITIVE_KEY_RE = /(phone|телефон|тел[.:]|contact|контакт|e-?mail|почт|whatsapp|telegram|viber|person|персон|фио|собственник|владел|звон|nickname|skype|мессенджер|соцсет)/i;
  /* Российские номера в свободном тексте параметров/описания. */
  var PHONE_RE = /(?:\+7|8)[\s\-()]{0,3}\d{3}[\s\-()]{0,3}\d{3}[\s\-]{0,2}\d{2}[\s\-]{0,2}\d{2}/g;
  var EMAIL_RE = /[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g;

  /* ------------------------------------------------------------------ */
  /* Text & safety                                                      */
  /* ------------------------------------------------------------------ */

  function rawText(value) {
    if (value == null) return '';
    if (typeof value === 'string') return value;
    if (typeof value === 'number') return isFinite(value) ? String(value) : '';
    if (typeof value === 'boolean') return value ? 'да' : 'нет';
    return '';
  }

  function clean(value) {
    return rawText(value).replace(/\u00a0/g, ' ').replace(/\s+/g, ' ').trim();
  }

  /* Text for multiline blocks (description): keeps line breaks, drops only
     the noise around them. */
  function blockText(value) {
    return rawText(value)
      .replace(/\r\n?/g, '\n')
      .replace(/\u00a0/g, ' ')
      .replace(/[ \t]+\n/g, '\n')
      .replace(/\n{3,}/g, '\n\n')
      .trim();
  }

  function maskContacts(value) {
    var text = rawText(value);
    if (!text) return '';
    return text
      .replace(PHONE_RE, '[телефон скрыт]')
      .replace(EMAIL_RE, '[email скрыт]');
  }

  function isSensitiveKey(key) {
    return SENSITIVE_KEY_RE.test(rawText(key));
  }

  function sanitizeText(value) {
    return maskContacts(clean(value));
  }

  function sanitizeBlock(value) {
    return maskContacts(blockText(value));
  }

  /* ------------------------------------------------------------------ */
  /* Numbers & formatting                                               */
  /* ------------------------------------------------------------------ */

  function toNum(value) {
    if (value == null || value === '' || typeof value === 'boolean') return null;
    if (typeof value === 'number') return isFinite(value) ? value : null;
    var raw = String(value).trim().replace(/\u00a0/g, '').replace(/\s+/g, '').replace(',', '.');
    if (!raw) return null;
    var n = Number(raw);
    return isFinite(n) ? n : null;
  }

  function toInt(value) {
    var n = toNum(value);
    return n == null ? null : Math.round(n);
  }

  function toBool(value) {
    if (typeof value === 'boolean') return value;
    if (value === 1 || value === '1' || value === 'true' || value === 'True') return true;
    if (value === 0 || value === '0' || value === 'false' || value === 'False') return false;
    return null;
  }

  function fmtNumber(value, digits) {
    var n = toNum(value);
    if (n == null) return null;
    if (typeof U.fmtNumber === 'function') return U.fmtNumber(n, digits == null ? 2 : digits);
    return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: digits == null ? 2 : digits }).format(n);
  }

  function fmtMoney(value, currency) {
    var n = toNum(value);
    if (n == null) return null;
    var cur = clean(currency) || 'RUB';
    if (typeof U.fmtMoney === 'function') return U.fmtMoney(n, cur);
    return fmtNumber(n, 2) + '\u00a0' + cur;
  }

  /* «300 м²»; 0 / negative / empty are treated as missing for areas, while
     a non-numeric source string (e.g. "3 сот.") is shown as is. */
  function formatArea(value) {
    if (value == null || value === '') return null;
    var n = toNum(value);
    if (n != null) {
      if (n <= 0) return null;
      return fmtNumber(n, 2) + '\u00a0м²';
    }
    return sanitizeText(value) || null;
  }

  function formatRooms(value) {
    if (value == null || value === '') return null;
    var n = toNum(value);
    if (n != null) {
      if (n === 0) return 'Студия';
      if (n > 0) {
        if (Math.abs(n - Math.round(n)) < 0.001) return Math.round(n) + ' комн.';
        return fmtNumber(n, 1) + ' комн.';
      }
      return null;
    }
    return sanitizeText(value) || null;
  }

  function formatRoomsShort(value) {
    if (value == null || value === '') return null;
    var n = toNum(value);
    if (n != null) {
      if (n === 0) return 'Студия';
      if (n > 0) return Number.isInteger(n) || Math.abs(n - Math.round(n)) < 0.001 ? String(Math.round(n)) : fmtNumber(n, 1);
      return null;
    }
    return sanitizeText(value) || null;
  }

  function formatFloor(value) {
    if (value == null || value === '') return null;
    var n = toNum(value);
    if (n != null) return String(n);
    return sanitizeText(value) || null;
  }

  function formatFloorsTotal(value) {
    if (value == null || value === '') return null;
    var n = toNum(value);
    if (n != null) return n > 0 ? String(n) : null;
    return sanitizeText(value) || null;
  }

  function formatYear(value) {
    if (value == null || value === '') return null;
    var n = toNum(value);
    if (n != null) return n > 0 ? String(Math.round(n)) : null;
    return sanitizeText(value) || null;
  }

  function formatDistance(value) {
    var n = toNum(value);
    if (n == null || n < 0) return null;
    if (n < 1000) return fmtNumber(Math.round(n), 0) + '\u00a0м';
    return fmtNumber(n / 1000, 2) + '\u00a0км';
  }

  function formatCoords(lat, lon) {
    var a = toNum(lat);
    var b = toNum(lon);
    if (a == null || b == null) return null;
    if (a < -90 || a > 90 || b < -180 || b > 180) return null;
    if (a === 0 && b === 0) return null;
    return fmtNumber(a, 6) + ', ' + fmtNumber(b, 6);
  }

  function formatDateOnly(value) {
    var d = value ? new Date(value) : null;
    if (!d || isNaN(d.getTime())) return null;
    if (typeof U.fmtDate === 'function') return U.fmtDate(value);
    return d.toLocaleDateString('ru-RU');
  }

  function formatDateTime(value) {
    var d = value ? new Date(value) : null;
    if (!d || isNaN(d.getTime())) return null;
    if (typeof U.fmtDateTime === 'function') return U.fmtDateTime(value);
    return d.toLocaleString('ru-RU');
  }

  /* Compact axis label: «2,1 млн ₽», «700 тыс. ₽», «950 ₽». */
  function formatAxisMoney(value, currency) {
    var n = toNum(value);
    if (n == null) return '';
    var symbol = currency === 'USD' ? '$' : currency === 'EUR' ? '€' : '₽';
    var abs = Math.abs(n);
    var text;
    try {
      if (abs >= 1000000000) text = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 }).format(n / 1000000000) + ' млрд';
      else if (abs >= 1000000) text = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 }).format(n / 1000000) + ' млн';
      else if (abs >= 10000) text = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 }).format(n / 1000) + ' тыс.';
      else text = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 0 }).format(n);
    } catch (error) {
      text = String(Math.round(n));
    }
    return text + '\u00a0' + symbol;
  }

  function formatPercent(value, digits) {
    var n = toNum(value);
    if (n == null) return null;
    var d = digits == null ? 1 : digits;
    return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: d }).format(n) + '%';
  }

  function formatZoom(zoom) {
    var z = toNum(zoom);
    if (z == null) return '1×';
    return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 }).format(z) + '×';
  }

  /* ------------------------------------------------------------------ */
  /* Vocabulary                                                         */
  /* ------------------------------------------------------------------ */

  var PROPERTY_TYPES = {
    apartment: 'Квартира',
    room: 'Комната',
    house: 'Дом / дача',
    land: 'Земельный участок',
    commercial: 'Коммерческая недвижимость',
    garage: 'Гараж / машиноместо',
    parking: 'Парковка',
    car: 'Транспорт',
    vehicle: 'Транспорт',
    other: 'Другое'
  };

  var DEAL_TYPES = { sale: 'Продажа', rent: 'Аренда' };
  var RENT_PERIODS = {
    long: 'Длительная аренда',
    daily: 'Посуточная аренда',
    unknown: 'Срок аренды не указан'
  };

  var SOURCE_NAMES = {
    avito: 'Avito',
    youla: 'Youla',
    cian: 'ЦИАН',
    domclick: 'Домклик',
    yandex: 'Яндекс.Недвижимость',
    n1: 'N1',
    move: 'Move.ru',
    irr: 'IRR.ru',
    realty: 'Realty'
  };

  var UNIT_INFO = {
    RUB_PER_M2: { label: 'Цена за м²', suffix: '/м²' },
    RUB_PER_SOTKA: { label: 'Цена за сотку', suffix: '/сотка' },
    RUB_PER_MONTH: { label: 'Цена за месяц', suffix: '/мес' },
    RUB_PER_DAY: { label: 'Цена за сутки', suffix: '/сутки' }
  };

  var ANALOG_STATUSES = {
    proposed: { label: 'Предложен', tone: 'info' },
    selected: { label: 'Выбран', tone: 'brand' },
    approved: { label: 'Утверждён', tone: 'success' },
    rejected: { label: 'Отклонён', tone: 'danger' },
    excluded: { label: 'Исключён', tone: 'warning' },
    not_used: { label: 'Не используется', tone: 'neutral' },
    conflict: { label: 'Конфликт', tone: 'warning' }
  };

  var CHANGE_LABELS = {
    price: 'Цена',
    area_m2: 'Площадь',
    rooms: 'Комнаты',
    floor: 'Этаж',
    floors_total: 'Этажность',
    year_built: 'Год постройки',
    address: 'Адрес',
    title: 'Заголовок',
    deal_type: 'Тип сделки',
    property_type: 'Тип объекта',
    region: 'Регион',
    city: 'Город',
    district: 'Район'
  };

  function propertyTypeLabel(value) {
    var key = clean(value).toLowerCase();
    if (!key) return 'Тип не указан';
    return PROPERTY_TYPES[key] || sanitizeText(value);
  }

  function dealTypeLabel(value) {
    var key = clean(value).toLowerCase();
    if (!key) return null;
    return DEAL_TYPES[key] || sanitizeText(value);
  }

  function rentPeriodLabel(value) {
    var key = clean(value).toLowerCase();
    if (!key) return null;
    return RENT_PERIODS[key] || sanitizeText(value);
  }

  function dealFullLabel(obj) {
    var deal = dealTypeLabel(obj && obj.deal_type);
    if (!deal) return null;
    if (clean(obj && obj.deal_type).toLowerCase() === 'rent') {
      var period = clean(obj && obj.rent_period).toLowerCase();
      if (period === 'long') return 'Аренда (длительная)';
      if (period === 'daily') return 'Аренда (посуточная)';
    }
    return deal;
  }

  function sourceName(code) {
    var raw = clean(code);
    if (!raw) return 'Источник не указан';
    var key = raw.replace(/^ads:/i, '').toLowerCase();
    if (SOURCE_NAMES[key]) return SOURCE_NAMES[key];
    if (/^source_\d+$/i.test(key)) return 'Источник ' + key.replace(/^source_/i, '');
    return raw;
  }

  function unitInfo(code) {
    var key = clean(code).toUpperCase();
    return UNIT_INFO[key] || null;
  }

  function analogMeta(status) {
    var key = clean(status).toLowerCase();
    return ANALOG_STATUSES[key] || { label: key ? sanitizeText(status) : '—', tone: 'neutral' };
  }

  /* ------------------------------------------------------------------ */
  /* Price block                                                        */
  /* ------------------------------------------------------------------ */

  /* Возвращает всё, что нужно блоку цены: основную цену с суффиксом
     аренды, строки цены за единицу и пропущенные значения. */
  function priceView(obj) {
    var o = obj || {};
    var currency = clean(o.currency) || 'RUB';
    var priceNum = toNum(o.price);
    var priceText = fmtMoney(o.price, currency);
    var unitCode = clean(o.price_unit).toUpperCase();
    var deal = clean(o.deal_type).toLowerCase();
    var period = clean(o.rent_period).toLowerCase();

    var rentSuffix = '';
    if (unitCode === 'RUB_PER_MONTH' || period === 'long') rentSuffix = '/мес';
    else if (unitCode === 'RUB_PER_DAY' || period === 'daily') rentSuffix = '/сутки';
    /* Для продажи цена — полная стоимость объекта; /м² и /сотка идут
       отдельными строками ниже. */
    if (deal === 'sale' && (unitCode === 'RUB_PER_M2' || unitCode === 'RUB_PER_SOTKA')) rentSuffix = '';

    var unitNum = toNum(o.unit_price);
    var ppmNum = toNum(o.price_per_m2);
    var rows = [];
    var shownM2 = false;

    if (unitNum != null && unitNum > 0) {
      var info = unitInfo(unitCode);
      var perPeriod = unitCode === 'RUB_PER_MONTH' || unitCode === 'RUB_PER_DAY' || rentSuffix !== '';
      if (perPeriod) {
        var sameAsPrimary = priceNum != null && Math.abs(unitNum - priceNum) < 0.01;
        if (!sameAsPrimary) {
          rows.push({
            key: 'unit-period',
            label: info ? info.label : 'Цена за период',
            value: fmtMoney(unitNum, currency) + (info ? info.suffix : rentSuffix)
          });
        }
      } else if (unitCode === 'RUB_PER_SOTKA') {
        rows.push({ key: 'unit-sotka', label: 'Цена за сотку', value: fmtMoney(unitNum, currency) + '/сотка' });
      } else if (unitCode === 'RUB_PER_M2') {
        rows.push({ key: 'unit-m2', label: 'Цена за м²', value: fmtMoney(unitNum, currency) + '/м²' });
        shownM2 = true;
      } else {
        rows.push({ key: 'unit-other', label: info ? info.label : 'Цена за единицу', value: fmtMoney(unitNum, currency) + (info ? info.suffix : '') });
        if (info && info.suffix === '/м²') shownM2 = true;
      }
    }

    /* price_per_m2 показываем отдельной строкой, когда цена за м² ещё не
       показана через unit_price (например, у земли unit_price — за сотку,
       а price_per_m2 — за м²). Если unit_price уже за м², не дублируем. */
    if (ppmNum != null && ppmNum > 0 && !shownM2) {
      rows.push({ key: 'ppm', label: 'Цена за м²', value: fmtMoney(ppmNum, currency) + '/м²' });
    }

    return {
      currency: currency,
      priceNum: priceNum,
      priceText: priceText,
      rentSuffix: rentSuffix,
      display: priceText == null ? null : priceText + rentSuffix,
      rows: rows
    };
  }

  /* ------------------------------------------------------------------ */
  /* Actuality                                                          */
  /* ------------------------------------------------------------------ */

  function actualityMeta(actuality, fallbackIsActive) {
    var a = actuality || {};
    var status = clean(a.status).toLowerCase();
    var active = toBool(a.is_active != null ? a.is_active : fallbackIsActive);
    var meta = {
      status: status || 'unknown',
      tone: 'neutral',
      label: 'Актуальность не подтверждена',
      icon: 'help-circle',
      short: 'неизвестно',
      description: ''
    };

    switch (status) {
      case 'confirmed_active':
        meta.tone = 'success';
        meta.label = 'Активно — подтверждено проверкой';
        meta.icon = 'circle-check';
        meta.short = 'активно (проверено)';
        meta.description = 'Последняя проверка актуальности подтвердила, что объявление активно.';
        break;
      case 'confirmed_inactive':
        meta.tone = 'neutral';
        meta.label = 'Не активно — подтверждено проверкой';
        meta.icon = 'circle-alert';
        meta.short = 'не активно (проверено)';
        meta.description = 'Последняя проверка актуальности показала, что объявление не активно.';
        break;
      case 'api_flag_active':
        meta.tone = 'info';
        meta.label = 'Активно по флагу источника';
        meta.icon = 'info';
        meta.short = 'активно (флаг источника)';
        meta.description = 'Статус взят из флага источника; независимая проверка актуальности не проводилась.';
        break;
      case 'api_flag_inactive':
        meta.tone = 'warning';
        meta.label = 'Неактивно по флагу источника';
        meta.icon = 'info';
        meta.short = 'неактивно (флаг источника)';
        meta.description = 'Статус взят из флага источника; независимая проверка актуальности не проводилась.';
        break;
      case 'unknown':
        meta.tone = 'warning';
        meta.label = 'Актуальность не подтверждена';
        meta.icon = 'help-circle';
        meta.short = 'неизвестно';
        meta.description = 'Источник не передал статус объявления, проверок актуальности нет.';
        break;
      default:
        if (active === true) {
          meta.tone = 'info';
          meta.label = 'Активно по данным источника';
          meta.icon = 'info';
          meta.short = 'активно';
        } else if (active === false) {
          meta.tone = 'warning';
          meta.label = 'Неактивно по данным источника';
          meta.icon = 'info';
          meta.short = 'неактивно';
        }
        break;
    }
    meta.isActive = active;
    meta.isActiveText = active === true ? 'да' : active === false ? 'нет' : 'неизвестно';
    return meta;
  }

  function isActiveLabel(value) {
    var b = toBool(value);
    if (b === true) return { label: 'Активно', tone: 'success' };
    if (b === false) return { label: 'Неактивно', tone: 'neutral' };
    return { label: 'неизвестно', tone: 'neutral' };
  }

  /* ------------------------------------------------------------------ */
  /* Normalisation of the DTO                                           */
  /* ------------------------------------------------------------------ */

  function cleanAttrs(list) {
    var out = [];
    (Array.isArray(list) ? list : []).forEach(function (item) {
      if (!item || typeof item !== 'object') return;
      var key = clean(item.key);
      if (!key || isSensitiveKey(key)) return;
      var value = sanitizeText(item.value);
      if (!value) return;
      out.push({ key: key, value: value, group: sanitizeText(item.group) });
    });
    return out;
  }

  function cleanParams(list) {
    var out = [];
    var seen = {};
    (Array.isArray(list) ? list : []).forEach(function (item) {
      if (!item || typeof item !== 'object') return;
      var key = clean(item.key);
      if (!key || isSensitiveKey(key)) return;
      var value = sanitizeText(item.value);
      if (!value) return;
      var pair = key + '\u0000' + value;
      if (seen[pair]) return;
      seen[pair] = true;
      out.push({ key: key, value: value });
    });
    return out;
  }

  function normalizeCard(raw, config) {
    var r = raw && typeof raw === 'object' ? raw : {};
    var cfg = config || {};
    var sourceObj = r.object && typeof r.object === 'object' ? r.object : {};
    var obj = Object.assign({}, sourceObj);

    obj.title = sanitizeText(obj.title);
    obj.description = sanitizeBlock(obj.description);
    obj.address = sanitizeText(obj.address);
    obj.region = sanitizeText(obj.region);
    obj.city = sanitizeText(obj.city);
    obj.district = sanitizeText(obj.district);
    obj.wall_material = sanitizeText(obj.wall_material);
    obj.condition = sanitizeText(obj.condition);
    obj.source_url = safeUrl(obj.source_url);
    obj.photos = safePhotos(obj.photos);
    obj.attributes = cleanAttrs(obj.attributes);
    obj.additional_params = cleanParams(obj.additional_params);
    obj.is_active = toBool(obj.is_active);
    obj.description = obj.description || '';
    if (!obj.category) obj.category = '';

    var history = (Array.isArray(r.history) ? r.history : []).filter(function (x) { return x && typeof x === 'object'; }).map(function (x) {
      return {
        observation_id: clean(x.observation_id),
        observed_at: clean(x.observed_at),
        price: x.price == null ? null : String(x.price),
        area_m2: x.area_m2 == null ? null : String(x.area_m2),
        rooms: x.rooms == null ? null : x.rooms,
        floor: x.floor == null ? null : x.floor,
        title: sanitizeText(x.title),
        address: sanitizeText(x.address),
        is_active: toBool(x.is_active),
        source_url: safeUrl(x.source_url)
      };
    });
    history.sort(function (a, b) {
      var ta = a.observed_at ? Date.parse(a.observed_at) : 0;
      var tb = b.observed_at ? Date.parse(b.observed_at) : 0;
      if (isNaN(ta)) ta = 0;
      if (isNaN(tb)) tb = 0;
      return ta - tb;
    });

    var priceHistory = (Array.isArray(r.price_history) ? r.price_history : []).filter(function (x) { return x && typeof x === 'object'; }).map(function (x) {
      return {
        date: clean(x.date),
        price: x.price == null ? null : String(x.price),
        price_per_m2: x.price_per_m2 == null ? null : String(x.price_per_m2)
      };
    });

    var changes = (Array.isArray(r.changes) ? r.changes : []).filter(function (x) { return x && typeof x === 'object'; }).map(function (x) {
      return {
        field: clean(x.field),
        from: x.from == null ? null : rawText(x.from),
        to: x.to == null ? null : rawText(x.to),
        observed_at: clean(x.observed_at)
      };
    });

    var actualityRaw = r.actuality && typeof r.actuality === 'object' ? r.actuality : {};
    var actuality = {
      is_active: toBool(actualityRaw.is_active != null ? actualityRaw.is_active : obj.is_active),
      status: clean(actualityRaw.status) || 'unknown',
      last_checked_at: clean(actualityRaw.last_checked_at) || null,
      source: clean(actualityRaw.source),
      note: sanitizeText(actualityRaw.note),
      checks: (Array.isArray(actualityRaw.checks) ? actualityRaw.checks : []).filter(function (x) { return x && typeof x === 'object'; }).map(function (x) {
        return { checked_at: clean(x.checked_at), is_actual: toBool(x.is_actual) === true };
      })
    };
    if (actuality.checks.length > 1) {
      actuality.checks.sort(function (a, b) {
        var ta = a.checked_at ? Date.parse(a.checked_at) : 0;
        var tb = b.checked_at ? Date.parse(b.checked_at) : 0;
        if (isNaN(ta)) ta = 0;
        if (isNaN(tb)) tb = 0;
        return tb - ta;
      });
    }

    var duplicates = (Array.isArray(r.duplicates) ? r.duplicates : []).filter(function (x) { return x && typeof x === 'object'; }).map(function (x) {
      return {
        listing_id: clean(x.listing_id),
        title: sanitizeText(x.title),
        price: x.price == null ? null : String(x.price),
        area_m2: x.area_m2 == null ? null : String(x.area_m2),
        rooms: x.rooms == null ? null : x.rooms,
        floor: x.floor == null ? null : x.floor,
        address: sanitizeText(x.address),
        source_code: clean(x.source_code),
        distance_m: toNum(x.distance_m),
        reason: sanitizeText(x.reason),
        score: toNum(x.score)
      };
    });
    /* the current listing can never be its own duplicate */
    var selfId = clean(obj.listing_id);
    if (selfId) duplicates = duplicates.filter(function (d) { return d.listing_id !== selfId; });

    var metaRaw = r.meta && typeof r.meta === 'object' ? r.meta : {};
    var priceStatsRaw = metaRaw.price_stats && typeof metaRaw.price_stats === 'object' ? metaRaw.price_stats : null;
    var meta = {
      fetched_at: clean(metaRaw.fetched_at) || null,
      data_sources: (Array.isArray(metaRaw.data_sources) ? metaRaw.data_sources : []).map(clean).filter(Boolean),
      warnings: (Array.isArray(metaRaw.warnings) ? metaRaw.warnings : []).map(clean).filter(Boolean),
      photo_policy: clean(metaRaw.photo_policy) || DEFAULT_PHOTO_POLICY,
      disclaimer: clean(metaRaw.disclaimer) || DEFAULT_DISCLAIMER,
      first_observed_at: clean(metaRaw.first_observed_at) || null,
      last_observed_at: clean(metaRaw.last_observed_at) || null,
      versions_count: toInt(metaRaw.versions_count) != null ? toInt(metaRaw.versions_count) : history.length,
      requested_id: clean(metaRaw.requested_id) || null,
      resolved_by: clean(metaRaw.resolved_by) || null,
      price_stats: priceStatsRaw ? {
        changes: toInt(priceStatsRaw.changes),
        cuts: toInt(priceStatsRaw.cuts),
        ups: toInt(priceStatsRaw.ups),
        max_cut_pct: toNum(priceStatsRaw.max_cut_pct),
        min_price: priceStatsRaw.min_price == null ? null : String(priceStatsRaw.min_price),
        max_price: priceStatsRaw.max_price == null ? null : String(priceStatsRaw.max_price)
      } : null
    };

    var projectRaw = r.project && typeof r.project === 'object' ? r.project : {};
    var project = {
      id: clean(projectRaw.id) || clean(cfg.projectId),
      revision: (function () {
        var rev = toInt(projectRaw.revision);
        if (rev != null) return rev;
        return toInt(cfg.expectedRevision);
      })()
    };

    var analogRaw = r.analog && typeof r.analog === 'object' ? r.analog : null;
    var analog = analogRaw ? {
      id: clean(analogRaw.id),
      status: clean(analogRaw.status).toLowerCase(),
      selection_reason: sanitizeText(analogRaw.selection_reason),
      score: toNum(analogRaw.score),
      rank: toInt(analogRaw.rank),
      approved_at: clean(analogRaw.approved_at) || null,
      created_at: clean(analogRaw.created_at) || null
    } : null;

    return {
      object: obj,
      history: history,
      price_history: priceHistory,
      changes: changes,
      actuality: actuality,
      duplicates: duplicates,
      meta: meta,
      project: project,
      analog: analog,
      distance_m: toNum(r.distance_m)
    };
  }

  /* ------------------------------------------------------------------ */
  /* URL & photo helpers                                                */
  /* ------------------------------------------------------------------ */

  function safeUrl(value) {
    var text = clean(value);
    if (!text) return '';
    try {
      var base = (typeof window !== 'undefined' && window.location && window.location.href) || 'http://localhost/';
      var url = new URL(text, base);
      if (url.protocol !== 'http:' && url.protocol !== 'https:') return '';
      return url.href;
    } catch (error) {
      return '';
    }
  }

  function safePhotos(list) {
    var out = [];
    var seen = {};
    (Array.isArray(list) ? list : []).forEach(function (item) {
      var url = safeUrl(item);
      if (!url || seen[url]) return;
      seen[url] = true;
      out.push(url);
    });
    return out;
  }

  /* ------------------------------------------------------------------ */
  /* Characteristics by property type                                   */
  /* ------------------------------------------------------------------ */

  var EXCLUDE_AREA = /(кухн|жил|участ|комнат|земл|балкон|лодж|террас|фасад|цокол|мансард|остекл|кровл|кладов|гардероб|сануз|совмещ)/;
  var EXCLUDE_HOUSE_AREA = /(участ|кухн|жил|комнат|земл|балкон|лодж|террас|фасад|цокол|мансард|остекл|кровл)/;
  var EXCLUDE_LAND_AREA = /(дом|квартир|кухн|жил|комнат|помещен|здан|балкон|лодж|террас)/;

  var ALIASES = {
    areaApartment: ['общая площадь', 'площадь квартиры', 'общая площадь квартиры', 'площадь объекта', 'площадь помещения', 'площадь'],
    areaHouse: ['площадь дома', 'общая площадь дома', 'площадь коттеджа', 'площадь объекта', 'площадь'],
    areaLand: ['площадь участка', 'площадь земельного участка', 'общая площадь участка', 'площадь земли', 'размер участка', 'участок', 'площадь'],
    areaRoom: ['площадь комнаты', 'площадь жилой комнаты', 'площадь помещения', 'площадь'],
    areaGeneric: ['общая площадь', 'площадь объекта', 'площадь помещения', 'площадь'],
    living: ['жилая площадь', 'жилая'],
    kitchen: ['площадь кухни', 'кухня'],
    rooms: ['количество комнат', 'комнатность', 'комнаты'],
    floor: ['этаж'],
    floorsTotal: ['этажность', 'этажей в доме', 'количество этажей', 'этажей'],
    houseType: ['тип дома', 'тип здания', 'материал стен', 'стены', 'материал дома', 'вид дома'],
    year: ['год постройки', 'год ввода в эксплуатацию', 'год сдачи дома', 'год сдачи', 'год'],
    repair: ['ремонт', 'отделка', 'состояние'],
    segment: ['вид объекта', 'сегмент рынка', 'сегмент', 'класс жилья', 'класс', 'тип жилья'],
    landArea: ['площадь участка', 'площадь земельного участка', 'общая площадь участка', 'размер участка', 'площадь земли', 'участок'],
    landCategory: ['категория земли', 'категория земель', 'категория участка'],
    permittedUse: ['разрешенное использование', 'вид разрешенного использования', 'разрешенное использование земельного участка', 'вид использования земельного участка', 'виз'],
    purpose: ['назначение', 'назначение объекта', 'вид использования', 'назначение помещения', 'назначение здания'],
    communications: ['коммуникации', 'инженерные коммуникации', 'инженерные сети', 'подведенные коммуникации', 'удобства', 'благоустройство'],
    roomArea: ['площадь комнаты', 'площадь жилой комнаты', 'площадь помещения'],
    apartmentArea: ['площадь квартиры', 'общая площадь квартиры', 'общая площадь'],
    objectType: ['тип объекта', 'вид объекта', 'тип гаража', 'тип строения', 'тип недвижимости', 'вид строения'],
    material: ['материал', 'материал стен', 'стены', 'материал дома', 'материал постройки', 'материал гаража'],
    premisesType: ['тип помещения', 'вид помещения', 'категория помещения'],
    buildingType: ['тип здания', 'тип дома', 'вид здания', 'назначение здания', 'конструктив здания'],
    buildingSpecs: ['характеристики здания', 'описание здания', 'параметры здания', 'характеристика здания'],
    condition: ['состояние', 'ремонт', 'отделка'],
    walls: ['материал стен', 'стены', 'материал дома', 'материал', 'тип дома']
  };

  function findAttr(attrs, used, aliases, exclude) {
    var best = null;
    var normalized = (aliases || []).map(normalizeKey).filter(Boolean);
    (attrs || []).forEach(function (a, idx) {
      if (!a || used[idx]) return;
      var key = rawText(a.key);
      var leaf = key.split(' / ').pop();
      var n = normalizeKey(leaf);
      if (!n || !clean(a.value)) return;
      if (exclude && exclude.test(n)) return;
      for (var i = 0; i < normalized.length; i += 1) {
        var al = normalized[i];
        var score = 0;
        if (n === al) score = 1000 - i;
        else if (n.indexOf(al + ' ') === 0) score = 500 - i;
        else if (n.indexOf(' ' + al + ' ') !== -1) score = 100 - i;
        if (score > 0 && (!best || score > best.score)) best = { attr: a, index: idx, score: score };
      }
    });
    return best;
  }

  function normalizeKey(value) {
    return rawText(value).toLowerCase().replace(/ё/g, 'е').replace(/[^0-9a-zа-я]+/gi, ' ').trim();
  }

  function fieldValue(attrs, used, key, label, primary, formatter, aliases, exclude) {
    var found = aliases ? findAttr(attrs, used, aliases, exclude) : null;
    if (found) used[found.index] = true;
    var raw = primary != null && primary !== '' ? primary : (found ? found.attr.value : null);
    var out = null;
    if (raw != null && raw !== '') {
      out = formatter ? formatter(raw) : (sanitizeText(raw) || null);
    }
    return { key: key, label: label, value: out == null || out === '' ? null : out };
  }

  function resolveCharacteristics(obj) {
    var o = obj || {};
    var attrs = Array.isArray(o.attributes) ? o.attributes : [];
    var used = {};
    var type = clean(o.property_type).toLowerCase();
    var sections = [];

    function section(id, title, fields) {
      if (fields.length) sections.push({ id: id, title: title, fields: fields });
    }

    if (type === 'apartment') {
      section('apartment', 'О квартире', [
        fieldValue(attrs, used, 'total_area', 'Общая площадь', o.area_m2, formatArea, ALIASES.areaApartment, EXCLUDE_AREA),
        fieldValue(attrs, used, 'living_area', 'Жилая площадь', null, formatArea, ALIASES.living),
        fieldValue(attrs, used, 'kitchen_area', 'Площадь кухни', null, formatArea, ALIASES.kitchen),
        fieldValue(attrs, used, 'rooms', 'Комнаты', o.rooms, formatRooms, ALIASES.rooms),
        fieldValue(attrs, used, 'floor', 'Этаж', o.floor, formatFloor, ALIASES.floor),
        fieldValue(attrs, used, 'floors_total', 'Этажность', o.floors_total, formatFloorsTotal, ALIASES.floorsTotal),
        fieldValue(attrs, used, 'house_type', 'Тип дома', o.wall_material, null, ALIASES.houseType),
        fieldValue(attrs, used, 'year_built', 'Год постройки', o.year_built, formatYear, ALIASES.year),
        fieldValue(attrs, used, 'condition', 'Ремонт', o.condition, null, ALIASES.repair),
        fieldValue(attrs, used, 'segment', 'Сегмент', null, null, ALIASES.segment)
      ]);
    } else if (type === 'room') {
      section('room', 'О комнате', [
        fieldValue(attrs, used, 'room_area', 'Площадь комнаты', o.area_m2, formatArea, ALIASES.roomArea, /(кухн|участ|квартир|дом)/),
        fieldValue(attrs, used, 'apartment_area', 'Площадь квартиры', null, formatArea, ALIASES.apartmentArea),
        fieldValue(attrs, used, 'rooms', 'Комнаты', o.rooms, formatRooms, ALIASES.rooms),
        fieldValue(attrs, used, 'floor', 'Этаж', o.floor, formatFloor, ALIASES.floor),
        fieldValue(attrs, used, 'floors_total', 'Этажность', o.floors_total, formatFloorsTotal, ALIASES.floorsTotal),
        fieldValue(attrs, used, 'house_type', 'Тип дома', o.wall_material, null, ALIASES.houseType),
        fieldValue(attrs, used, 'condition', 'Ремонт', o.condition, null, ALIASES.repair)
      ]);
    } else if (type === 'house') {
      section('house', 'О доме и участке', [
        fieldValue(attrs, used, 'house_area', 'Площадь дома', o.area_m2, formatArea, ALIASES.areaHouse, EXCLUDE_HOUSE_AREA),
        fieldValue(attrs, used, 'land_area', 'Площадь участка', null, formatArea, ALIASES.landArea, EXCLUDE_LAND_AREA),
        fieldValue(attrs, used, 'floors_total', 'Этажность', o.floors_total, formatFloorsTotal, ALIASES.floorsTotal),
        fieldValue(attrs, used, 'walls', 'Стены', o.wall_material, null, ALIASES.walls),
        fieldValue(attrs, used, 'communications', 'Коммуникации', null, null, ALIASES.communications),
        fieldValue(attrs, used, 'year_built', 'Год постройки', o.year_built, formatYear, ALIASES.year),
        fieldValue(attrs, used, 'rooms', 'Комнаты', o.rooms, formatRooms, ALIASES.rooms),
        fieldValue(attrs, used, 'condition', 'Состояние', o.condition, null, ALIASES.condition)
      ]);
    } else if (type === 'land') {
      section('land', 'О земельном участке', [
        fieldValue(attrs, used, 'area', 'Площадь', o.area_m2, formatArea, ALIASES.areaLand, EXCLUDE_LAND_AREA),
        fieldValue(attrs, used, 'land_category', 'Категория земли', null, null, ALIASES.landCategory),
        fieldValue(attrs, used, 'permitted_use', 'Разрешённое использование', null, null, ALIASES.permittedUse),
        fieldValue(attrs, used, 'purpose', 'Назначение', null, null, ALIASES.purpose),
        fieldValue(attrs, used, 'communications', 'Коммуникации', null, null, ALIASES.communications),
        fieldValue(attrs, used, 'land_area_attr', 'Площадь участка', null, formatArea, ALIASES.landArea)
      ]);
      /* «Площадь участка» — уточняющая строка: показываем только если она
         реально есть в attributes, иначе не дублируем «Площадь». */
      var landSection = sections[sections.length - 1];
      if (landSection) {
        landSection.fields = landSection.fields.filter(function (f) {
          return f.key !== 'land_area_attr' || f.value != null;
        });
      }
    } else if (type === 'commercial') {
      section('commercial', 'Основное', [
        fieldValue(attrs, used, 'purpose', 'Назначение', null, null, ALIASES.purpose),
        fieldValue(attrs, used, 'area', 'Площадь', o.area_m2, formatArea, ALIASES.areaGeneric, EXCLUDE_AREA),
        fieldValue(attrs, used, 'floor', 'Этаж', o.floor, formatFloor, ALIASES.floor),
        fieldValue(attrs, used, 'premises_type', 'Тип помещения', null, null, ALIASES.premisesType),
        fieldValue(attrs, used, 'condition', 'Состояние', o.condition, null, ALIASES.condition),
        fieldValue(attrs, used, 'communications', 'Коммуникации', null, null, ALIASES.communications)
      ]);
      section('commercial-building', 'Характеристики здания', [
        fieldValue(attrs, used, 'building_type', 'Тип здания', null, null, ALIASES.buildingType),
        fieldValue(attrs, used, 'floors_total', 'Этажность', o.floors_total, formatFloorsTotal, ALIASES.floorsTotal),
        fieldValue(attrs, used, 'year_built', 'Год постройки', o.year_built, formatYear, ALIASES.year),
        fieldValue(attrs, used, 'walls', 'Стены', o.wall_material, null, ALIASES.walls),
        fieldValue(attrs, used, 'building_specs', 'Характеристики здания', null, null, ALIASES.buildingSpecs)
      ]);
    } else if (type === 'garage') {
      section('garage', 'О гараже', [
        fieldValue(attrs, used, 'area', 'Площадь', o.area_m2, formatArea, ALIASES.areaGeneric, EXCLUDE_AREA),
        fieldValue(attrs, used, 'object_type', 'Тип объекта', null, null, ALIASES.objectType),
        fieldValue(attrs, used, 'material', 'Материал', o.wall_material, null, ALIASES.material),
        fieldValue(attrs, used, 'communications', 'Коммуникации', null, null, ALIASES.communications)
      ]);
    } else {
      section('other', 'Характеристики', [
        fieldValue(attrs, used, 'area', 'Площадь', o.area_m2, formatArea, ALIASES.areaGeneric, EXCLUDE_AREA),
        fieldValue(attrs, used, 'rooms', 'Комнаты', o.rooms, formatRooms, ALIASES.rooms),
        fieldValue(attrs, used, 'floor', 'Этаж', o.floor, formatFloor, ALIASES.floor),
        fieldValue(attrs, used, 'floors_total', 'Этажность', o.floors_total, formatFloorsTotal, ALIASES.floorsTotal),
        fieldValue(attrs, used, 'year_built', 'Год постройки', o.year_built, formatYear, ALIASES.year),
        fieldValue(attrs, used, 'condition', 'Состояние', o.condition, null, ALIASES.condition),
        fieldValue(attrs, used, 'walls', 'Стены', o.wall_material, null, ALIASES.walls),
        fieldValue(attrs, used, 'object_type', 'Тип объекта', null, null, ALIASES.objectType)
      ]);
      if (!sections.length) section('other', 'Характеристики', []);
    }
    return { sections: sections, used: used };
  }

  function extraAttributeGroups(attrs, used) {
    var groups = {};
    var order = [];
    (Array.isArray(attrs) ? attrs : []).forEach(function (a, idx) {
      if (used && used[idx]) return;
      if (!a) return;
      var key = clean(a.key);
      var value = clean(a.value);
      if (!key || !value) return;
      var groupName = clean(a.group) || 'Прочие параметры';
      if (!groups[groupName]) { groups[groupName] = { name: groupName, items: [] }; order.push(groupName); }
      groups[groupName].items.push({ key: key.split(' / ').pop() || key, value: value });
    });
    return order.map(function (name) { return groups[name]; });
  }

  function filterParams(params) {
    return cleanParams(params);
  }

  /* ------------------------------------------------------------------ */
  /* Price history                                                      */
  /* ------------------------------------------------------------------ */

  function buildPriceHistory(priceHistory, meta, obj) {
    var raw = Array.isArray(priceHistory) ? priceHistory : [];
    var points = [];
    raw.forEach(function (p, idx) {
      if (!p) return;
      var ts = p.date ? Date.parse(p.date) : NaN;
      if (isNaN(ts)) return;
      var price = toNum(p.price);
      var ppm = toNum(p.price_per_m2);
      points.push({
        rawIndex: idx,
        ts: ts,
        date: p.date,
        dateLabel: formatDateOnly(p.date) || '—',
        dateTimeLabel: formatDateTime(p.date) || '—',
        price: price,
        priceRaw: p.price,
        priceText: fmtMoney(p.price, obj && obj.currency),
        ppm: ppm,
        ppmRaw: p.price_per_m2,
        ppmText: fmtMoney(p.price_per_m2, obj && obj.currency)
      });
    });
    points.sort(function (a, b) { return a.ts - b.ts; });
    var valid = points.filter(function (p) { return p.price != null; });

    var minPoint = null;
    var maxPoint = null;
    var jumps = [];
    var prevPrice = null;
    var prevPoint = null;
    valid.forEach(function (p, i) {
      p.index = i;
      if (!minPoint || p.price < minPoint.price) minPoint = p;
      if (!maxPoint || p.price > maxPoint.price) maxPoint = p;
      if (prevPrice != null && p.price !== prevPrice) {
        var delta = p.price - prevPrice;
        jumps.push({
          date: p.date,
          dateLabel: p.dateLabel,
          dateTimeLabel: p.dateTimeLabel,
          from: prevPrice,
          to: p.price,
          fromRaw: prevPoint.priceRaw,
          toRaw: p.priceRaw,
          delta: delta,
          pct: prevPrice !== 0 ? (delta / prevPrice) * 100 : null,
          dir: delta > 0 ? 'up' : 'down',
          index: i
        });
      }
      prevPrice = p.price;
      prevPoint = p;
    });

    var computed = {
      changes: jumps.length,
      cuts: jumps.filter(function (j) { return j.dir === 'down'; }).length,
      ups: jumps.filter(function (j) { return j.dir === 'up'; }).length,
      maxCutPct: 0,
      minPrice: minPoint ? minPoint.priceRaw : null,
      maxPrice: maxPoint ? maxPoint.priceRaw : null
    };
    jumps.forEach(function (j) {
      if (j.dir === 'down' && j.pct != null) {
        var cut = Math.abs(j.pct);
        if (cut > computed.maxCutPct) computed.maxCutPct = cut;
      }
    });

    var stats = computed;
    var ps = meta && meta.price_stats;
    if (ps && typeof ps === 'object') {
      stats = {
        changes: ps.changes != null ? ps.changes : computed.changes,
        cuts: ps.cuts != null ? ps.cuts : computed.cuts,
        ups: ps.ups != null ? ps.ups : computed.ups,
        maxCutPct: ps.max_cut_pct != null ? ps.max_cut_pct : computed.maxCutPct,
        minPrice: ps.min_price != null ? ps.min_price : computed.minPrice,
        maxPrice: ps.max_price != null ? ps.max_price : computed.maxPrice
      };
    }

    return {
      rawCount: raw.length,
      points: valid,
      allPoints: points,
      hasChart: valid.length >= 2,
      min: minPoint ? minPoint.price : null,
      max: maxPoint ? maxPoint.price : null,
      minRaw: computed.minPrice,
      maxRaw: computed.maxPrice,
      minPoint: minPoint,
      maxPoint: maxPoint,
      jumps: jumps,
      stats: stats,
      first: valid.length ? valid[0] : null,
      last: valid.length ? valid[valid.length - 1] : null
    };
  }

  /* ------------------------------------------------------------------ */
  /* Changes                                                            */
  /* ------------------------------------------------------------------ */

  function changeLabel(field) {
    var key = clean(field);
    if (!key) return 'Поле';
    if (CHANGE_LABELS[key]) return CHANGE_LABELS[key];
    return U && typeof U.humanizeKey === 'function' ? U.humanizeKey(key) : key;
  }

  function formatChangeValue(field, value, obj) {
    if (value == null || value === '') return '—';
    var key = clean(field).toLowerCase();
    var cur = obj && obj.currency;
    if (key === 'price') return fmtMoney(value, cur) || sanitizeText(value);
    if (key === 'area_m2') return formatArea(value) || sanitizeText(value);
    if (key === 'rooms') return formatRooms(value) || sanitizeText(value);
    if (key === 'floor') return formatFloor(value) || sanitizeText(value);
    if (key === 'floors_total') return formatFloorsTotal(value) || sanitizeText(value);
    if (key === 'year_built') return formatYear(value) || sanitizeText(value);
    if (key === 'deal_type') return dealTypeLabel(value) || sanitizeText(value);
    if (key === 'property_type') return propertyTypeLabel(value);
    return sanitizeText(value);
  }

  /* ------------------------------------------------------------------ */
  /* Compare storage (bridge with compare-utils.js / ProjectCompare)     */
  /* ------------------------------------------------------------------ */

  var COMPARE_PREFIX = 'ocenka.compare.ids.';

  function compareStorageKey(projectId) {
    return COMPARE_PREFIX + String(projectId == null ? '' : projectId);
  }

  function readCompareIds(projectId) {
    try {
      var raw = window.localStorage.getItem(compareStorageKey(projectId));
      if (!raw) return [];
      var parsed = JSON.parse(raw);
      if (!Array.isArray(parsed)) return [];
      var out = [];
      parsed.forEach(function (value) {
        var text = value == null ? '' : String(value).trim();
        if (text && out.indexOf(text) === -1) out.push(text);
      });
      return out;
    } catch (error) {
      return [];
    }
  }

  function writeCompareIds(projectId, ids) {
    var cleanIds = [];
    (Array.isArray(ids) ? ids : []).forEach(function (value) {
      var text = value == null ? '' : String(value).trim();
      if (text && cleanIds.indexOf(text) === -1) cleanIds.push(text);
    });
    try {
      if (cleanIds.length) window.localStorage.setItem(compareStorageKey(projectId), JSON.stringify(cleanIds));
      else window.localStorage.removeItem(compareStorageKey(projectId));
      return { ok: true, ids: cleanIds };
    } catch (error) {
      return { ok: false, ids: cleanIds };
    }
  }

  function addCompareId(projectId, id) {
    var text = id == null ? '' : String(id).trim();
    if (!text) return { ok: false, added: false, ids: readCompareIds(projectId) };
    var ids = readCompareIds(projectId);
    var added = ids.indexOf(text) === -1;
    if (added) ids.push(text);
    var write = writeCompareIds(projectId, ids);
    return { ok: write.ok, added: added, ids: write.ids };
  }

  /* ------------------------------------------------------------------ */
  /* Error views                                                         */
  /* ------------------------------------------------------------------ */

  function errorMessage(error) {
    if (!error) return 'Неизвестная ошибка.';
    try {
      if (window.API && typeof window.API.errorText === 'function') {
        var text = window.API.errorText(error);
        if (text) return text;
      }
    } catch (e) { /* noop */ }
    return clean(error.message || error.detail || error.title) || 'Не удалось выполнить запрос.';
  }

  function errorMeta(error) {
    if (!error) return '';
    var parts = [];
    if (error.status) parts.push('HTTP ' + error.status);
    if (error.code) parts.push(String(error.code));
    if (error.traceId) parts.push('trace_id: ' + error.traceId);
    return parts.join(' · ');
  }

  function loadErrorView(error) {
    var status = error && error.status ? Number(error.status) : 0;
    var code = clean(error && error.code);
    var title = 'Не удалось загрузить карточку объекта';
    if (status === 404) title = 'Объект не найден (404)';
    else if (status === 409) title = 'Конфликт данных (409)';
    else if (status === 422) title = 'Некорректный запрос (422)';
    else if (status >= 500) title = 'Сервис временно недоступен (' + status + ')';
    else if (status === 401 || status === 403) title = status === 401 ? 'Требуется вход в систему (401)' : 'Недостаточно прав (403)';
    else if (code === 'network_error') title = 'Нет связи с сервером';
    else if (code === 'timeout') title = 'Сервер не ответил вовремя';
    var message = errorMessage(error);
    if (status === 404 && !/404/.test(message)) {
      message = message + ' Объявление могло быть удалено из локальной базы или ещё не загружено Market.';
    }
    if (status === 422 && !/422/.test(message)) {
      message = message + ' Проверьте идентификатор объекта или повторите запрос позже.';
    }
    if (status >= 500 && !/позже|временно|недоступ/i.test(message)) {
      message = message + ' Повторите попытку позже.';
    }
    return { title: title, message: message, meta: errorMeta(error), status: status, code: code };
  }

  function actionErrorView(error, action) {
    var status = error && error.status ? Number(error.status) : 0;
    var code = clean(error && error.code);
    var title = 'Не удалось выполнить действие';
    if (status === 404) title = 'Объект или аналог не найден (404)';
    else if (status === 409) title = 'Действие конфликтует с состоянием проекта (409)';
    else if (status === 422) title = 'Некорректные данные действия (422)';
    else if (status >= 500) title = 'Ошибка сервера (' + status + ')';
    else if (status === 403) title = 'Недостаточно прав (403)';
    else if (status === 401) title = 'Сессия истекла (401)';
    else if (code === 'network_error') title = 'Нет связи с сервером';
    else if (code === 'timeout') title = 'Сервер не ответил вовремя';
    return { title: title, message: errorMessage(error), meta: errorMeta(error), status: status, code: code };
  }

  /* ------------------------------------------------------------------ */
  /* Export                                                            */
  /* ------------------------------------------------------------------ */

  window.CardUtils = {
    MISSING: MISSING,
    SALE_CAVEAT: SALE_CAVEAT,
    DEFAULT_PHOTO_POLICY: DEFAULT_PHOTO_POLICY,
    DEFAULT_DISCLAIMER: DEFAULT_DISCLAIMER,
    SENSITIVE_KEY_RE: SENSITIVE_KEY_RE,
    rawText: rawText,
    clean: clean,
    blockText: blockText,
    maskContacts: maskContacts,
    isSensitiveKey: isSensitiveKey,
    sanitizeText: sanitizeText,
    sanitizeBlock: sanitizeBlock,
    toNum: toNum,
    toInt: toInt,
    toBool: toBool,
    normalizeKey: normalizeKey,
    fmtNumber: fmtNumber,
    fmtMoney: fmtMoney,
    formatArea: formatArea,
    formatRooms: formatRooms,
    formatRoomsShort: formatRoomsShort,
    formatFloor: formatFloor,
    formatFloorsTotal: formatFloorsTotal,
    formatYear: formatYear,
    formatDistance: formatDistance,
    formatCoords: formatCoords,
    formatDateOnly: formatDateOnly,
    formatDateTime: formatDateTime,
    formatAxisMoney: formatAxisMoney,
    formatPercent: formatPercent,
    formatZoom: formatZoom,
    propertyTypeLabel: propertyTypeLabel,
    dealTypeLabel: dealTypeLabel,
    rentPeriodLabel: rentPeriodLabel,
    dealFullLabel: dealFullLabel,
    sourceName: sourceName,
    unitInfo: unitInfo,
    analogMeta: analogMeta,
    actualityMeta: actualityMeta,
    isActiveLabel: isActiveLabel,
    priceView: priceView,
    normalizeCard: normalizeCard,
    resolveCharacteristics: resolveCharacteristics,
    extraAttributeGroups: extraAttributeGroups,
    filterParams: filterParams,
    buildPriceHistory: buildPriceHistory,
    changeLabel: changeLabel,
    formatChangeValue: formatChangeValue,
    changeLabels: CHANGE_LABELS,
    compareStorageKey: compareStorageKey,
    readCompareIds: readCompareIds,
    writeCompareIds: writeCompareIds,
    addCompareId: addCompareId,
    safeUrl: safeUrl,
    safePhotos: safePhotos,
    errorMessage: errorMessage,
    errorMeta: errorMeta,
    loadErrorView: loadErrorView,
    actionErrorView: actionErrorView
  };
})();
