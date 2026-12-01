/* =====================================================================
   Ocenka Platform — shared helpers (formatting, labels, validation).
   Plain ES2019, no build step. Attached to window.U.
   ===================================================================== */
(function () {
  'use strict';

  /* ---------------- Labels (Russian UI vocabulary) ---------------- */

  var PROJECT_STATUS = {
    DRAFT: 'Черновик',
    EVIDENCE_REVIEW: 'Проверка фактов',
    COMPARABLE_REVIEW: 'Подбор аналогов',
    CALCULATING: 'Расчёт',
    CALCULATION_REVIEW: 'Проверка расчёта',
    DRAFTING: 'Подготовка отчёта',
    VALIDATING: 'Проверка отчёта',
    REPORT_REVIEW: 'Согласование отчёта',
    FINALIZING: 'Финализация',
    FINALIZED: 'Утверждён',
    ARCHIVED: 'В архиве'
  };

  var PROJECT_STAGES = [
    'DRAFT',
    'EVIDENCE_REVIEW',
    'COMPARABLE_REVIEW',
    'CALCULATING',
    'CALCULATION_REVIEW',
    'DRAFTING',
    'VALIDATING',
    'REPORT_REVIEW',
    'FINALIZING',
    'FINALIZED'
  ];

  var STATUS_TONE = {
    DRAFT: 'neutral',
    EVIDENCE_REVIEW: 'info',
    COMPARABLE_REVIEW: 'brand',
    CALCULATING: 'info',
    CALCULATION_REVIEW: 'warning',
    DRAFTING: 'brand',
    VALIDATING: 'warning',
    REPORT_REVIEW: 'warning',
    FINALIZING: 'warning',
    FINALIZED: 'success',
    ARCHIVED: 'neutral'
  };

  var REVIEW_STATUS = {
    proposed: 'Предложен',
    approved: 'Утверждён',
    rejected: 'Отклонён',
    conflict: 'Конфликт'
  };

  var REVIEW_TONE = {
    proposed: 'neutral',
    approved: 'success',
    rejected: 'danger',
    conflict: 'warning'
  };

  var JOB_STATUS = {
    queued: 'В очереди',
    running: 'Выполняется',
    succeeded: 'Завершено',
    failed: 'Ошибка',
    cancel_requested: 'Отмена запрошена',
    cancelled: 'Отменено'
  };

  var JOB_TONE = {
    queued: 'neutral',
    running: 'info',
    succeeded: 'success',
    failed: 'danger',
    cancel_requested: 'warning',
    cancelled: 'neutral'
  };

  var JOB_TERMINAL = ['succeeded', 'failed', 'cancelled'];

  var DOC_STATUS = { pending: 'Принят', available: 'Доступен', rejected: 'Отклонён' };
  var DOC_TONE = { pending: 'warning', available: 'success', rejected: 'danger' };

  var CALC_STATUS = { computed: 'Рассчитан', approved: 'Утверждён', superseded: 'Устарел' };
  var CALC_TONE = { computed: 'info', approved: 'success', superseded: 'neutral' };

  var VALIDATION_STATUS = { passed: 'Пройдена', failed: 'Ошибки', warnings: 'Предупреждения' };
  var VALIDATION_TONE = { passed: 'success', failed: 'danger', warnings: 'warning' };

  var REPORT_STATUS = { queued: 'В очереди', rendering: 'Формируется', ready: 'Готов', failed: 'Ошибка' };
  var REPORT_TONE = { queued: 'neutral', rendering: 'info', ready: 'success', failed: 'danger' };

  var SEVERITY = { error: 'Ошибка', warning: 'Предупреждение', info: 'Информация' };
  var SEVERITY_TONE = { error: 'danger', warning: 'warning', info: 'info' };
  var SEVERITY_ICON = { error: 'circle-alert', warning: 'triangle-alert', info: 'info' };

  var SOURCE_TYPE = {
    document: 'Документ',
    manual: 'Ручной ввод',
    market: 'Рынок',
    calculation: 'Расчёт'
  };

  var VALUE_TYPE = {
    string: 'Текст',
    number: 'Число',
    money: 'Денежная сумма',
    date: 'Дата',
    bool: 'Да/Нет',
    enum: 'Перечисление'
  };

  var ASSET_KIND = {
    residential_house: 'Жилой дом',
    apartment: 'Квартира',
    commercial: 'Коммерческое помещение',
    land: 'Земельный участок',
    other: 'Прочее'
  };

  var ROLE = {
    platform_admin: 'Администратор платформы',
    org_admin: 'Администратор организации',
    appraiser: 'Оценщик',
    reviewer: 'Проверяющий'
  };

  var ROLE_SHORT = {
    platform_admin: 'Платформа',
    org_admin: 'Админ',
    appraiser: 'Оценщик',
    reviewer: 'Проверяющий'
  };

  var MEMBER_STATUS = { invited: 'Приглашён', active: 'Активен', disabled: 'Отключён' };
  var MEMBER_TONE = { invited: 'warning', active: 'success', disabled: 'neutral' };

  var LICENSE_STATUS = { assigned: 'Назначена', revoked: 'Отозвана', none: 'Нет лицензии' };
  var LICENSE_TONE = { assigned: 'success', revoked: 'danger', none: 'neutral' };

  var SUBSCRIPTION_STATUS = {
    trial: 'Пробный период',
    active: 'Активна',
    past_due: 'Просрочена',
    cancelled: 'Отменена'
  };

  var SUBSCRIPTION_TONE = {
    trial: 'info',
    active: 'success',
    past_due: 'danger',
    cancelled: 'neutral'
  };

  var ORG_STATUS = { active: 'Активна', suspended: 'Приостановлена' };

  var REVIEW_SUBJECT = {
    evidence: 'Факт',
    comparable: 'Аналог',
    calculation: 'Расчёт',
    draft: 'Черновик',
    report: 'Отчёт'
  };

  var APPROACH = { comparative: 'Сравнительный', income: 'Доходный', cost: 'Затратный' };

  var TEMPLATE_LABEL = 'Отчёт об оценке (шаблон по умолчанию)';

  /* ---------------- Formatting ---------------- */

  var dateFormatter = null;
  var dateTimeFormatter = null;

  function getDateFormatter(withTime) {
    if (withTime) {
      if (!dateTimeFormatter) {
        dateTimeFormatter = new Intl.DateTimeFormat('ru-RU', {
          day: '2-digit',
          month: '2-digit',
          year: 'numeric',
          hour: '2-digit',
          minute: '2-digit'
        });
      }
      return dateTimeFormatter;
    }
    if (!dateFormatter) {
      dateFormatter = new Intl.DateTimeFormat('ru-RU', { day: '2-digit', month: '2-digit', year: 'numeric' });
    }
    return dateFormatter;
  }

  function parseDate(value) {
    if (!value) return null;
    var date = value instanceof Date ? value : new Date(value);
    return isNaN(date.getTime()) ? null : date;
  }

  function fmtDate(value) {
    var date = parseDate(value);
    return date ? getDateFormatter(false).format(date) : '—';
  }

  function fmtDateTime(value) {
    var date = parseDate(value);
    return date ? getDateFormatter(true).format(date) : '—';
  }

  function fmtNumber(value, maximumFractionDigits) {
    if (value == null || value === '') return '—';
    var num = typeof value === 'number' ? value : Number(String(value).replace(',', '.'));
    if (!isFinite(num)) return String(value);
    return new Intl.NumberFormat('ru-RU', {
      maximumFractionDigits: maximumFractionDigits == null ? 2 : maximumFractionDigits
    }).format(num);
  }

  var CURRENCY_SYMBOL = { RUB: '₽', USD: '$', EUR: '€', KZT: '₸', BYN: 'Br' };

  function fmtMoney(value, currency) {
    if (value == null || value === '') return '—';
    var symbol = currency ? CURRENCY_SYMBOL[currency] || currency : '';
    return fmtNumber(value, 2) + (symbol ? '\u00A0' + symbol : '');
  }

  function fmtBytes(value) {
    var bytes = Number(value);
    if (!isFinite(bytes) || bytes < 0) return '—';
    if (bytes < 1024) return bytes + ' Б';
    var units = ['КБ', 'МБ', 'ГБ', 'ТБ'];
    var size = bytes / 1024;
    var index = 0;
    while (size >= 1024 && index < units.length - 1) {
      size /= 1024;
      index += 1;
    }
    return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 }).format(size) + '\u00A0' + units[index];
  }

  function fmtPercent(value, digits) {
    var num = Number(value);
    if (!isFinite(num)) return '—';
    return new Intl.NumberFormat('ru-RU', {
      maximumFractionDigits: digits == null ? 0 : digits
    }).format(num) + '%';
  }

  function fmtScore(value) {
    var num = Number(value);
    if (!isFinite(num)) return '—';
    return new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 3 }).format(num);
  }

  function fmtRevision(value) {
    var num = Number(value);
    return isFinite(num) && num > 0 ? 'r' + num : '—';
  }

  function shortId(value, length) {
    var text = String(value == null ? '' : value);
    if (!text) return '—';
    var limit = length == null ? 8 : length;
    return text.length > limit ? text.slice(0, limit) + '…' : text;
  }

  function plural(count, one, few, many) {
    var num = Math.abs(Number(count) || 0);
    var mod10 = num % 10;
    var mod100 = num % 100;
    if (mod10 === 1 && mod100 !== 11) return one;
    if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) return few;
    return many;
  }

  function humanLabel(map, key, fallback) {
    if (key == null || key === '') return fallback == null ? '—' : fallback;
    return Object.prototype.hasOwnProperty.call(map, key) ? map[key] : String(key);
  }

  /* ---------------- Text rendering helpers ---------------- */

  function asText(value) {
    if (value == null) return '';
    if (typeof value === 'string') return value;
    if (typeof value === 'number' || typeof value === 'boolean') return String(value);
    try {
      return JSON.stringify(value);
    } catch (error) {
      return String(value);
    }
  }

  function humanizeKey(key) {
    var text = String(key || '').replace(/[_.]+/g, ' ').trim();
    if (!text) return '';
    return text.charAt(0).toUpperCase() + text.slice(1);
  }

  /* Renders an unknown server object as readable key/value pairs. Nested
     values are stringified; nothing is injected as HTML. */
  function objectEntries(value) {
    if (!value || typeof value !== 'object') return [];
    return Object.keys(value).map(function (key) {
      return { key: key, label: humanizeKey(key), value: value[key] };
    });
  }

  function valueSummary(value) {
    if (value == null || value === '') return '—';
    if (typeof value === 'boolean') return value ? 'Да' : 'Нет';
    if (Array.isArray(value)) return value.map(valueSummary).join(', ');
    if (typeof value === 'object') return asText(value);
    return String(value);
  }

  /* Safe external link: only http/https, empty string otherwise. */
  function safeExternalUrl(value) {
    try {
      var url = new URL(String(value || ''), window.location.href);
      return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : '';
    } catch (error) {
      return '';
    }
  }

  function safeFileName(value, fallback) {
    var cleaned = String(value || '')
      .replace(/[<>:"/\\|?*\u0000-\u001f]/g, '-')
      .replace(/\s+/g, ' ')
      .trim()
      .slice(0, 120);
    return cleaned || fallback || 'download';
  }

  function downloadBlob(blob, fileName) {
    var url = URL.createObjectURL(blob);
    var link = document.createElement('a');
    try {
      link.href = url;
      link.download = safeFileName(fileName);
      link.rel = 'noopener';
      document.body.appendChild(link);
      link.click();
    } finally {
      window.setTimeout(function () {
        link.remove();
        URL.revokeObjectURL(url);
      }, 0);
    }
  }

  function filenameFromDisposition(header, fallback) {
    if (!header) return fallback || 'download';
    var utf8 = /filename\*=UTF-8''([^;]+)/i.exec(header);
    if (utf8 && utf8[1]) {
      try {
        return decodeURIComponent(utf8[1].trim().replace(/^"|"$/g, ''));
      } catch (error) {
        /* fall through */
      }
    }
    var plain = /filename="?([^";]+)"?/i.exec(header);
    return plain && plain[1] ? plain[1].trim() : fallback || 'download';
  }

  /* ---------------- Validation primitives ---------------- */

  var UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
  var FIELD_KEY_RE = /^[a-z][a-z0-9_.]{1,63}$/;
  var DATE_RE = /^\d{4}-\d{2}-\d{2}$/;
  var EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
  var DECIMAL_RE = /^-?\d+(\.\d+)?$/;
  var AREA_RE = /^\d+(\.\d{1,2})?$/;

  function isUuid(value) {
    return UUID_RE.test(String(value || '').trim());
  }

  function isDateISO(value) {
    if (!DATE_RE.test(String(value || ''))) return false;
    return parseDate(value + 'T00:00:00Z') != null;
  }

  function empty(value) {
    return value == null || String(value).trim() === '';
  }

  function maxLength(value) {
    return String(value == null ? '' : value).length;
  }

  function toIsoDate(value) {
    if (!value) return null;
    if (DATE_RE.test(String(value))) return String(value);
    var date = parseDate(value);
    if (!date) return null;
    var month = String(date.getMonth() + 1).padStart(2, '0');
    var day = String(date.getDate()).padStart(2, '0');
    return date.getFullYear() + '-' + month + '-' + day;
  }

  function toDateTimeLocal(value) {
    var date = parseDate(value);
    if (!date) return '';
    var pad = function (num) { return String(num).padStart(2, '0'); };
    return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate()) +
      'T' + pad(date.getHours()) + ':' + pad(date.getMinutes());
  }

  /* Server time (UTC ISO) from a datetime-local input value. */
  function fromDateTimeLocal(value) {
    if (!value) return '';
    var date = new Date(value);
    return isNaN(date.getTime()) ? '' : date.toISOString();
  }

  function debounce(fn, wait) {
    var timer = null;
    function wrapped() {
      var args = arguments;
      var self = this;
      window.clearTimeout(timer);
      timer = window.setTimeout(function () { fn.apply(self, args); }, wait);
    }
    wrapped.cancel = function () {
      window.clearTimeout(timer);
    };
    return wrapped;
  }

  function cx() {
    var parts = [];
    for (var i = 0; i < arguments.length; i += 1) {
      var arg = arguments[i];
      if (!arg) continue;
      if (typeof arg === 'string') parts.push(arg);
      else if (Array.isArray(arg)) parts.push(cx.apply(null, arg));
      else if (typeof arg === 'object') {
        Object.keys(arg).forEach(function (key) { if (arg[key]) parts.push(key); });
      }
    }
    return parts.join(' ');
  }

  window.U = {
    PROJECT_STATUS: PROJECT_STATUS,
    PROJECT_STAGES: PROJECT_STAGES,
    STATUS_TONE: STATUS_TONE,
    REVIEW_STATUS: REVIEW_STATUS,
    REVIEW_TONE: REVIEW_TONE,
    JOB_STATUS: JOB_STATUS,
    JOB_TONE: JOB_TONE,
    JOB_TERMINAL: JOB_TERMINAL,
    DOC_STATUS: DOC_STATUS,
    DOC_TONE: DOC_TONE,
    CALC_STATUS: CALC_STATUS,
    CALC_TONE: CALC_TONE,
    VALIDATION_STATUS: VALIDATION_STATUS,
    VALIDATION_TONE: VALIDATION_TONE,
    REPORT_STATUS: REPORT_STATUS,
    REPORT_TONE: REPORT_TONE,
    SEVERITY: SEVERITY,
    SEVERITY_TONE: SEVERITY_TONE,
    SEVERITY_ICON: SEVERITY_ICON,
    SOURCE_TYPE: SOURCE_TYPE,
    VALUE_TYPE: VALUE_TYPE,
    ASSET_KIND: ASSET_KIND,
    ROLE: ROLE,
    ROLE_SHORT: ROLE_SHORT,
    MEMBER_STATUS: MEMBER_STATUS,
    MEMBER_TONE: MEMBER_TONE,
    LICENSE_STATUS: LICENSE_STATUS,
    LICENSE_TONE: LICENSE_TONE,
    SUBSCRIPTION_STATUS: SUBSCRIPTION_STATUS,
    SUBSCRIPTION_TONE: SUBSCRIPTION_TONE,
    ORG_STATUS: ORG_STATUS,
    REVIEW_SUBJECT: REVIEW_SUBJECT,
    APPROACH: APPROACH,
    TEMPLATE_LABEL: TEMPLATE_LABEL,
    fmtDate: fmtDate,
    fmtDateTime: fmtDateTime,
    fmtNumber: fmtNumber,
    fmtMoney: fmtMoney,
    fmtBytes: fmtBytes,
    fmtPercent: fmtPercent,
    fmtScore: fmtScore,
    fmtRevision: fmtRevision,
    shortId: shortId,
    plural: plural,
    humanLabel: humanLabel,
    asText: asText,
    humanizeKey: humanizeKey,
    objectEntries: objectEntries,
    valueSummary: valueSummary,
    safeExternalUrl: safeExternalUrl,
    safeFileName: safeFileName,
    downloadBlob: downloadBlob,
    filenameFromDisposition: filenameFromDisposition,
    isUuid: isUuid,
    isDateISO: isDateISO,
    empty: empty,
    maxLength: maxLength,
    toIsoDate: toIsoDate,
    toDateTimeLocal: toDateTimeLocal,
    fromDateTimeLocal: fromDateTimeLocal,
    debounce: debounce,
    cx: cx,
    UUID_RE: UUID_RE,
    FIELD_KEY_RE: FIELD_KEY_RE,
    DATE_RE: DATE_RE,
    EMAIL_RE: EMAIL_RE,
    DECIMAL_RE: DECIMAL_RE,
    AREA_RE: AREA_RE
  };
})();
