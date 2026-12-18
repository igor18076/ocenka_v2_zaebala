/* =====================================================================
   Ocenka Platform — shared helpers for the «Методики» screen and the
   calculation run window. Plain JS (no JSX) so it can be loaded before
   the Babel-transpiled screens. Exposed as window.MethodsCommon.

   Contains:
   - parameter field metadata for cost / income / combined methods
   - initial values (saved project params + legacy documented defaults)
   - form values <-> POST readiness / PUT method / POST calculations
   - debounced readiness hook (POST /projects/{id}/readiness)
   - NCS tables loader + row pickers (cost.n / cost.m / rate_code and k_*)
   - shared ParameterFields component
   - shared ReadinessPanel component
   - action -> project tab mapping and error helpers
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  // window.P (primitives.jsx) is a Babel-transformed script and is not yet executed
  // when this plain script loads, so primitives are resolved lazily at render time.
  var API = window.API;

  var DEFAULT_METHOD_CODE = 'comparative.real_estate.v1';
  var METHOD_CODES = {
    comparative: 'comparative.real_estate.v1',
    income: 'income.real_estate.v1',
    cost: 'cost.real_estate.ncs.v1',
    combined: 'combined.real_estate.v1'
  };
  var APPROACH_LABELS = {
    comparative: 'Сравнительный подход',
    income: 'Доходный подход',
    cost: 'Затратный подход',
    combined: 'Согласование подходов',
    comp: 'Сравнительный подход'
  };
  // Реальные разделы проекта в ProjectScreen.TAB_SCREENS (включая object и history,
  // появившиеся в переработанном workflow).
  var PROJECT_TABS = ['overview', 'object', 'search', 'documents', 'evidence', 'comparables', 'compare', 'methods', 'calculation', 'draft', 'validation', 'reports', 'jobs', 'history'];
  var READINESS_DEBOUNCE_MS = 400;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Parameter field metadata                                           */
  /* ------------------------------------------------------------------ */

  var COST_FIELDS = [
    {
      path: 'cost.n', key: 'n', numeric: true, required: true,
      label: 'Базовый показатель НЦС (N), ₽/м²',
      hint: 'Из выбранной строки НЦС или из обоснованного источника.'
    },
    {
      path: 'cost.m', key: 'm', numeric: true, required: true,
      label: 'Мощность объекта для НЦС (M), м²',
      hint: 'Для выбранной строки НЦС подставляется автоматически.'
    },
    {
      path: 'cost.k_per', key: 'k_per', numeric: true,
      label: 'Коэффициент перехода от цен базового района (k_per)',
      hint: 'По умолчанию 1; должен быть больше 0.'
    },
    {
      path: 'cost.k_reg', key: 'k_reg', numeric: true,
      label: 'Коэффициент регионально-климатических условий (k_reg)',
      hint: 'По умолчанию 1; должен быть больше 0.'
    },
    {
      path: 'cost.k_zon', key: 'k_zon', numeric: true,
      label: 'Коэффициент ценовой зоны (k_zon)',
      hint: 'По умолчанию 1; должен быть больше 0.'
    },
    {
      path: 'cost.k_seis', key: 'k_seis', numeric: true,
      label: 'Коэффициент сейсмичности (k_seis)',
      hint: 'По умолчанию 1; должен быть больше 0.'
    },
    {
      path: 'cost.k_f', key: 'k_f', numeric: true,
      label: 'Коэффициент снегоборьбы (k_f)',
      hint: 'По умолчанию 1; должен быть больше 0.'
    },
    {
      path: 'cost.zd', key: 'zd', numeric: true,
      label: 'Дополнительные затраты (zd), ₽',
      hint: 'По умолчанию 0; не может быть отрицательным.'
    },
    {
      path: 'cost.k_ind', key: 'k_ind', numeric: true,
      label: 'Индекс-дефлятор (k_ind)',
      hint: 'По умолчанию 1; должен быть больше 0.'
    },
    {
      path: 'cost.vat_pct', key: 'vat_pct', numeric: true,
      label: 'НДС (vat_pct), %',
      hint: 'По умолчанию 20; диапазон 0–100.'
    },
    {
      path: 'cost.rate_code', key: 'rate_code', numeric: false,
      label: 'Код расценки НЦС (rate_code)',
      hint: 'Справочно: на расчёт не влияет; подставляется из выбранной строки НЦС.'
    }
  ];

  var INCOME_FIELDS = [
    {
      path: 'income.area_m2', key: 'area_m2', numeric: true, required: true,
      label: 'Площадь для расчёта дохода (PGI), м²',
      hint: 'По умолчанию — площадь объекта оценки; можно изменить.'
    },
    {
      path: 'income.rent_per_m2_month', key: 'rent_per_m2_month', numeric: true, required: true,
      label: 'Рыночная арендная ставка, ₽/м² в месяц'
    },
    {
      path: 'income.vacancy_pct', key: 'vacancy_pct', numeric: true, required: true,
      label: 'Недозагрузка, %',
      hint: '0–100.'
    },
    {
      path: 'income.opex_pct', key: 'opex_pct', numeric: true, required: true,
      label: 'Операционные расходы, % от EGI',
      hint: '0–100.'
    },
    {
      path: 'income.cap_rate_pct', key: 'cap_rate_pct', numeric: true, required: true,
      label: 'Ставка капитализации, %',
      hint: '0 → стоимость 0 (поведение legacy).'
    }
  ];

  var WEIGHT_FIELDS = [
    { path: 'weights.comp', key: 'comp', numeric: true, required: true, label: 'Вес сравнительного подхода (comp), %', hint: '0–100.' },
    { path: 'weights.income', key: 'income', numeric: true, required: true, label: 'Вес доходного подхода (income), %', hint: '0–100.' },
    { path: 'weights.cost', key: 'cost', numeric: true, required: true, label: 'Вес затратного подхода (cost), %', hint: '0–100.' }
  ];

  var APPLIED_FIELDS = [
    { path: 'applied.comp', key: 'comp', label: 'Сравнительный подход (comp)' },
    { path: 'applied.income', key: 'income', label: 'Доходный подход (income)' },
    { path: 'applied.cost', key: 'cost', label: 'Затратный подход (cost)' }
  ];

  var ALL_FIELDS = COST_FIELDS.concat(INCOME_FIELDS, WEIGHT_FIELDS);
  var FIELDS_BY_PATH = {};
  ALL_FIELDS.forEach(function (field) { FIELDS_BY_PATH[field.path] = field; });

  var SHORT_INPUT_LABELS = {
    subject_area_m2: 'площадь объекта',
    'comparable_rows[].price': 'цена аналога',
    'comparable_rows[].area_m2': 'площадь аналога',
    'comparable_rows[].weight': 'вес аналога',
    'comparable_rows[].adj_torg_pct': 'поправка на торг',
    'comparable_rows[].adj_loc_pct': 'поправка на локацию',
    'comparable_rows[].adj_rep_pct': 'поправка на ремонт',
    'comparable_rows[].adj_flr_pct': 'поправка на этаж',
    'weights.comp': 'вес сравнительного',
    'weights.income': 'вес доходного',
    'weights.cost': 'вес затратного',
    'applied.comp': 'включить сравнительный',
    'applied.income': 'включить доходный',
    'applied.cost': 'включить затратный',
    'cost.n': 'N — базовый показатель',
    'cost.m': 'M — мощность',
    'cost.k_per': 'k_per',
    'cost.k_reg': 'k_reg',
    'cost.k_zon': 'k_zon',
    'cost.k_seis': 'k_seis',
    'cost.k_f': 'k_f',
    'cost.zd': 'zd',
    'cost.k_ind': 'k_ind',
    'cost.vat_pct': 'vat_pct',
    'cost.rate_code': 'rate_code',
    'income.area_m2': 'площадь (PGI)',
    'income.rent_per_m2_month': 'арендная ставка',
    'income.vacancy_pct': 'недозагрузка',
    'income.opex_pct': 'операционные расходы',
    'income.cap_rate_pct': 'ставка капитализации',
    'income.rent_analogs[]': 'аналоги по аренде'
  };

  var NCS_COEFF_PICKERS = [
    { target: 'kPer', field: 'cost.k_per', label: 'k_per — таблица 1 (переход от цен базового района)' },
    { target: 'kZon', field: 'cost.k_zon', label: 'k_zon — таблица 2 (ценовые зоны субъекта РФ)' },
    { target: 'kReg', field: 'cost.k_reg', label: 'k_reg — таблица 3 (регионально-климатические условия)' },
    { target: 'kSeis', field: 'cost.k_seis', label: 'k_seis — пункт 34 (сейсмичность)' },
    { target: 'kF', field: 'cost.k_f', label: 'k_f — таблица 4 (снегоборьба)' }
  ];

  /* ------------------------------------------------------------------ */
  /* Small value helpers                                                */
  /* ------------------------------------------------------------------ */

  function trimNumber(value) {
    var num = typeof value === 'number' ? value : Number(String(value == null ? '' : value).replace(/\s+/g, '').replace(',', '.'));
    if (!isFinite(num)) return '';
    return String(Math.round(num * 1e6) / 1e6);
  }

  function numberToInput(value) {
    if (value == null || value === '') return '';
    if (typeof value === 'number') return isFinite(value) ? trimNumber(value) : '';
    return String(value);
  }

  function parseNumberInput(raw) {
    if (raw == null) return null;
    var text = String(raw).replace(/\u00A0|\u202F|\s/g, '').replace(',', '.');
    if (!text) return null;
    if (!/^-?\d+(\.\d+)?$/.test(text)) return null;
    var num = Number(text);
    return isFinite(num) ? num : null;
  }

  /* Extract the first number from a table cell like "1 050 м²" or "95 м²". */
  function parseLooseNumber(raw) {
    if (raw == null) return null;
    var text = String(raw).replace(/\u00A0|\u202F|\s/g, '');
    var match = /-?\d+(?:[.,]\d+)?/.exec(text);
    if (!match) return null;
    var num = Number(match[0].replace(',', '.'));
    return isFinite(num) ? num : null;
  }

  function multiplyRowValue(raw, multiplier) {
    var base = parseNumberInput(String(raw == null ? '' : raw).replace(/\s/g, '').replace(',', '.'));
    if (base == null) base = parseLooseNumber(raw);
    if (base == null) return null;
    var mult = Number(multiplier == null || multiplier === '' ? 1 : multiplier);
    if (!isFinite(mult) || mult === 0) mult = 1;
    var product = base * mult;
    return Math.round(product * 1e6) / 1e6;
  }

  function truthy(value, fallback) {
    if (value === undefined || value === null || value === '') return !!fallback;
    if (typeof value === 'boolean') return value;
    if (typeof value === 'number') return value !== 0;
    var text = String(value).toLowerCase().trim();
    if (text === 'false' || text === '0' || text === 'off' || text === 'no' || text === 'нет') return false;
    return true;
  }

  function valueOr(value, fallback) {
    if (value === undefined || value === null || value === '') return fallback;
    return typeof value === 'number' ? trimNumber(value) : String(value);
  }

  function getValue(values, path) {
    var parts = String(path || '').split('.');
    var cur = values || {};
    for (var i = 0; i < parts.length; i += 1) {
      if (cur == null || typeof cur !== 'object') return '';
      cur = cur[parts[i]];
    }
    return cur == null ? '' : cur;
  }

  /* Immutable update for "group.key" paths. */
  function setValue(values, path, nextValue) {
    var parts = String(path || '').split('.');
    var group = parts[0];
    var key = parts[1];
    var base = values || {};
    var previousGroup = base[group] && typeof base[group] === 'object' ? base[group] : {};
    var nextGroup = Object.assign({}, previousGroup);
    nextGroup[key] = nextValue;
    var next = Object.assign({}, base);
    next[group] = nextGroup;
    return next;
  }

  /* ------------------------------------------------------------------ */
  /* Method catalog helpers                                             */
  /* ------------------------------------------------------------------ */

  // Каталог /knowledge/methods отдаёт active_version + versions[], а не
  // плоское поле version. Берём активную версию, иначе максимальную из
  // versions, иначе переданный fallback/1.
  function methodActiveVersion(method, fallback) {
    if (method) {
      var active = Number(method.active_version);
      if (isFinite(active) && active > 0) return active;
      if (Array.isArray(method.versions) && method.versions.length) {
        var max = 0;
        method.versions.forEach(function (v) {
          var n = Number(v && v.version);
          if (isFinite(n) && n > max) max = n;
        });
        if (max > 0) return max;
      }
    }
    var fb = Number(fallback);
    return isFinite(fb) && fb > 0 ? fb : 1;
  }

  function methodItems(payload) {
    if (Array.isArray(payload)) return payload;
    if (payload && Array.isArray(payload.items)) return payload.items;
    return [];
  }

  function findMethod(payload, code) {
    var items = methodItems(payload);
    for (var i = 0; i < items.length; i += 1) {
      if (items[i] && items[i].code === code) return items[i];
    }
    return null;
  }

  function methodFamily(code) {
    var text = String(code || '');
    if (text.indexOf('comparative') === 0) return 'comparative';
    if (text.indexOf('income') === 0) return 'income';
    if (text.indexOf('cost') === 0) return 'cost';
    if (text.indexOf('combined') === 0) return 'combined';
    return '';
  }

  function approachLabel(approach) {
    return APPROACH_LABELS[approach] || U.humanLabel(U.APPROACH, approach, approach || 'Подход');
  }

  function requirementsOf(payload, code) {
    var method = findMethod(payload, code);
    return (method && method.requirements) || null;
  }

  function pluralAnalogs(count) {
    var n = Math.abs(Number(count) || 0);
    var mod10 = n % 10;
    var mod100 = n % 100;
    if (mod10 === 1 && mod100 !== 11) return 'утверждённого аналога';
    return 'утверждённых аналогов';
  }

  /* Explicit methodological wording shown on cards and in readiness. */
  function comparablesRuleText(req) {
    if (!req) return '';
    var min = Number(req.min_comparables) > 0 ? Number(req.min_comparables) : 1;
    if (req.requires_comparables) {
      return 'Достаточно ≥' + min + ' ' + pluralAnalogs(min) + '; нерассмотренные кандидаты не блокируют расчёт.';
    }
    if (req.conditional_comparables) {
      return 'Аналоги нужны только при включённом сравнительном подходе (applied.comp=true); нерассмотренные кандидаты не блокируют расчёт.';
    }
    return 'Аналоги не требуются: выбранная методика их не использует. Нерассмотренные кандидаты не блокируют расчёт.';
  }

  function comparablesShortText(req) {
    if (!req) return '—';
    if (req.requires_comparables) {
      var min = Number(req.min_comparables) > 0 ? Number(req.min_comparables) : 1;
      return 'нужно ≥' + min + ' ' + pluralAnalogs(min);
    }
    if (req.conditional_comparables) return 'только при включённом сравнительном подходе';
    return 'не требуются';
  }

  function requiredInputs(req) {
    if (!req || !Array.isArray(req.required_inputs)) return [];
    return req.required_inputs;
  }

  function inputLabel(path) {
    return SHORT_INPUT_LABELS[path] || path;
  }

  /* ------------------------------------------------------------------ */
  /* Form values <-> parameters                                         */
  /* ------------------------------------------------------------------ */

  function initialValues(project, assetArea) {
    var params = (project && project.method_parameters) || {};
    var sc = params.cost && typeof params.cost === 'object' ? params.cost : {};
    var si = params.income && typeof params.income === 'object' ? params.income : {};
    var sw = params.weights && typeof params.weights === 'object' ? params.weights : {};
    var sa = params.applied && typeof params.applied === 'object' ? params.applied : {};
    var areaText = assetArea != null && isFinite(Number(assetArea)) ? trimNumber(assetArea) : '';

    var cost = {};
    COST_FIELDS.forEach(function (field) {
      if (field.key === 'k_per' || field.key === 'k_reg' || field.key === 'k_zon' || field.key === 'k_seis' || field.key === 'k_f' || field.key === 'k_ind') {
        cost[field.key] = valueOr(sc[field.key], '1');
      } else if (field.key === 'zd') {
        cost[field.key] = valueOr(sc[field.key], '0');
      } else if (field.key === 'vat_pct') {
        cost[field.key] = valueOr(sc[field.key], '20');
      } else if (field.key === 'm') {
        cost[field.key] = valueOr(sc[field.key], areaText);
      } else {
        cost[field.key] = valueOr(sc[field.key], '');
      }
    });

    var income = {};
    INCOME_FIELDS.forEach(function (field) {
      if (field.key === 'area_m2') income[field.key] = valueOr(si[field.key], areaText);
      else income[field.key] = valueOr(si[field.key], '');
    });

    var weights = {};
    WEIGHT_FIELDS.forEach(function (field) {
      var fallback = field.key === 'comp' ? '60' : field.key === 'income' ? '10' : '30';
      weights[field.key] = valueOr(sw[field.key], fallback);
    });

    var applied = {};
    APPLIED_FIELDS.forEach(function (field) {
      applied[field.key] = truthy(sa[field.key], true);
    });

    return { cost: cost, income: income, weights: weights, applied: applied };
  }

  /* Fill empty area-derived fields once asset area is known (never overrides user input). */
  function fillAreaDefaults(values, assetArea) {
    if (assetArea == null) return values;
    var area = Number(assetArea);
    if (!isFinite(area) || area <= 0) return values;
    var text = trimNumber(area);
    var currentCost = (values && values.cost) || {};
    var currentIncome = (values && values.income) || {};
    var nextCostFilled = String(currentCost.m == null ? '' : currentCost.m).trim() === '';
    var nextIncomeFilled = String(currentIncome.area_m2 == null ? '' : currentIncome.area_m2).trim() === '';
    if (!nextCostFilled && !nextIncomeFilled) return values;
    var next = Object.assign({}, values);
    if (nextCostFilled) next.cost = Object.assign({}, currentCost, { m: text });
    if (nextIncomeFilled) next.income = Object.assign({}, currentIncome, { area_m2: text });
    return next;
  }

  function assetAreaFrom(assetsPayload) {
    var items = (assetsPayload && assetsPayload.items) || [];
    for (var i = 0; i < items.length; i += 1) {
      var raw = items[i] && items[i].area_m2;
      if (raw == null || raw === '') continue;
      var num = Number(String(raw).replace(',', '.'));
      if (isFinite(num) && num > 0) return num;
    }
    return null;
  }

  function initialDraft(project, methodsPayload, assetArea) {
    var catalog = methodsPayload || {};
    var items = methodItems(catalog);
    var savedCode = project && project.selected_method_code ? String(project.selected_method_code) : '';
    var code = savedCode || catalog.default_method_code || DEFAULT_METHOD_CODE || (items[0] && items[0].code) || '';
    var method = findMethod(catalog, code);
    var savedVersion = Number(project && project.selected_method_version);
    var version = savedVersion > 0 ? savedVersion : methodActiveVersion(method);
    return {
      methodCode: code,
      methodVersion: version,
      values: initialValues(project, assetArea)
    };
  }

  /* After the catalog arrives, refine default code/version without losing edits. */
  function applyCatalogDefaults(draft, project, methodsPayload) {
    var catalog = methodsPayload || {};
    var items = methodItems(catalog);
    var savedCode = project && project.selected_method_code ? String(project.selected_method_code) : '';
    var code = savedCode || catalog.default_method_code || (draft && draft.methodCode) || DEFAULT_METHOD_CODE || (items[0] && items[0].code) || '';
    var method = findMethod(catalog, code);
    var savedVersion = Number(project && project.selected_method_version);
    var version = savedVersion > 0 ? savedVersion : methodActiveVersion(method, draft && draft.methodVersion);
    if (draft && draft.methodCode === code && draft.methodVersion === version) return draft;
    return {
      methodCode: code,
      methodVersion: version,
      values: draft ? draft.values : initialValues(project, null)
    };
  }

  function projectSyncKey(project) {
    if (!project) return '';
    var params = project.method_parameters || {};
    return [
      project.revision == null ? '' : project.revision,
      project.selected_method_code || '',
      project.selected_method_version || 0,
      JSON.stringify(params)
    ].join('|');
  }

  /* Dotted leaf paths present in the saved project.method_parameters. */
  function savedParamPaths(params) {
    var out = {};
    if (!params || typeof params !== 'object') return out;
    ['cost', 'income', 'weights', 'applied'].forEach(function (group) {
      var value = params[group];
      if (!value || typeof value !== 'object') return;
      Object.keys(value).forEach(function (key) {
        out[group + '.' + key] = true;
      });
    });
    return out;
  }

  /* Groups relevant to the selected method. Unknown methods get all groups. */
  function parameterGroups(methodCode) {
    var family = methodFamily(methodCode);
    if (family === 'comparative') return [];
    if (family === 'cost') return ['cost'];
    if (family === 'income') return ['income'];
    if (family === 'combined') return ['weights', 'applied', 'income', 'cost'];
    return ['cost', 'income', 'weights', 'applied'];
  }

  function buildGroup(values, fields, savedPaths) {
    var groupValues = (values && values[fields[0].path.split('.')[0]]) || {};
    var out = {};
    var has = false;
    fields.forEach(function (field) {
      var raw = groupValues[field.key];
      var text = raw == null ? '' : String(raw).trim();
      var wasSaved = !!(savedPaths && savedPaths[field.path]);
      if (text === '') {
        // A previously saved value cleared in the form must not be resurrected
        // by the backend deep-merge: send an explicit null for that saved key.
        if (wasSaved) { out[field.key] = null; has = true; }
        return;
      }
      if (field.numeric) {
        var num = parseNumberInput(text);
        if (num == null) return;
        out[field.key] = num;
        has = true;
      } else {
        out[field.key] = text;
        has = true;
      }
    });
    return has ? out : null;
  }

  /*
   * Build API parameters from the current form values.
   * - numbers are numbers, empty fields are not sent (except explicit null
   *   for a saved value the user cleared, so deep-merge does not revive it);
   * - only groups relevant to the selected method are sent (combined gets all);
   * - comparative sends no parameters.
   */
  function buildParameters(values, options) {
    var opts = options || {};
    var groups = parameterGroups(opts.methodCode || '');
    var saved = opts.savedPaths || {};
    var out = {};
    groups.forEach(function (group) {
      if (group === 'applied') {
        var appliedValues = (values && values.applied) || {};
        var appliedOut = {};
        APPLIED_FIELDS.forEach(function (field) {
          appliedOut[field.key] = appliedValues[field.key] !== false && appliedValues[field.key] !== 'false';
        });
        out.applied = appliedOut;
        return;
      }
      if (group === 'weights') {
        var weightsObj = buildGroup(values, WEIGHT_FIELDS, saved);
        if (weightsObj) out.weights = weightsObj;
        return;
      }
      if (group === 'cost') {
        var costObj = buildGroup(values, COST_FIELDS, saved);
        if (costObj) out.cost = costObj;
        return;
      }
      if (group === 'income') {
        var incomeObj = buildGroup(values, INCOME_FIELDS, saved);
        if (incomeObj) out.income = incomeObj;
        return;
      }
    });
    return out;
  }

  /* Client-side only: non-numeric text in numeric fields blocks the request. */
  function validateValues(values) {
    var errors = {};
    ALL_FIELDS.forEach(function (field) {
      if (!field.numeric) return;
      var raw = getValue(values, field.path);
      var text = raw == null ? '' : String(raw).trim();
      if (text === '') return;
      if (parseNumberInput(text) == null) {
        errors[field.path] = 'Введите число, например 1500 или 1,5.';
      }
    });
    return errors;
  }

  /* ------------------------------------------------------------------ */
  /* Readiness hook (debounced POST /projects/{id}/readiness)           */
  /* ------------------------------------------------------------------ */

  /* Short stable signature of a readiness request (used only as a DOM data attr). */
  function hashString(text) {
    var str = String(text == null ? '' : text);
    var hash = 2166136261;
    for (var i = 0; i < str.length; i += 1) {
      hash ^= str.charCodeAt(i);
      hash = Math.imul ? Math.imul(hash, 16777619) : (hash * 16777619) | 0;
    }
    return (hash >>> 0).toString(36);
  }

  function useReadiness(projectId, request, options) {
    var opts = options || {};
    var enabled = opts.enabled !== false;
    var debounceMs = opts.debounceMs == null ? READINESS_DEBOUNCE_MS : opts.debounceMs;
    var stateResult = React.useState({ status: 'idle', data: null, error: null, dataKey: null });
    var state = stateResult[0];
    var setState = stateResult[1];
    var tickResult = React.useState(0);
    var tick = tickResult[0];
    var setTick = tickResult[1];
    var requestRef = React.useRef(request);
    requestRef.current = request;
    var requestKey = request ? hashString(JSON.stringify(request)) : '';

    React.useEffect(function () {
      if (!enabled || !projectId || !requestRef.current) {
        setState({ status: 'idle', data: null, error: null, dataKey: null });
        return undefined;
      }
      var controller = new AbortController();
      var alive = true;
      // Keep the previous data visible while refreshing, but dataKey only changes
      // when the response for the *current* request has arrived.
      setState(function (previous) {
        return { status: 'loading', data: previous.data || null, error: null, dataKey: previous.dataKey || null };
      });
      var timer = window.setTimeout(function () {
        API.post('/projects/' + projectId + '/readiness', requestRef.current, { signal: controller.signal })
          .then(function (data) {
            if (!alive) return;
            setState({ status: 'ready', data: data || null, error: null, dataKey: requestKey });
          })
          .catch(function (error) {
            if (!alive || API.isAbort(error)) return;
            setState({ status: 'error', data: null, error: error, dataKey: null });
          });
      }, debounceMs);
      return function () {
        alive = false;
        window.clearTimeout(timer);
        controller.abort();
      };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [projectId, requestKey, enabled, debounceMs, tick]);

    var reload = React.useCallback(function () {
      setTick(function (value) { return value + 1; });
    }, []);

    return {
      status: state.status,
      data: state.data,
      error: state.error,
      dataKey: state.dataKey || '',
      checking: state.status === 'loading',
      reload: reload
    };
  }

  /* ------------------------------------------------------------------ */
  /* NCS tables + pickers                                               */
  /* ------------------------------------------------------------------ */

  function useNcsCatalog(enabled) {
    var stateResult = React.useState({ status: 'idle', byTarget: {}, error: null });
    var state = stateResult[0];
    var setState = stateResult[1];
    var loadedRef = React.useRef(false);
    var tickResult = React.useState(0);
    var tick = tickResult[0];
    var setTick = tickResult[1];

    React.useEffect(function () {
      if (!enabled || loadedRef.current) return undefined;
      var controller = new AbortController();
      var alive = true;
      setState(function (previous) {
        return { status: 'loading', byTarget: previous.byTarget || {}, error: null };
      });
      (async function () {
        try {
          var list = await API.get('/knowledge/ncs/tables', { signal: controller.signal, retries: 0 });
          var metas = (list && list.items) || [];
          var wanted = ['n', 'kPer', 'kZon', 'kReg', 'kF', 'kSeis'];
          var selected = metas.filter(function (meta) { return meta && wanted.indexOf(meta.target_field) !== -1; });
          var details = await Promise.all(selected.map(function (meta) {
            var tableId = meta.id || meta.key;
            return API.get('/knowledge/ncs/tables/' + encodeURIComponent(tableId), { signal: controller.signal, retries: 0 })
              .then(function (table) {
                return { meta: Object.assign({}, meta, table || {}), rows: (table && table.rows) || [] };
              });
          }));
          if (!alive) return;
          var byTarget = {};
          details.forEach(function (detail) { byTarget[detail.meta.target_field] = detail; });
          loadedRef.current = true;
          setState({ status: 'ready', byTarget: byTarget, error: null });
        } catch (error) {
          if (!alive || API.isAbort(error)) return;
          setState({ status: 'error', byTarget: {}, error: error });
        }
      })();
      return function () {
        alive = false;
        controller.abort();
      };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [enabled, tick]);

    var reload = React.useCallback(function () {
      loadedRef.current = false;
      setTick(function (value) { return value + 1; });
    }, []);

    return { status: state.status, byTarget: state.byTarget || {}, error: state.error, reload: reload };
  }

  function ncsRowLabel(meta, row) {
    if (!meta || !row) return '';
    if (meta.target_field === 'n') {
      var power = row[meta.power_column != null ? meta.power_column : 2];
      var value = row[meta.value_column != null ? meta.value_column : 3];
      return [row[0], row[1], power, value ? value + ' тыс. ₽/ед.' : '']
        .filter(function (part) { return part != null && part !== ''; })
        .join(' · ');
    }
    var keyCol = meta.row_key_column != null ? meta.row_key_column : 0;
    var valueCol = meta.value_column != null ? meta.value_column : 1;
    var key = row[keyCol] == null || row[keyCol] === '' ? row[0] : row[keyCol];
    var text = String(key == null ? '' : key);
    if (row.length > 2 && keyCol !== 2 && valueCol !== 2 && row[2]) text += ' (' + row[2] + ')';
    if (row[valueCol] != null && row[valueCol] !== '') text += ' — ' + row[valueCol];
    return text;
  }

  function NcsPickers(props) {
    var values = props.values || {};
    var cost = values.cost || {};
    var onChange = props.onChange || function () {};
    var idPrefix = props.idPrefix || 'wm';
    var catalog = useNcsCatalog(true);
    var byTarget = catalog.byTarget || {};
    var base = byTarget.n || null;
    var status = catalog.status;

    var baseOptions = [];
    var baseIndex = '';
    if (base) {
      (base.rows || []).forEach(function (row, index) {
        var meta = base.meta || {};
        var rateCol = meta.rate_code_column != null ? meta.rate_code_column : 0;
        baseOptions.push({ value: String(index), label: ncsRowLabel(meta, row) });
        if (String(cost.rate_code || '').trim() !== '' && String(row[rateCol] || '').trim() === String(cost.rate_code || '').trim()) {
          baseIndex = String(index);
        }
      });
    }

    function applyBase(event) {
      var idx = Number(event.target.value);
      if (!base || !base.rows || !isFinite(idx) || idx < 0 || idx >= base.rows.length) return;
      var meta = base.meta || {};
      var row = base.rows[idx];
      var rateCol = meta.rate_code_column != null ? meta.rate_code_column : 0;
      var powerCol = meta.power_column != null ? meta.power_column : 2;
      var valueCol = meta.value_column != null ? meta.value_column : 3;
      var nValue = multiplyRowValue(row[valueCol], meta.value_multiplier);
      var mValue = parseLooseNumber(row[powerCol]);
      onChange('cost.n', nValue == null ? '' : trimNumber(nValue));
      onChange('cost.m', mValue == null ? '' : trimNumber(mValue));
      onChange('cost.rate_code', String(row[rateCol] == null ? '' : row[rateCol]));
    }

    if (status === 'error') {
      return h(
        'div',
        { className: 'wm-ncs wm-ncs--error' },
        h('div', { className: 'wm-ncs__title' }, 'Подбор по таблицам НЦС'),
        h('p', { className: 'wm-ncs__hint' },
          'Таблицы НЦС недоступны: ' + (API.errorText(catalog.error) || 'ошибка загрузки') + '. Введите N, M и коэффициенты вручную.'),
        h(window.P.Button, { variant: 'secondary', size: 'sm', onClick: catalog.reload, iconLeft: h(window.P.Icon, { name: 'refresh-cw', size: 14 }) }, 'Повторить загрузку таблиц')
      );
    }

    var baseSelect = status === 'ready' && base
      ? h(window.P.Select, {
          id: idPrefix + '-ncs-base',
          label: 'Строка НЦС — подстановка N, M и кода расценки',
          value: baseIndex,
          onChange: applyBase,
          options: baseOptions,
          placeholder: '— выберите строку таблицы НЦС 2025 —',
          hint: 'N = значение из столбца «N, тыс. руб./ед.» × 1000; M = мощность из строки; rate_code = код расценки. Значения можно исправить вручную.'
        })
      : h('p', { className: 'wm-ncs__hint' }, status === 'loading' ? 'Загружаю таблицы НЦС…' : 'Таблицы НЦС не загружены.');

    var pickedText = '';
    if (base && baseIndex !== '') {
      var picked = (base.rows || [])[Number(baseIndex)];
      var pickedMeta = base.meta || {};
      var pickedPower = picked[pickedMeta.power_column != null ? pickedMeta.power_column : 2];
      pickedText = 'Подставлено из строки ' + String(picked[0] || '') + ': N = ' + (cost.n || '—') + ', M = ' + (cost.m || '—') + ' (' + pickedPower + ').';
    }

    var coeffPickers = [];
    if (status === 'ready') {
      NCS_COEFF_PICKERS.forEach(function (picker) {
        var table = byTarget[picker.target];
        if (!table || !table.rows || !table.rows.length) return;
        var meta = table.meta || {};
        var valueCol = meta.value_column != null ? meta.value_column : 1;
        var current = String(getValue(values, picker.field) || '').trim();
        var currentNum = current === '' ? null : parseNumberInput(current);
        var selectedIndex = '';
        var options = (table.rows || []).map(function (row, index) {
          var num = multiplyRowValue(row[valueCol], meta.value_multiplier);
          if (selectedIndex === '' && currentNum != null && num != null && Math.abs(num - currentNum) < 1e-9) {
            selectedIndex = String(index);
          }
          return { value: String(index), label: ncsRowLabel(meta, row) };
        });
        coeffPickers.push(
          h(window.P.Select, {
            key: picker.target,
            id: idPrefix + '-ncs-' + picker.target.toLowerCase(),
            label: picker.label,
            value: selectedIndex,
            onChange: function (event) {
              var idx = Number(event.target.value);
              if (!isFinite(idx) || idx < 0 || idx >= table.rows.length) return;
              var num = multiplyRowValue(table.rows[idx][valueCol], meta.value_multiplier);
              onChange(picker.field, num == null ? '' : trimNumber(num));
            },
            options: options,
            placeholder: '— не выбрано (значение можно ввести вручную) —'
          })
        );
      });
    }

    return h(
      'div',
      { className: 'wm-ncs', 'data-wm-ncs': status },
      h('div', { className: 'wm-ncs__head' },
        h('div', { className: 'wm-ncs__title' }, 'Подбор по таблицам НЦС'),
        h('span', { className: 'wm-ncs__badge' }, 'необязательно')
      ),
      baseSelect,
      pickedText ? h('p', { className: 'wm-ncs__applied', role: 'status' }, pickedText) : null,
      coeffPickers.length
        ? h('details', { className: 'wm-ncs__coeffs' },
            h('summary', null, 'Подобрать коэффициенты по таблицам НЦС (k_per, k_zon, k_reg, k_seis, k_f)'),
            h('p', { className: 'wm-ncs__hint' }, 'Выбор строки подставляет значение коэффициента в соответствующее поле; его можно изменить вручную.'),
            h('div', { className: 'wm-ncs__grid' }, coeffPickers)
          )
        : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* Parameter fields (shared by both screens)                          */
  /* ------------------------------------------------------------------ */

  function fieldInput(field, values, errors, idPrefix, onChange) {
    return h(window.P.Input, {
      key: field.path,
      id: idPrefix + '-' + field.path.replace('.', '-'),
      name: field.path,
      label: field.label,
      required: !!field.required,
      value: String(getValue(values, field.path) == null ? '' : getValue(values, field.path)),
      onChange: function (event) { onChange(field.path, event.target.value); },
      error: errors[field.path],
      hint: field.hint,
      inputMode: field.numeric ? 'decimal' : 'text',
      autoComplete: 'off',
      spellCheck: false
    });
  }

  function renderCostFields(props) {
    var values = props.values || {};
    var errors = props.errors || {};
    var idPrefix = props.idPrefix || 'wm';
    var onChange = props.onChange || function () {};
    var primary = COST_FIELDS.filter(function (field) { return field.key === 'n' || field.key === 'm'; });
    var rest = COST_FIELDS.filter(function (field) { return field.key !== 'n' && field.key !== 'm'; });
    return h(
      React.Fragment,
      null,
      h('fieldset', { className: 'wm-fieldset' },
        h('legend', { className: 'wm-fieldset__legend' }, 'Основные параметры НЦС'),
        h('div', { className: 'wm-fields__grid' }, primary.map(function (field) { return fieldInput(field, values, errors, idPrefix, onChange); })),
        h(NcsPickers, { values: values, onChange: onChange, idPrefix: idPrefix })
      ),
      h('fieldset', { className: 'wm-fieldset' },
        h('legend', { className: 'wm-fieldset__legend' }, 'Коэффициенты, дополнительные затраты и НДС'),
        h('div', { className: 'wm-fields__grid wm-fields__grid--3' }, rest.map(function (field) { return fieldInput(field, values, errors, idPrefix, onChange); })),
        h('p', { className: 'wm-fieldset__hint' }, 'Пустые необязательные поля не отправляются: сервер применит документированные значения legacy (коэффициенты — 1, zd — 0, НДС — 20, k_ind — 1).')
      )
    );
  }

  function renderIncomeFields(props) {
    var values = props.values || {};
    var errors = props.errors || {};
    var idPrefix = props.idPrefix || 'wm';
    var onChange = props.onChange || function () {};
    return h(
      'fieldset',
      { className: 'wm-fieldset' },
      h('legend', { className: 'wm-fieldset__legend' }, 'Параметры доходного подхода'),
      h('div', { className: 'wm-fields__grid' }, INCOME_FIELDS.map(function (field) { return fieldInput(field, values, errors, idPrefix, onChange); })),
      h('p', { className: 'wm-fieldset__hint' }, 'PGI = площадь × ставка × 12; NOI = PGI × (1 − недозагрузка/100) × (1 − расходы/100); стоимость = NOI / (ставка капитализации/100).')
    );
  }

  function renderWeights(props) {
    var values = props.values || {};
    var errors = props.errors || {};
    var idPrefix = props.idPrefix || 'wm';
    var onChange = props.onChange || function () {};
    return h(
      'fieldset',
      { className: 'wm-fieldset' },
      h('legend', { className: 'wm-fieldset__legend' }, 'Веса подходов'),
      h('div', { className: 'wm-fields__grid wm-fields__grid--3' }, WEIGHT_FIELDS.map(function (field) { return fieldInput(field, values, errors, idPrefix, onChange); })),
      h('p', { className: 'wm-fieldset__hint' }, 'Веса нормируются на сумму весов включённых подходов; при сумме 0 итог = 0 с предупреждением.')
    );
  }

  function renderApplied(props) {
    var values = props.values || {};
    var idPrefix = props.idPrefix || 'wm';
    var onChange = props.onChange || function () {};
    var applied = values.applied || {};
    return h(
      'fieldset',
      { className: 'wm-fieldset' },
      h('legend', { className: 'wm-fieldset__legend' }, 'Включённые подходы (applied)'),
      h('div', { className: 'wm-applied' }, APPLIED_FIELDS.map(function (field) {
        return h(window.P.Checkbox, {
          key: field.path,
          id: idPrefix + '-' + field.path.replace('.', '-'),
          checked: applied[field.key] !== false,
          onChange: function (event) { onChange(field.path, !!event.target.checked); },
          label: field.label
        });
      })),
      h('p', { className: 'wm-fieldset__hint' },
        'Аналоги нужны только при включённом сравнительном подходе (applied.comp=true); доходный и затратный используют свои параметры. Нерассмотренные кандидаты расчёт не блокируют.')
    );
  }

  function ParameterFields(props) {
    var values = props.values || {};
    var methodCode = props.methodCode || '';
    var onChange = props.onChange || function () {};
    var errors = props.errors || {};
    var idPrefix = props.idPrefix || 'wm';
    var family = methodFamily(methodCode);
    var applied = values.applied || {};
    var showIncome = family === 'income' || (family === 'combined' && applied.income !== false && applied.income !== 'false');
    var showCost = family === 'cost' || (family === 'combined' && applied.cost !== false && applied.cost !== 'false');
    var showCompNote = family === 'combined' && applied.comp !== false && applied.comp !== 'false';

    if (family === 'comparative') {
      return h('div', { className: 'wm-note wm-note--info', role: 'note' },
        h('strong', null, 'Параметры не требуются. '),
        'Сравнительный подход использует площадь объекта оценки и утверждённые аналоги. Достаточно ≥1 утверждённого аналога; нерассмотренные кандидаты не блокируют расчёт.'
      );
    }
    if (family === 'unknown' || family === '') {
      return h('div', { className: 'wm-note', role: 'note' },
        'Для методики «' + methodCode + '» динамические поля параметров не предусмотрены каталогом. Требования к расчёту проверяются готовностью ниже.'
      );
    }
    if (family === 'cost') {
      return h('div', { className: 'wm-fields' },
        renderCostFields({ values: values, errors: errors, idPrefix: idPrefix, onChange: onChange }),
        h('div', { className: 'wm-note wm-note--info', role: 'note' },
          h('strong', null, 'Аналоги не требуются. '),
          'Затратный подход по НЦС использует только параметры cost.*; наличие или отсутствие аналогов на расчёт не влияет.'
        )
      );
    }
    if (family === 'income') {
      return h('div', { className: 'wm-fields' },
        renderIncomeFields({ values: values, errors: errors, idPrefix: idPrefix, onChange: onChange }),
        h('div', { className: 'wm-note wm-note--info', role: 'note' },
          h('strong', null, 'Аналоги не требуются. '),
          'Доходный подход использует только параметры income.*; наличие или отсутствие аналогов на расчёт не влияет.'
        )
      );
    }
    if (family === 'combined') {
      return h('div', { className: 'wm-fields' },
        renderApplied({ values: values, idPrefix: idPrefix, onChange: onChange }),
        renderWeights({ values: values, errors: errors, idPrefix: idPrefix, onChange: onChange }),
        showCompNote
          ? h('div', { className: 'wm-note wm-note--info', role: 'note' },
              h('strong', null, 'Сравнительный подход включён. '),
              'Для него нужен ≥1 утверждённый аналог; нерассмотренные кандидаты не блокируют расчёт.')
          : h('div', { className: 'wm-note', role: 'note' }, 'Сравнительный подход не включён — аналоги для расчёта не требуются.'),
        showIncome
          ? h('div', { className: 'wm-fields__section' },
              h('h4', { className: 'wm-fields__section-title' }, 'Доходный подход'),
              renderIncomeFields({ values: values, errors: errors, idPrefix: idPrefix + '-income', onChange: onChange })
            )
          : h('p', { className: 'wm-fields__muted' }, 'Доходный подход не включён — его поля скрыты.'),
        showCost
          ? h('div', { className: 'wm-fields__section' },
              h('h4', { className: 'wm-fields__section-title' }, 'Затратный подход'),
              renderCostFields({ values: values, errors: errors, idPrefix: idPrefix + '-cost', onChange: onChange })
            )
          : h('p', { className: 'wm-fields__muted' }, 'Затратный подход не включён — его поля скрыты.')
      );
    }
    return null;
  }

  /* ------------------------------------------------------------------ */
  /* Readiness panel                                                    */
  /* ------------------------------------------------------------------ */

  function ruleTexts(req) {
    var out = [];
    if (!req) return out;
    out.push(comparablesRuleText(req));
    if (req.requires_subject_area) out.push('Площадь объекта оценки обязательна.');
    if (Array.isArray(req.required_object_fields) && req.required_object_fields.length) {
      out.push('Обязательные поля карточки объекта: ' + req.required_object_fields.join(', ') + '.');
    }
    return out;
  }

  function ReadinessPanel(props) {
    var data = props.data || null;
    var status = props.status || 'idle';
    var error = props.error || null;
    var onRetry = props.onRetry;
    var onAction = props.onAction;
    var collapseWarnings = props.collapseWarnings === true;
    var title = props.title || 'Готовность к расчёту';
    var idRef = React.useRef(null);
    if (!idRef.current) idRef.current = 'wm-ready-' + Math.random().toString(36).slice(2, 8);
    var headingId = idRef.current;
    var checking = status === 'loading';
    var ready = !!(data && data.ready === true);
    var conditions = (data && Array.isArray(data.conditions)) ? data.conditions : [];
    var missing = (data && Array.isArray(data.missing_characteristics)) ? data.missing_characteristics : [];
    var dataErrors = (data && Array.isArray(data.data_errors)) ? data.data_errors : [];
    var warnings = (data && Array.isArray(data.warnings)) ? data.warnings : [];
    var nextActions = (data && Array.isArray(data.next_actions)) ? data.next_actions : [];
    var req = data && data.requirements ? data.requirements : null;

    function handleAction(tab, label) {
      if (typeof onAction === 'function') onAction(tab || 'overview');
    }

    var classes = ['wm-readiness'];
    if (data) classes.push(ready ? 'wm-readiness--ready' : 'wm-readiness--blocked');
    if (checking) classes.push('wm-readiness--checking');

    var statusTitle = data
      ? (ready ? 'Готов к расчёту' : 'Не готов к расчёту')
      : (status === 'error' ? 'Не удалось проверить готовность' : status === 'loading' ? 'Проверяю готовность…' : 'Проверка готовности не запущена');

    var body = [];

    body.push(
      h('div', { className: 'wm-readiness__head', key: 'head' },
        h('div', { className: 'wm-readiness__heading' },
          h('div', { className: 'wm-readiness__eyebrow' }, title),
          h('h3', { className: 'wm-readiness__title', id: headingId }, statusTitle),
          data && data.summary ? h('p', { className: 'wm-readiness__summary' }, String(data.summary)) : null,
          data
            ? h('div', { className: 'wm-readiness__meta' },
                data.method_title ? h('span', null, data.method_title + (data.method_version != null ? ' · v' + data.method_version : '')) : null,
                data.checked_at ? h('span', null, 'Проверено: ' + U.fmtDateTime(data.checked_at)) : null
              )
            : null
        ),
        h('span', { className: 'wm-readiness__icon', 'aria-hidden': 'true' },
          checking && !data
            ? h(window.P.Spinner, null)
            : h(window.P.Icon, { name: data && ready ? 'circle-check' : data ? 'circle-alert' : status === 'error' ? 'triangle-alert' : 'shield-question', size: 30 })
        )
      )
    );

    if (checking && data) {
      body.push(h('div', { className: 'wm-readiness__refresh', role: 'status', key: 'refresh' },
        h(window.P.Spinner, null),
        h('span', null, 'Обновляю проверку с учётом текущих параметров…')
      ));
    }

    if (status === 'error' && !data) {
      body.push(h('div', { className: 'wm-readiness__error', key: 'error' },
        h(window.P.Banner, {
          tone: 'error',
          title: 'Не удалось проверить готовность',
          actions: onRetry ? [h(window.P.Button, { key: 'retry', variant: 'secondary', size: 'sm', iconLeft: h(window.P.Icon, { name: 'refresh-cw', size: 14 }), onClick: onRetry }, 'Повторить проверку')] : null
        },
          h('div', null,
            error ? API.errorText(error) : 'Сервер не вернул результат проверки.',
            h('div', { className: 'wm-readiness__hint' }, 'Ввод параметров и просмотр доступны. Проверьте соединение и повторите проверку — без неё запуск расчёта недоступен.')
          )
        )
      ));
    } else if (status === 'loading' && !data) {
      body.push(h('div', { className: 'wm-readiness__loading', key: 'loading' },
        h(window.P.LoadingBlock, { label: 'Проверяю готовность к расчёту…' })
      ));
    } else if (status === 'idle' && !data) {
      body.push(h('div', { className: 'wm-readiness__idle', key: 'idle' },
        h('p', { className: 'wm-readiness__hint' }, props.idleMessage || 'Проверка готовности не запущена — выберите методику и заполните параметры.')
      ));
    }

    if (data) {
      if (req) {
        var rules = ruleTexts(req);
        if (rules.length) {
          body.push(h('div', { className: 'wm-readiness__rules', key: 'rules' },
            h('div', { className: 'wm-readiness__block-title' }, 'Правила методики'),
            h('ul', { className: 'wm-readiness__rule-list' }, rules.map(function (text, index) {
              return h('li', { key: index }, text);
            }))
          ));
        }
      }

      if (missing.length) {
        body.push(h('div', { className: 'wm-readiness__block wm-readiness__block--missing', key: 'missing' },
          h('div', { className: 'wm-readiness__block-title' }, 'Не хватает данных (' + missing.length + ')'),
          h('ul', { className: 'wm-readiness__list' }, missing.map(function (item, index) {
            return h('li', { key: index }, String(item));
          }))
        ));
      }

      if (dataErrors.length) {
        body.push(h('div', { className: 'wm-readiness__block wm-readiness__block--errors', key: 'data-errors', role: 'alert' },
          h('div', { className: 'wm-readiness__block-title' }, 'Ошибки в исходных данных (' + dataErrors.length + ')'),
          h('ul', { className: 'wm-readiness__list' }, dataErrors.map(function (item, index) {
            return h('li', { key: index }, String(item));
          }))
        ));
      }

      if (conditions.length) {
        body.push(h('div', { className: 'wm-readiness__conditions', key: 'conditions' },
          h('div', { className: 'wm-readiness__block-title' }, 'Условия готовности'),
          h('ul', { className: 'wm-conditions' }, conditions.map(function (condition, index) {
            var c = condition || {};
            var ok = !!c.ok;
            var blocking = c.blocking !== false;
            var itemClass = 'wm-condition ' + (ok ? 'wm-condition--ok' : 'wm-condition--fail') + (blocking ? ' wm-condition--blocking' : ' wm-condition--info');
            var badgeTone = ok ? (blocking ? 'success' : 'neutral') : (blocking ? 'danger' : 'warning');
            var badgeLabel = ok ? (blocking ? 'Выполнено' : 'Не блокирует') : (blocking ? 'Блокирует' : 'Предупреждение');
            return h('li', { key: c.key || index, className: itemClass, 'data-wm-condition': c.key || ('condition-' + index), 'data-wm-ok': ok ? 'true' : 'false' },
              h('span', { className: 'wm-condition__icon', 'aria-hidden': 'true' },
                h(window.P.Icon, { name: ok ? 'check' : (blocking ? 'x' : 'triangle-alert'), size: 14, strokeWidth: 3 })
              ),
              h('div', { className: 'wm-condition__main' },
                h('div', { className: 'wm-condition__head' },
                  h('span', { className: 'wm-condition__label' }, String(c.label || c.key || 'Условие')),
                  h(window.P.Badge, { tone: badgeTone }, badgeLabel)
                ),
                c.detail ? h('div', { className: 'wm-condition__detail' }, String(c.detail)) : null,
                (!ok && c.action && typeof onAction === 'function')
                  ? h('div', { className: 'wm-condition__action' },
                      h(window.P.Button, {
                        variant: 'secondary', size: 'sm',
                        onClick: function () { handleAction(c.action_tab, c.action_label); }
                      }, c.action_label || 'Перейти')
                    )
                  : null
              )
            );
          }))
        ));
      }

      if (warnings.length) {
        var warningList = h('ul', { className: 'wm-readiness__list wm-readiness__list--warnings' }, warnings.map(function (item, index) {
          return h('li', { key: index }, String(item));
        }));
        if (collapseWarnings) {
          body.push(h('details', { className: 'wm-readiness__warnings wm-readiness__warnings--collapsed', key: 'warnings' },
            h('summary', null, 'Предупреждения и ограничения методики (' + warnings.length + ')'),
            warningList
          ));
        } else {
          body.push(h('div', { className: 'wm-readiness__warnings', key: 'warnings' },
            h('div', { className: 'wm-readiness__block-title' }, 'Предупреждения и ограничения (' + warnings.length + ')'),
            warningList
          ));
        }
      }

      if (nextActions.length) {
        body.push(h('div', { className: 'wm-readiness__next', key: 'next' },
          h('div', { className: 'wm-readiness__block-title' }, 'Что сделать, чтобы расчёт стал доступен'),
          h('div', { className: 'wm-readiness__next-actions' }, nextActions.map(function (action, index) {
            return h(window.P.Button, {
              key: (action && action.key ? action.key : 'action') + '-' + index,
              variant: 'primary',
              size: 'sm',
              iconLeft: h(window.P.Icon, { name: 'arrow-right', size: 14 }),
              onClick: function () { handleAction(action.tab || 'overview', action.label); }
            }, String((action && action.label) || 'Перейти к разделу'));
          }))
        ));
      }
    }

    return h(
      'section',
      {
        className: classes.join(' '),
        'aria-labelledby': headingId,
        'aria-busy': checking ? 'true' : 'false',
        'aria-live': 'polite',
        'data-wm-readiness': data ? (ready ? 'ready' : 'not-ready') : (status === 'error' ? 'error' : status === 'idle' ? 'idle' : 'loading'),
        'data-wm-ready': data ? (ready ? 'true' : 'false') : undefined,
        'data-wm-checking': checking ? 'true' : 'false',
        'data-wm-signature': props.signature || ''
      },
      body
    );
  }

  /* ------------------------------------------------------------------ */
  /* Navigation & error helpers                                         */
  /* ------------------------------------------------------------------ */

  /*
   * Map backend action tabs to the real project tabs. In the current
   * ProjectScreen there is a dedicated «object» tab and a «history» tab, so
   * they are used directly; the legacy «search» tab points to the approved
   * comparables section (selected comparables live there).
   */
  function mapActionTab(tab) {
    var text = String(tab || '').toLowerCase();
    if (text === 'search') return 'comparables';
    if (text === 'object') return 'object';
    if (text === 'history') return 'history';
    if (text === 'evidence') return 'evidence';
    if (PROJECT_TABS.indexOf(text) !== -1) return text;
    return 'overview';
  }

  function projectTabPath(projectId, tab) {
    return '/projects/' + projectId + '/' + mapActionTab(tab);
  }

  function isRevisionConflict(error) {
    if (!error) return false;
    if (error.code === 'revision_conflict') return true;
    if (Array.isArray(error.fieldErrors)) {
      for (var i = 0; i < error.fieldErrors.length; i += 1) {
        var field = error.fieldErrors[i];
        if (field && (field.code === 'revision_conflict' || field.code === 'stale_revision')) return true;
      }
    }
    return false;
  }

  /* Server text + field error details (never replaced with a generic message). */
  function errorDetailText(error) {
    if (!error) return '';
    var text = '';
    try { text = API.errorText(error); } catch (e1) { text = error.message || String(error); }
    var extras = [];
    (error.fieldErrors || []).forEach(function (item) {
      if (!item) return;
      var msg = String(item.message || item.code || '').trim();
      if (msg && text.indexOf(msg) === -1 && extras.indexOf(msg) === -1) extras.push(msg);
    });
    if (extras.length) text += (text ? ' ' : '') + extras.join('; ') + '.';
    return text || error.message || 'Не удалось выполнить запрос.';
  }

  window.MethodsCommon = {
    DEFAULT_METHOD_CODE: DEFAULT_METHOD_CODE,
    METHOD_CODES: METHOD_CODES,
    COST_FIELDS: COST_FIELDS,
    INCOME_FIELDS: INCOME_FIELDS,
    WEIGHT_FIELDS: WEIGHT_FIELDS,
    APPLIED_FIELDS: APPLIED_FIELDS,
    NCS_COEFF_PICKERS: NCS_COEFF_PICKERS,
    READINESS_DEBOUNCE_MS: READINESS_DEBOUNCE_MS,

    trimNumber: trimNumber,
    numberToInput: numberToInput,
    parseNumberInput: parseNumberInput,
    parseLooseNumber: parseLooseNumber,
    multiplyRowValue: multiplyRowValue,
    getValue: getValue,
    setValue: setValue,
    readValue: getValue,

    methodActiveVersion: methodActiveVersion,
    methodItems: methodItems,
    findMethod: findMethod,
    methodFamily: methodFamily,
    approachLabel: approachLabel,
    requirementsOf: requirementsOf,
    comparablesRuleText: comparablesRuleText,
    comparablesShortText: comparablesShortText,
    requiredInputs: requiredInputs,
    inputLabel: inputLabel,
    ruleTexts: ruleTexts,

    initialValues: initialValues,
    initialDraft: initialDraft,
    applyCatalogDefaults: applyCatalogDefaults,
    fillAreaDefaults: fillAreaDefaults,
    assetAreaFrom: assetAreaFrom,
    projectSyncKey: projectSyncKey,
    savedParamPaths: savedParamPaths,
    parameterGroups: parameterGroups,
    buildParameters: buildParameters,
    validateValues: validateValues,

    useReadiness: useReadiness,
    useNcsCatalog: useNcsCatalog,
    ParameterFields: ParameterFields,
    ReadinessPanel: ReadinessPanel,
    NcsPickers: NcsPickers,

    mapActionTab: mapActionTab,
    projectTabPath: projectTabPath,
    isRevisionConflict: isRevisionConflict,
    errorDetailText: errorDetailText
  };
})();
