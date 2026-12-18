/* =====================================================================
   Comparables tab: market search (202 + job), candidates with score and
   explanation, bulk operations, «Завершить подбор аналогов», comparison.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var Jobs = window.Jobs;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var SNAPSHOT_PRIMARY = ['address', 'rooms', 'floor', 'floors_total', 'area_m2', 'price', 'currency', 'price_per_m2', 'year_built', 'wall_material', 'condition', 'property_type', 'deal_type', 'source', 'source_url', 'observed_at'];
  var SNAPSHOT_LABELS = {
    address: 'Адрес', rooms: 'Комнатность', floor: 'Этаж', floors_total: 'Этажность', area_m2: 'Площадь',
    price: 'Цена', currency: 'Валюта', price_per_m2: 'Цена за м²',
    year_built: 'Год постройки', wall_material: 'Стены', condition: 'Состояние',
    source: 'Источник', source_url: 'Ссылка', observed_at: 'Дата наблюдения',
    property_type: 'Тип объекта', deal_type: 'Тип сделки', listing_id: 'Listing ID',
    quality_score: 'Качество данных', quality_flags: 'Флаги качества'
  };

  /* ------------------------------------------------------------------ */
  /* Russian statuses (UI vocabulary)                                   */
  /* ------------------------------------------------------------------ */

  var STATUS_META = {
    proposed: { label: 'Предложен системой', tone: 'neutral' },
    selected: { label: 'Выбран пользователем', tone: 'brand' },
    approved: { label: 'Утверждён', tone: 'success' },
    rejected: { label: 'Отклонён', tone: 'danger' },
    not_used: { label: 'Не использован', tone: 'outline' },
    excluded: { label: 'Исключён', tone: 'warning' }
  };

  var FILTERS = [
    { value: 'all', label: 'Все' },
    { value: 'proposed', label: 'Предложенные' },
    { value: 'selected', label: 'Выбранные' },
    { value: 'approved', label: 'Утверждённые' },
    { value: 'rejected', label: 'Отклонённые' },
    { value: 'not_used', label: 'Не использованы' },
    { value: 'excluded', label: 'Исключённые' }
  ];

  var BULK_ACTIONS = [
    {
      action: 'approve', label: 'Утвердить', confirm: true, danger: false,
      description: 'Снимок утверждённых аналогов фиксируется. Они начинают участвовать в расчёте.',
      confirmLabel: 'Утвердить выбранные'
    },
    {
      action: 'reject', label: 'Отклонить', confirm: true, danger: true,
      description: 'Отклонённые аналоги не участвуют в расчёте и остаются в истории подбора.',
      confirmLabel: 'Отклонить выбранные'
    },
    {
      action: 'select', label: 'Выбрать', confirm: false, danger: false,
      description: 'Аналоги получают статус «выбран пользователем» — предварительный отбор до утверждения.',
      confirmLabel: 'Выбрать'
    },
    {
      action: 'unapprove', label: 'Снять утверждение', confirm: true, danger: false,
      description: 'Утверждённые аналоги вернутся в статус «выбран пользователем» и перестанут участвовать в расчёте, пока не будут утверждены снова. Снимок при этом сохраняется.',
      confirmLabel: 'Снять утверждение'
    },
    {
      action: 'exclude', label: 'Исключить из выборки', confirm: true, danger: true,
      description: 'Исключённые аналоги не участвуют в расчёте и не считаются нерассмотренными. Их можно восстановить.',
      confirmLabel: 'Исключить выбранные'
    },
    {
      action: 'not_used', label: 'Не использовать', confirm: true, danger: false,
      description: 'Кандидаты получат статус «не использован» и останутся в истории. В расчёте они не участвуют.',
      confirmLabel: 'Отметить «не использован»'
    },
    {
      action: 'restore', label: 'Восстановить', confirm: false, danger: false,
      description: 'Отклонённые, исключённые и неиспользованные аналоги вернутся в статус «предложен системой».',
      confirmLabel: 'Восстановить'
    }
  ];

  var READINESS_TERMINAL = ['VALIDATING', 'REPORT_REVIEW', 'FINALIZING', 'FINALIZED', 'ARCHIVED'];

  function statusMeta(status) {
    return STATUS_META[status] || { label: status ? String(status) : '—', tone: 'outline' };
  }

  function bulkActionMeta(action) {
    for (var i = 0; i < BULK_ACTIONS.length; i += 1) {
      if (BULK_ACTIONS[i].action === action) return BULK_ACTIONS[i];
    }
    return { action: action, label: action, confirm: true, danger: true, description: '', confirmLabel: 'Подтвердить' };
  }

  /* Mirrors bulkTargetStatus in services/core/internal/store/valuation_selection.go. */
  function bulkTargetStatus(action, current) {
    switch (action) {
      case 'approve': return 'approved';
      case 'reject': return 'rejected';
      case 'select': return 'selected';
      case 'unapprove': return current === 'approved' ? 'selected' : null;
      case 'exclude': return current === 'rejected' ? null : 'excluded';
      case 'restore': return current === 'excluded' || current === 'rejected' || current === 'not_used' ? 'proposed' : null;
      case 'not_used': return current === 'proposed' || current === 'selected' ? 'not_used' : null;
      default: return null;
    }
  }

  function bulkEligible(action, current) {
    var target = bulkTargetStatus(action, current);
    return !!target && target !== current;
  }

  /* ------------------------------------------------------------------ */
  /* Small readers / formatters                                         */
  /* ------------------------------------------------------------------ */

  function toNum(value) {
    if (value == null || value === '' || typeof value === 'boolean') return null;
    if (typeof value === 'number') return isFinite(value) ? value : null;
    var n = Number(String(value).trim().replace(/\u00A0/g, '').replace(/\s+/g, '').replace(',', '.'));
    return isFinite(n) ? n : null;
  }

  function snapshotOf(item) {
    return item && item.snapshot && typeof item.snapshot === 'object' && !Array.isArray(item.snapshot) ? item.snapshot : {};
  }

  function addressOf(item) {
    var snapshot = snapshotOf(item);
    return String(snapshot.address || '').trim() || 'Адрес не указан';
  }

  function scorePct(value) {
    var n = toNum(value);
    if (n == null || n < 0) return null;
    if (n <= 1) return n * 100;
    if (n <= 100) return n;
    return null;
  }

  function fmtScore100(value) {
    var pct = scorePct(value);
    return pct == null ? '—' : U.fmtNumber(pct, 1);
  }

  function safeUrl(value) {
    return value ? U.safeExternalUrl(value) : '';
  }

  function sourceUrlOf(item) {
    var snapshot = snapshotOf(item);
    return safeUrl(snapshot.source_url || item.source_url || '');
  }

  function truncate(value, limit) {
    var s = String(value == null ? '' : value);
    return s.length > limit ? s.slice(0, limit - 1) + '…' : s;
  }

  function snapshotLabel(key) {
    return SNAPSHOT_LABELS[key] || U.humanizeKey(key);
  }

  function snapshotValue(snapshot, key) {
    if (!snapshot || snapshot[key] == null || snapshot[key] === '') return null;
    if (key === 'price' || key === 'price_per_m2') return U.fmtMoney(snapshot[key], snapshot.currency);
    if (key === 'area_m2') return U.fmtNumber(snapshot[key]) + ' м²';
    if (key === 'rooms') {
      if (String(snapshot[key]).toLowerCase() === 'студия') return 'Студия';
      return Number(snapshot[key]) === 0 ? 'Студия' : String(snapshot[key]) + ' комн.';
    }
    if (key === 'floor') return String(snapshot[key]) + (snapshot.floors_total ? ' / ' + snapshot.floors_total : '') + ' эт.';
    if (key === 'floors_total') return String(snapshot[key]) + ' эт.';
    if (key === 'year_built') return String(snapshot[key]) + ' г.';
    if (key === 'observed_at') return U.fmtDateTime(snapshot[key]);
    if (Array.isArray(snapshot[key])) return snapshot[key].map(U.valueSummary).join(', ');
    return U.valueSummary(snapshot[key]);
  }

  function pluralize(count, one, few, many) {
    return U.plural(count, one, few, many);
  }

  function approverLabel(item) {
    if (!item.approved_by) return '';
    var state = AppStore.get ? AppStore.get() : null;
    var me = state && state.me;
    var user = me && me.user;
    if (user && user.id === item.approved_by) {
      return (user.display_name || user.email || 'текущий пользователь') + ' (вы)';
    }
    return 'пользователь ' + U.shortId(item.approved_by, 8);
  }

  /* ------------------------------------------------------------------ */
  /* localStorage hand-off with the comparison screen / ObjectCard      */
  /* ------------------------------------------------------------------ */

  var COMPARE_STORE_PREFIX = 'ocenka.compare.ids.';

  function compareKey(projectId) {
    return COMPARE_STORE_PREFIX + String(projectId || '');
  }

  function readCompareStore(projectId) {
    try {
      var raw = window.localStorage.getItem(compareKey(projectId));
      if (!raw) return [];
      var parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? parsed.map(function (v) { return String(v == null ? '' : v).trim(); }).filter(Boolean) : [];
    } catch (error) {
      return [];
    }
  }

  function rememberCompare(projectId, refs) {
    var merged = readCompareStore(projectId);
    (refs || []).forEach(function (ref) {
      var value = String(ref == null ? '' : ref).trim();
      if (value && merged.indexOf(value) === -1) merged.push(value);
    });
    try {
      window.localStorage.setItem(compareKey(projectId), JSON.stringify(merged));
    } catch (error) {
      /* localStorage недоступен — переход к сравнению всё равно работает */
    }
    return merged;
  }

  /* Identifier that the comparison screen and ObjectCard both understand:
     listing_id (what ObjectCard writes) → observation_id → comparable id. */
  function compareRefOf(item) {
    var snapshot = snapshotOf(item);
    return String(snapshot.listing_id || item.observation_id || snapshot.observation_id || item.id || '').trim();
  }

  /* ------------------------------------------------------------------ */
  /* Snapshot details (fallback object card)                            */
  /* ------------------------------------------------------------------ */

  function SnapshotDetails(props) {
    var snapshot = props.snapshot || {};
    var keys = Object.keys(snapshot);
    if (!keys.length) return h('span', { className: 'muted small' }, 'Снимок пуст');
    var primary = SNAPSHOT_PRIMARY.filter(function (key) { return keys.indexOf(key) !== -1; });
    var rest = keys.filter(function (key) {
      return SNAPSHOT_PRIMARY.indexOf(key) === -1 && key !== 'explanation' && key !== 'adjustments';
    });
    var url = U.safeExternalUrl(snapshot.source_url);

    return h(
      'div',
      { style: { minWidth: 0 } },
      h(
        'div',
        { className: 'wc-snapshot-facts' },
        primary
          .filter(function (key) { return key !== 'source_url'; })
          .map(function (key) {
            var value = snapshotValue(snapshot, key);
            return value
              ? h(
                  'div',
                  { key: key, className: 'small' },
                  h('span', { className: 'muted' }, snapshotLabel(key) + ': '),
                  h('span', { className: key === 'address' ? 'strong' : undefined }, value)
                )
              : null;
          }),
        url
          ? h(
              'a',
              { href: url, target: '_blank', rel: 'noopener noreferrer', className: 'small wc-source-link' },
              'Открыть источник',
              h(P.Icon, { name: 'external-link', size: 13 })
            )
          : null
      ),
      rest.length
        ? h(
            'details',
            { className: 'small wc-snapshot-rest' },
            h('summary', { className: 'muted' }, 'Все поля снимка (' + rest.length + ')'),
            h(
              'dl',
              { className: 'wc-snapshot-dl' },
              rest.map(function (key) {
                return h(
                  React.Fragment,
                  { key: key },
                  h('dt', null, snapshotLabel(key)),
                  h('dd', null, truncate(U.valueSummary(snapshot[key]), 400))
                );
              })
            )
          )
        : null
    );
  }

  function ObjectSnapshotModal(props) {
    var item = props.item;
    if (!item) return null;
    var snapshot = snapshotOf(item);
    var url = sourceUrlOf(item);
    var meta = statusMeta(item.status);
    return h(
      P.Modal,
      {
        open: true,
        title: 'Карточка объекта — данные снимка',
        subtitle: 'Полная карточка объекта недоступна. Ниже — зафиксированный снимок аналога; он не меняется после утверждения.',
        size: 'lg',
        onClose: props.onClose,
        footer: [
          url
            ? h(
                'a',
                { key: 'source', href: url, target: '_blank', rel: 'noopener noreferrer', className: 'ock-btn ock-btn--secondary', 'data-wc': 'fallback-source' },
                'Открыть источник',
                h('span', { className: 'ock-btn__icon', 'aria-hidden': 'true' }, h(P.Icon, { name: 'external-link', size: 15 }))
              )
            : null,
          h(P.Button, { key: 'close', variant: 'primary', onClick: props.onClose }, 'Закрыть')
        ]
      },
      h(
        'div',
        { className: 'stack wc-fallback' },
        h(
          'div',
          { className: 'row row--between' },
          h(P.Badge, { tone: meta.tone, pill: true, dot: true }, meta.label),
          h('span', { className: 'small muted mono' }, 'ID: ' + U.shortId(item.id, 8))
        ),
        h(
          'div',
          { className: 'snapshot' },
          h(
            'div',
            { className: 'snapshot__head' },
            h(P.Icon, { name: 'lock', size: 14 }),
            'Снимок аналога' + (item.approved_at ? ' · утверждён ' + U.fmtDateTime(item.approved_at) : '')
          ),
          h(SnapshotDetails, { snapshot: snapshot })
        ),
        h(
          'p',
          { className: 'small muted', style: { margin: 0 } },
          'Источник карточки: ' + (item.source || snapshot.source || '—') +
            (item.observation_id ? ' · observation_id: ' + item.observation_id : '') +
            (snapshot.listing_id ? ' · listing_id: ' + snapshot.listing_id : '')
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Explanation (collapsible, per comparable)                          */
  /* ------------------------------------------------------------------ */

  var COMPONENT_LABELS = {
    area: 'Площадь', type: 'Тип объекта', recency: 'Давность наблюдения',
    distance: 'Расстояние', rooms: 'Комнатность', price: 'Цена', price_per_m2: 'Цена за м²'
  };
  var LEGACY_LABELS = { area_delta: 'Отклонение площади', distance: 'Расстояние', price_per_m2: 'Цена за м²' };

  function componentLabel(name) {
    return COMPONENT_LABELS[name] || U.humanizeKey(name) || 'Критерий';
  }

  function localizeDetail(detail) {
    var raw = detail == null ? '' : String(detail);
    if (!raw.trim()) return '';
    var t = raw.trim();
    if (t === 'same property type') return 'тот же тип объекта';
    if (t === 'same property group') return 'та же группа объектов';
    if (t === 'different property type') return 'другой тип объекта';
    var m = /^\|Δ\|=([\d.,]+)\s*m²,\s*subject=([\d.,]+)\s*m²$/i.exec(t);
    if (m) return '|Δ| = ' + m[1] + ' м²; площадь объекта оценки — ' + m[2] + ' м²';
    m = /^([\d.,]+)\s+days?\s+before\s+(?:the\s+)?reference\s+date$/i.exec(t);
    if (m) return m[1] + ' дн. до даты оценки';
    m = /^distance\s+([\d.,]+)\s*m,\s*radius\s+([\d.,]+)\s*m$/i.exec(t);
    if (m) return m[1] + ' м от объекта; радиус поиска — ' + m[2] + ' м';
    m = /^subject=(\d+)\s+rooms?,\s*candidate=(\d+)\s+rooms?,\s*\|Δ\|=(\d+)$/i.exec(t);
    if (m) return 'комнат у объекта — ' + m[1] + ', у аналога — ' + m[2] + ', |Δ| = ' + m[3];
    return raw;
  }

  /* Lightweight local normaliser; the full table lives in ProjectCompare. */
  function explanationData(item) {
    var raw = item && item.score_explanation;
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
    if (Array.isArray(raw.components)) {
      var totalWeight = 0;
      var used = {};
      var components = raw.components.filter(function (c) { return c && typeof c === 'object'; }).map(function (c, index) {
        var name = String(c.name || c.key || ('component_' + (index + 1)));
        used[name] = true;
        var weight = toNum(c.weight);
        if (weight == null) weight = 0;
        totalWeight += weight;
        var contribution = toNum(c.contribution);
        if (contribution == null) {
          var value = toNum(c.value);
          if (value != null) contribution = weight * value;
        }
        return {
          name: name,
          label: componentLabel(name),
          weight: weight,
          contribution: contribution,
          detail: c.detail == null ? '' : String(c.detail),
          detailText: localizeDetail(c.detail)
        };
      });
      var points = 0;
      components.forEach(function (c) {
        c.weightPct = totalWeight > 0 ? (c.weight / totalWeight) * 100 : null;
        c.points = contribution_(c);
        if (c.points != null) points += c.points;
      });
      function contribution_(c) {
        if (c.contribution == null || totalWeight <= 0) return null;
        return (c.contribution / totalWeight) * 100;
      }
      var missing = [];
      if (raw.weights && typeof raw.weights === 'object' && !Array.isArray(raw.weights)) {
        Object.keys(raw.weights).forEach(function (key) {
          if (!used[key]) missing.push({ name: key, label: componentLabel(key), weight: toNum(raw.weights[key]) });
        });
      }
      return {
        structured: true,
        algorithm: raw.algorithm_version || '',
        components: components,
        missing: missing,
        totalWeight: totalWeight,
        pointsSum: totalWeight > 0 ? points : null
      };
    }
    var legacy = U.objectEntries(raw)
      .filter(function (entry) { return entry.value == null || (typeof entry.value !== 'object'); })
      .map(function (entry) { return { key: entry.key, label: LEGACY_LABELS[entry.key] || componentLabel(entry.key), value: U.valueSummary(entry.value) }; });
    if (!legacy.length) return null;
    return { structured: false, legacy: legacy };
  }

  function ComparableExplanation(props) {
    var item = props.item;
    var data = explanationData(item);
    if (!data) {
      return h('div', { className: 'small muted wc-expl-empty' }, 'Объяснение не передано сервером');
    }
    var summary = h(
      'summary',
      { className: 'wc-expl__summary' },
      h(P.Icon, { name: 'sparkles', size: 14 }),
      h('span', { className: 'wc-expl__summary-title' }, 'Почему предложен'),
      h('span', { className: 'wc-expl__summary-score' }, fmtScore100(item.score) + ' / 100')
    );
    if (!data.structured) {
      return h(
        'details',
        { className: 'wc-expl', 'data-wc': 'why' },
        summary,
        h(
          'div',
          { className: 'wc-expl__body' },
          h(
            'div',
            { className: 'score-explanation' },
            data.legacy.map(function (entry) {
              return h('span', { key: entry.key, className: 'score-explanation__item' }, entry.label + ': ' + entry.value);
            })
          ),
          h('p', { className: 'wc-expl__warn' }, 'Высокая оценка близости не доказывает пригодность аналога — проверьте характеристики и источник.')
        )
      );
    }
    return h(
      'details',
      { className: 'wc-expl', 'data-wc': 'why' },
      summary,
      h(
        'div',
        { className: 'wc-expl__body' },
        h(
          'div',
          { className: 'wc-expl__table-wrap' },
          h(
            'table',
            { className: 'wc-expl-table' },
            h('caption', { className: 'visually-hidden' }, 'Почему аналог предложен: критерии оценки близости'),
            h(
              'thead',
              null,
              h(
                'tr',
                null,
                h('th', { scope: 'col' }, 'Критерий'),
                h('th', { scope: 'col' }, 'Вес'),
                h('th', { scope: 'col' }, 'Вклад в сходство'),
                h('th', { scope: 'col' }, 'Детали')
              )
            ),
            h(
              'tbody',
              null,
              data.components.map(function (c) {
                return h(
                  'tr',
                  { key: c.name },
                  h('th', { scope: 'row' }, c.label),
                  h('td', { className: 'mono' }, U.fmtNumber(c.weight, 2) + (c.weightPct != null ? ' (' + U.fmtPercent(c.weightPct, 0) + ' суммы)' : '')),
                  h('td', { className: 'mono' }, c.points == null ? '—' : U.fmtNumber(c.points, 1) + ' из 100'),
                  h('td', { title: c.detail }, c.detailText || '—')
                );
              })
            ),
            h(
              'tfoot',
              null,
              h(
                'tr',
                null,
                h('th', { scope: 'row' }, 'Итого'),
                h('td', { className: 'mono' }, U.fmtNumber(data.totalWeight, 2)),
                h('td', { className: 'mono strong' }, data.pointsSum == null ? '—' : U.fmtNumber(data.pointsSum, 1) + ' из 100'),
                h('td', null, 'Σ вкладов / Σ весов доступных критериев')
              )
            )
          )
        ),
        data.missing.length
          ? h(
              'p',
              { className: 'wc-expl__missing' },
              'Не участвовали в оценке (нет данных): ' +
                data.missing.map(function (m) { return m.label + (m.weight != null ? ' (вес ' + U.fmtNumber(m.weight, 2) + ')' : ''); }).join(', ') + '.'
            )
          : null,
        h('p', { className: 'wc-expl__warn' }, 'Высокая оценка близости не доказывает пригодность аналога для расчёта — проверьте характеристики, источник и дату наблюдения.')
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Comparable card                                                    */
  /* ------------------------------------------------------------------ */

  function ComparableCard(props) {
    var item = props.item;
    var snapshot = snapshotOf(item);
    var meta = statusMeta(item.status);
    var titleId = 'wc-cmp-title-' + String(item.id || '').replace(/[^a-zA-Z0-9_-]/g, '');
    var address = addressOf(item);
    var url = sourceUrlOf(item);
    var currency = snapshot.currency || '';
    var price = toNum(snapshot.price);
    var area = toNum(snapshot.area_m2);
    var ppm2 = toNum(snapshot.price_per_m2);
    if (ppm2 == null && price != null && area != null && area > 0) ppm2 = price / area;
    var observed = item.observed_at || snapshot.observed_at;
    var source = item.source || snapshot.source || '';
    var score = scorePct(item.score);
    var author = approverLabel(item);
    var canDecide = props.canApprove && (item.status === 'proposed' || item.status === 'selected');
    var canCompare = item.status === 'approved' || item.status === 'selected';

    var facts = [];
    if (source) facts.push({ label: 'Источник', value: source });
    if (observed) facts.push({ label: 'Наблюдение', value: U.fmtDate(observed) });
    if (price != null) facts.push({ label: 'Цена', value: U.fmtMoney(price, currency) });
    if (area != null) facts.push({ label: 'Площадь', value: U.fmtNumber(area) + ' м²' });
    if (ppm2 != null) facts.push({ label: 'Цена за м²', value: U.fmtMoney(ppm2, currency) });
    if (toNum(snapshot.rooms) != null) {
      var rooms = toNum(snapshot.rooms);
      facts.push({ label: 'Комнатность', value: rooms === 0 ? 'Студия' : rooms + ' комн.' });
    }
    if (toNum(snapshot.floor) != null) {
      var floorNo = toNum(snapshot.floor);
      var floorsTotal = toNum(snapshot.floors_total);
      facts.push({ label: 'Этаж', value: String(floorNo) + (floorsTotal != null ? ' / ' + floorsTotal : '') + ' эт.' });
    }
    if (toNum(snapshot.year_built) != null) facts.push({ label: 'Год', value: String(toNum(snapshot.year_built)) + ' г.' });

    var actions = [];
    if (canDecide) {
      actions.push(h(
        P.Button,
        {
          key: 'approve', variant: 'secondary', size: 'sm',
          iconLeft: h(P.Icon, { name: 'check', size: 15 }),
          onClick: function () { props.onApprove(item); },
          'data-wc': 'item-approve'
        },
        'Утвердить'
      ));
      actions.push(h(
        P.Button,
        {
          key: 'reject', variant: 'ghost', size: 'sm',
          iconLeft: h(P.Icon, { name: 'x', size: 15 }),
          onClick: function () { props.onReject(item); },
          'data-wc': 'item-reject'
        },
        'Отклонить'
      ));
    }
    if (canCompare) {
      actions.push(h(
        P.Button,
        {
          key: 'compare', variant: 'secondary', size: 'sm',
          iconLeft: h(P.Icon, { name: 'columns', size: 15 }),
          onClick: function () { props.onCompare(item); },
          'data-wc': 'item-compare',
          'aria-label': 'К сравнению: ' + address
        },
        'К сравнению'
      ));
    }
    actions.push(h(
      P.Button,
      {
        key: 'card', variant: 'ghost', size: 'sm',
        iconLeft: h(P.Icon, { name: 'file-text', size: 15 }),
        onClick: function () { props.onOpenCard(item); },
        'data-wc': 'item-card',
        'aria-label': 'Открыть карточку: ' + address
      },
      'Открыть карточку'
    ));

    return h(
      'li',
      {
        className: U.cx('wc-cmp-card', 'wc-cmp-card--' + (item.status || 'unknown'), props.selected ? 'wc-cmp-card--selected' : ''),
        'data-wc': 'comparable-card',
        'data-id': item.id,
        'data-status': item.status
      },
      h(
        'div',
        { className: 'wc-cmp-card__check' },
        h(P.Checkbox, {
          checked: !!props.selected,
          disabled: props.busy,
          onChange: function () { props.onToggle(item); },
          'aria-label': 'Выбрать аналог: ' + address + ' (' + meta.label + ')',
          'data-wc': 'select-item'
        })
      ),
      h(
        'article',
        { className: 'wc-cmp-card__body', 'aria-labelledby': titleId },
        h(
          'div',
          { className: 'wc-cmp-card__head' },
          h(
            'div',
            { className: 'wc-cmp-card__heading' },
            h('span', { className: 'wc-cmp-card__rank mono' }, '№ ' + (item.rank == null ? '—' : item.rank)),
            h('h3', { className: 'wc-cmp-card__title', id: titleId }, address)
          ),
          h(
            'div',
            { className: 'wc-cmp-card__badges' },
            h(P.Badge, { tone: meta.tone, pill: true, dot: true, className: 'wc-status-badge' }, meta.label)
          ),
          h(
            'div',
            { className: 'wc-cmp-card__score', title: 'Оценка близости по шкале 0–100 (score сервера × 100)' },
            h('span', { className: 'wc-cmp-card__score-label' }, 'Оценка близости'),
            h(
              'span',
              { className: 'wc-cmp-card__score-value' },
              score == null ? '—' : fmtScore100(item.score),
              h('span', { className: 'wc-cmp-card__score-max' }, ' / 100')
            )
          )
        ),
        h(
          'div',
          { className: 'wc-cmp-card__facts' },
          facts.map(function (fact) {
            return h(
              'span',
              { key: fact.label, className: 'wc-fact' },
              h('span', { className: 'wc-fact__label' }, fact.label + ':'),
              ' ',
              h('span', { className: 'wc-fact__value' }, fact.value)
            );
          }),
          url
            ? h(
                'a',
                { href: url, target: '_blank', rel: 'noopener noreferrer', className: 'wc-source-link', 'aria-label': 'Открыть источник: ' + address },
                'Открыть источник',
                h(P.Icon, { name: 'external-link', size: 12 })
              )
            : null
        ),
        item.status === 'approved'
          ? h(
              'div',
              { className: 'wc-cmp-card__approved' },
              h(P.Badge, { tone: 'success', pill: true, dot: true }, 'Снимок зафиксирован'),
              author ? h('span', { className: 'small' }, 'Утвердил: ', h('strong', null, author)) : null,
              item.approved_at ? h('span', { className: 'small muted' }, U.fmtDateTime(item.approved_at)) : null
            )
          : null,
        item.selection_reason
          ? h(
              'div',
              { className: 'wc-cmp-card__reason' },
              h('span', { className: 'wc-cmp-card__reason-label' }, item.status === 'approved' ? 'Обоснование выбора:' : 'Комментарий:'),
              ' ',
              h('span', null, item.selection_reason)
            )
          : null,
        h(ComparableExplanation, { item: item }),
        h('div', { className: 'wc-cmp-card__actions' }, actions)
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Bulk confirmation modal                                            */
  /* ------------------------------------------------------------------ */

  function BulkConfirmModal(props) {
    var pending = props.pending;
    if (!pending) return null;
    var meta = bulkActionMeta(pending.action);
    var skippedByEligibility = Math.max(0, (pending.selectedCount || pending.ids.length) - pending.ids.length);
    return h(
      P.Modal,
      {
        open: true,
        title: meta.confirmLabel || ('Подтвердить: ' + meta.label),
        subtitle: 'Одно действие применяется к выбранным аналогам одним запросом и меняет ревизию проекта.',
        size: 'sm',
        busy: props.busy,
        onClose: props.busy ? undefined : props.onClose,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: props.busy }, 'Отмена'),
          h(
            P.Button,
            {
              key: 'confirm',
              variant: meta.danger ? 'danger' : 'primary',
              onClick: props.onConfirm,
              loading: props.busy,
              'data-wc': 'bulk-confirm'
            },
            meta.confirmLabel || 'Подтвердить'
          )
        ]
      },
      h(
        'div',
        { className: 'stack wc-confirm' },
        props.error
          ? h(P.ProblemBanner, {
              error: props.error.error,
              title: props.error.title,
              description: props.error.description,
              onDismiss: props.busy ? undefined : props.onDismissError,
              onReload: props.error.conflict && !props.busy ? props.onReload : null
            })
          : null,
        h(P.Banner, { tone: meta.danger ? 'warning' : 'info' }, meta.description),
        h(P.DetailList, {
          items: [
            { label: 'Действие', value: meta.label },
            { label: 'Будет обработано', value: pending.ids.length + ' ' + pluralize(pending.ids.length, 'аналог', 'аналога', 'аналогов') },
            { label: 'Выбрано всего', value: (pending.selectedCount || pending.ids.length) + ' ' + pluralize(pending.selectedCount || pending.ids.length, 'аналог', 'аналога', 'аналогов') },
            { label: 'Причина', value: pending.reason ? pending.reason : 'не указана' }
          ]
        }),
        skippedByEligibility > 0
          ? h(P.Banner, { tone: 'info' }, 'Не подходят под действие и будут пропущены: ' + skippedByEligibility + '. Обрабатываются только выбранные аналоги с допустимым текущим статусом.')
          : null,
        h(
          'p',
          { className: 'small muted', style: { margin: 0 } },
          'Причину можно изменить в поле «Причина / комментарий» на панели массовых действий до подтверждения.'
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Finish selection modal                                             */
  /* ------------------------------------------------------------------ */

  function FinishSelectionModal(props) {
    if (!props.open) return null;
    var summary = props.summary || {};
    var notEnough = summary.hasCounts && summary.required && summary.approved < summary.min;
    var confirmDisabled = props.busy || notEnough;
    return h(
      P.Modal,
      {
        open: true,
        title: 'Завершить подбор аналогов',
        subtitle: 'Подбор закрывается целиком; нерассмотренные кандидаты не удаляются, а получают статус «не использован».',
        size: 'md',
        busy: props.busy,
        onClose: props.busy ? undefined : props.onClose,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: props.busy }, 'Отмена'),
          h(
            P.Button,
            {
              key: 'finish',
              variant: 'primary',
              onClick: props.onConfirm,
              loading: props.busy,
              disabled: confirmDisabled,
              iconLeft: h(P.Icon, { name: 'flag', size: 16 }),
              'data-wc': 'finish-confirm'
            },
            'Завершить подбор'
          )
        ]
      },
      h(
        'div',
        { className: 'stack wc-confirm' },
        props.error
          ? h(P.ProblemBanner, {
              error: props.error.error,
              title: props.error.title,
              description: props.error.description,
              onDismiss: props.busy ? undefined : props.onDismissError,
              onReload: props.error.conflict && !props.busy ? props.onReload : null
            })
          : null,
        h(
          P.Banner,
          { tone: 'info' },
          'Нерассмотренные кандидаты получат статус «не использован» и останутся в истории; в расчёте участвуют только утверждённые.'
        ),
        h(P.DetailList, {
          items: [
            { label: 'Утверждено', value: summary.approved == null ? '—' : String(summary.approved) },
            { label: 'Будет отмечено «не использован»', value: summary.unconsidered == null ? '—' : String(summary.unconsidered) },
            { label: 'Требуется по методике', value: summary.minText || '—' },
            { label: 'Методика', value: summary.methodTitle || 'не определена сервером' }
          ]
        }),
        notEnough
          ? h(
              P.Banner,
              { tone: 'warning', title: 'Утверждённых аналогов пока недостаточно' },
              'Утверждено ' + summary.approved + ', требуется ' + (summary.required ? '≥' + summary.min : '—') +
                '. Сервер отклонит завершение, пока минимум не выполнен. Утвердите подходящие аналоги и повторите.'
            )
          : null,
        !notEnough && summary.readinessSummary && summary.readinessReady === false
          ? h(P.Banner, { tone: 'warning' }, summary.readinessSummary)
          : null,
        h(
          'p',
          { className: 'small muted', style: { margin: 0 } },
          'После завершения нерассмотренные кандидаты можно вернуть в подбор массовым действием «Восстановить».'
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Main screen                                                        */
  /* ------------------------------------------------------------------ */

  function ProjectComparables(props) {
    var project = props.project || {};
    var projectId = props.projectId || project.id || '';
    var navigate = typeof props.navigate === 'function' ? props.navigate : null;
    var canApprove = AppStore.can('comparable.approve');

    var [filter, setFilter] = React.useState('all');
    var [query, setQuery] = React.useState('');
    var debouncedQuery = Forms.useDebounced(query, 200);
    var [selectedMap, setSelectedMap] = React.useState({});
    var [searchOpen, setSearchOpen] = React.useState(false);
    var [jobId, setJobId] = React.useState(null);
    var [searchError, setSearchError] = React.useState(null);
    var [decision, setDecision] = React.useState(null);
    var [addOpen, setAddOpen] = React.useState(false);
    var [fallbackCard, setFallbackCard] = React.useState(null);

    var [knownRevision, setKnownRevision] = React.useState(Number(project.revision) || 0);
    var [bulkReason, setBulkReason] = React.useState('');
    var [bulkPending, setBulkPending] = React.useState(null);
    var [bulkBusy, setBulkBusy] = React.useState(false);
    var [bulkRunningAction, setBulkRunningAction] = React.useState(null);
    var [bulkError, setBulkError] = React.useState(null);
    var [bulkNotice, setBulkNotice] = React.useState(null);

    var [finishOpen, setFinishOpen] = React.useState(false);
    var [finishBusy, setFinishBusy] = React.useState(false);
    var [finishError, setFinishError] = React.useState(null);
    var [finishResult, setFinishResult] = React.useState(null);

    React.useEffect(function () {
      var pr = Number(project.revision) || 0;
      if (pr > 0) {
        setKnownRevision(function (prev) { return pr > prev ? pr : prev; });
      }
    }, [project.revision]);

    var expectedRevision = Math.max(Number(project.revision) || 0, Number(knownRevision) || 0);

    var comparablesState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/comparables', { signal: signal }); },
      [projectId]
    );

    var methodReq = methodRequestFromProject(project);
    var readinessDeps = [projectId, project.revision, project.selected_method_code || '', project.selected_method_version || 0, JSON.stringify(project.method_parameters || {})];
    var readinessState = Forms.useAsync(
      function (signal) {
        return API.post('/projects/' + projectId + '/readiness', methodReq, { signal: signal }).catch(function (error) {
          if (API.isAbort(error)) throw error;
          return null;
        });
      },
      readinessDeps
    );

    var items = (comparablesState.data && comparablesState.data.items) || [];
    var approved = items.filter(function (item) { return item.status === 'approved'; });
    var selectedList = items.filter(function (item) { return item.status === 'selected'; });
    var proposed = items.filter(function (item) { return item.status === 'proposed'; });
    var itemsKey = items.map(function (item) { return item.id + ':' + item.status; }).join('|');

    /* Drop selected ids that disappeared from the reloaded list. */
    React.useEffect(function () {
      setSelectedMap(function (prev) {
        var valid = {};
        var changed = false;
        Object.keys(prev).forEach(function (id) {
          if (prev[id] && items.some(function (item) { return item.id === id; })) valid[id] = true;
          else changed = true;
        });
        return changed ? valid : prev;
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [itemsKey]);

    var counts = { all: items.length };
    ['proposed', 'selected', 'approved', 'rejected', 'not_used', 'excluded'].forEach(function (status) {
      counts[status] = items.filter(function (item) { return item.status === status; }).length;
    });

    var tokens = debouncedQuery.trim().toLowerCase().split(/\s+/).filter(Boolean);
    function matchesSearch(item) {
      if (!tokens.length) return true;
      var snapshot = snapshotOf(item);
      var parts = [
        addressOf(item), item.source, snapshot.source, snapshot.city, snapshot.region,
        snapshot.wall_material, snapshot.condition, snapshot.property_type,
        item.selection_reason, item.observation_id, snapshot.listing_id, snapshot.observation_id,
        statusMeta(item.status).label, item.rank == null ? '' : String(item.rank)
      ];
      ['price', 'area_m2', 'price_per_m2', 'rooms', 'floor', 'floors_total', 'year_built'].forEach(function (key) {
        if (snapshot[key] != null && snapshot[key] !== '') parts.push(String(snapshot[key]));
      });
      var haystack = parts.join(' ').toLowerCase();
      return tokens.every(function (token) { return haystack.indexOf(token) !== -1; });
    }

    var filtered = items.filter(function (item) {
      if (filter !== 'all' && item.status !== filter) return false;
      return matchesSearch(item);
    });

    var selectedItems = items.filter(function (item) { return !!selectedMap[item.id]; });
    var selectedIds = selectedItems.map(function (item) { return item.id; });
    var pageIds = filtered.map(function (item) { return item.id; });
    var allOnPageSelected = pageIds.length > 0 && pageIds.every(function (id) { return !!selectedMap[id]; });
    var ready = !!readinessState.data;
    var readinessData = ready ? readinessState.data : null;
    var rcounts = readinessData && readinessData.counts && readinessData.counts.comparables ? readinessData.counts.comparables : null;
    var readinessComparables = rcounts ? {
      total: toNum(rcounts.total) || 0,
      proposed: toNum(rcounts.proposed) || 0,
      selected: toNum(rcounts.selected) || 0,
      approved: toNum(rcounts.approved) || 0,
      rejected: toNum(rcounts.rejected) || 0,
      notUsed: toNum(rcounts.not_used) || 0,
      excluded: toNum(rcounts.excluded) || 0,
      /* Сервер отдаёт required как int (1/0), а не только boolean. */
      required: rcounts.required === true || Number(rcounts.required) > 0,
      min: toNum(rcounts.min) || 0
    } : null;

    var summaryApproved = readinessComparables ? readinessComparables.approved : approved.length;
    var summaryUnconsidered = readinessComparables
      ? readinessComparables.proposed + readinessComparables.selected
      : proposed.length + selectedList.length;
    var summaryRequired = readinessComparables ? readinessComparables.required : null;
    var summaryMin = readinessComparables ? readinessComparables.min : null;
    var summaryMinText = summaryMin == null
      ? '— (нет данных readiness)'
      : (summaryRequired ? '≥ ' + summaryMin : 'не требуется (0)');
    var summaryMethodTitle = readinessData && (readinessData.method_title || readinessData.method_code)
      ? String(readinessData.method_title || readinessData.method_code) + (readinessData.method_version ? ' (v' + readinessData.method_version + ')' : '')
      : '';
    var readinessReady = !!(readinessData && readinessData.ready === true);
    var readinessSummary = readinessData && typeof readinessData.summary === 'string' ? readinessData.summary : '';
    var summary = {
      approved: summaryApproved,
      unconsidered: summaryUnconsidered,
      required: summaryRequired,
      min: summaryMin,
      hasCounts: !!readinessComparables,
      minText: summaryMinText,
      methodTitle: summaryMethodTitle,
      readinessReady: readinessReady,
      readinessSummary: readinessSummary
    };

    var localUnconsidered = proposed.length + selectedList.length;
    var finishClosed = !!project.selection_closed_at || !!finishResult;
    var finishDone = finishClosed && localUnconsidered === 0;
    var finishBlockedByStatus = READINESS_TERMINAL.indexOf(project.status) !== -1;
    var finishDisabled = !canApprove || finishBusy || finishDone || finishBlockedByStatus;

    function reloadAll() {
      comparablesState.reload();
      readinessState.reload();
      if (typeof props.onProjectChange === 'function') props.onProjectChange();
    }

    function goPath(path) {
      if (navigate) {
        navigate(path);
        return;
      }
      window.location.hash = '#/' + String(path).replace(/^\/+/, '');
    }

    function goTab(tab) {
      goPath('/projects/' + projectId + '/' + tab);
    }

    function rememberCompareRefs(list) {
      var refs = [];
      (list || []).forEach(function (item) {
        var ref = compareRefOf(item);
        if (ref && refs.indexOf(ref) === -1) refs.push(ref);
      });
      if (refs.length) rememberCompare(projectId, refs);
      return refs;
    }

    function pathToCompare(list) {
      var base = '/projects/' + projectId + '/compare';
      if (list && list.length) {
        return base + '?cmp_ids=' + encodeURIComponent(list.map(function (item) { return item.id; }).join(','));
      }
      return base;
    }

    function openCompare(list) {
      if (list && list.length) rememberCompareRefs(list);
      goPath(pathToCompare(list));
    }

    function openItemCompare(item) {
      rememberCompareRefs([item]);
      goPath(pathToCompare([item]));
    }

    function goCalculation() {
      goTab('calculation');
    }

    function toggleSelected(id) {
      setSelectedMap(function (prev) {
        var next = Object.assign({}, prev);
        if (next[id]) delete next[id];
        else next[id] = true;
        return next;
      });
    }

    function toggleAllOnPage() {
      setSelectedMap(function (prev) {
        var next = Object.assign({}, prev);
        if (allOnPageSelected) {
          pageIds.forEach(function (id) { delete next[id]; });
        } else {
          pageIds.forEach(function (id) { next[id] = true; });
        }
        return next;
      });
    }

    function clearSelection() {
      setSelectedMap({});
    }

    function openObjectCard(item) {
      var snapshot = snapshotOf(item);
      var listingId = snapshot.listing_id ? String(snapshot.listing_id) : '';
      var observationId = item.observation_id ? String(item.observation_id) : (snapshot.observation_id ? String(snapshot.observation_id) : '');
      if (window.ObjectCard && typeof window.ObjectCard.open === 'function') {
        try {
          window.ObjectCard.open({
            projectId: projectId,
            listingId: listingId,
            observationId: observationId,
            onChanged: reloadAll,
            onClosed: reloadAll
          });
          return;
        } catch (error) {
          /* fall through to the snapshot panel */
        }
      }
      setFallbackCard(item);
    }

    /* ---------------- bulk actions ---------------- */

    function eligibleFor(action) {
      return selectedItems.filter(function (item) { return bulkEligible(action, item.status); });
    }

    function buildBulkError(error) {
      if (!error) return null;
      if (error.code === 'revision_conflict') {
        return {
          error: error,
          conflict: true,
          title: 'Конфликт версий — данные перечитаны',
          description: API.errorText(error) + ' Актуальные ревизия и список аналогов перечитаны с сервера. Проверьте выбор и повторите действие.'
        };
      }
      if (error.code === 'comparable_not_found' || error.code === 'empty_selection' || error.code === 'invalid_bulk_action') {
        return {
          error: error,
          conflict: false,
          title: 'Список аналогов изменился',
          description: API.errorText(error) + ' Список перечитан — выберите аналоги заново.'
        };
      }
      return { error: error, conflict: error.status === 409, title: 'Не удалось выполнить массовое действие', description: API.errorText(error) };
    }

    async function executeBulk(action, ids, reason) {
      if (!ids || !ids.length) return;
      var meta = bulkActionMeta(action);
      setBulkBusy(true);
      setBulkRunningAction(action);
      setBulkError(null);
      setBulkNotice(null);
      try {
        var payload = { action: action, ids: ids, expected_revision: expectedRevision };
        if (reason) payload.reason = reason;
        var result = await API.post('/projects/' + projectId + '/comparables/bulk', payload);
        setBulkPending(null);
        setSelectedMap({});
        setBulkReason('');
        setBulkNotice(result);
        setFinishResult(null);
        if (result && result.revision) {
          setKnownRevision(function (prev) { return Math.max(prev, Number(result.revision) || 0); });
        }
        var updated = result && result.updated != null ? result.updated : 0;
        var skipped = result && result.skipped != null ? result.skipped : 0;
        if (updated > 0) {
          window.Toast.push('Готово: «' + meta.label + '» — обновлено ' + updated + (skipped ? ', пропущено ' + skipped : '') + '.', { tone: 'success' });
        } else {
          window.Toast.push('«' + meta.label + '»: ничего не изменилось — пропущено ' + skipped + '.', { tone: 'default' });
        }
        reloadAll();
      } catch (error) {
        if (API.isAbort(error)) return;
        var built = buildBulkError(error);
        var isListProblem = error.code === 'comparable_not_found' || error.code === 'empty_selection' || error.code === 'invalid_bulk_action';
        if (isListProblem) {
          setBulkPending(null);
          setBulkError(built);
          setSelectedMap({});
          reloadAll();
        } else {
          setBulkError(built);
          if (error.status === 409) reloadAll();
        }
      } finally {
        setBulkBusy(false);
        setBulkRunningAction(null);
      }
    }

    function startBulk(action) {
      if (!canApprove || bulkBusy) return;
      var meta = bulkActionMeta(action);
      var eligible = eligibleFor(action);
      if (!eligible.length) return;
      var ids = eligible.map(function (item) { return item.id; });
      var reason = bulkReason.trim();
      setBulkError(null);
      setBulkNotice(null);
      if (meta.confirm) {
        setBulkPending({ action: action, ids: ids, reason: reason, selectedCount: selectedItems.length, label: meta.label });
      } else {
        executeBulk(action, ids, reason);
      }
    }

    function confirmBulk() {
      if (!bulkPending || bulkBusy) return;
      executeBulk(bulkPending.action, bulkPending.ids, bulkPending.reason);
    }

    function closeBulkModal() {
      if (bulkBusy) return;
      setBulkPending(null);
      setBulkError(null);
    }

    /* ---------------- finish selection ---------------- */

    function finishPayload() {
      var payload = Object.assign({ expected_revision: expectedRevision }, methodRequestFromProject(project));
      if (!payload.method_code && readinessData && readinessData.method_code) {
        payload.method_code = readinessData.method_code;
        if (!payload.method_version && readinessData.method_version) payload.method_version = readinessData.method_version;
      }
      return payload;
    }

    function openFinish() {
      if (finishDisabled) return;
      setFinishError(null);
      setFinishOpen(true);
    }

    async function submitFinish() {
      if (finishBusy) return;
      setFinishBusy(true);
      setFinishError(null);
      try {
        var result = await API.post('/projects/' + projectId + '/comparables/finish', finishPayload());
        setFinishOpen(false);
        setFinishResult(result || null);
        setBulkNotice(null);
        setBulkError(null);
        setSelectedMap({});
        if (result && result.revision) {
          setKnownRevision(function (prev) { return Math.max(prev, Number(result.revision) || 0); });
        }
        window.Toast.push('Подбор аналогов завершён.', { tone: 'success' });
        reloadAll();
      } catch (error) {
        if (API.isAbort(error)) return;
        if (error.code === 'revision_conflict') {
          setFinishError({
            error: error,
            conflict: true,
            title: 'Конфликт версий — данные перечитаны',
            description: API.errorText(error) + ' Сводка и ревизия обновлены; проверьте её и подтвердите завершение ещё раз.'
          });
          reloadAll();
        } else if (error.code === 'insufficient_comparables') {
          setFinishError({
            error: error,
            conflict: false,
            insufficient: true,
            title: 'Недостаточно утверждённых аналогов',
            description: API.errorText(error) + ' Утвердите необходимое количество аналогов и повторите завершение подбора.'
          });
          comparablesState.reload();
          readinessState.reload();
          if (typeof props.onProjectChange === 'function') props.onProjectChange();
        } else {
          setFinishError({
            error: error,
            conflict: false,
            title: 'Не удалось завершить подбор аналогов',
            description: API.errorText(error)
          });
          if (error.status === 409) reloadAll();
        }
      } finally {
        setFinishBusy(false);
      }
    }

    function closeFinish() {
      if (finishBusy) return;
      setFinishOpen(false);
      setFinishError(null);
    }

    /* ---------------- derived UI ---------------- */

    var bulkItems = BULK_ACTIONS.map(function (meta) {
      var eligible = eligibleFor(meta.action);
      return { meta: meta, eligible: eligible.length };
    });
    var compareSelectedDisabled = !selectedItems.length || bulkBusy;

    var bulkNoticeBlock = null;
    if (bulkNotice) {
      var noticeMeta = bulkActionMeta(bulkNotice.action);
      var nUpdated = bulkNotice.updated != null ? bulkNotice.updated : 0;
      var nSkipped = bulkNotice.skipped != null ? bulkNotice.skipped : 0;
      bulkNoticeBlock = h(
        P.Banner,
        {
          tone: nUpdated > 0 ? 'success' : 'warning',
          title: '«' + noticeMeta.label + '»: обновлено ' + nUpdated + ', пропущено ' + nSkipped,
          onDismiss: function () { setBulkNotice(null); }
        },
        nSkipped > 0
          ? 'Пропущенные аналоги уже были в целевом статусе или переход для них недопустим. Список и ревизия проекта перечитаны.'
          : 'Список, сводка готовности и ревизия проекта обновлены.'
      );
    }

    var finishBoard = null;
    if (items.length && !comparablesState.error) {
      var finishChildren = [];
      if (finishResult) {
        var movedTo = finishResult.moved_to || '';
        var finishMsg = finishResult.message || 'Подбор завершён.';
        var stageText = movedTo
          ? (U.PROJECT_STATUS[movedTo] ? U.PROJECT_STATUS[movedTo] + ' (' + movedTo + ')' : movedTo)
          : (U.PROJECT_STATUS[project.status] || project.status || '—') + ' (этап не изменился)';
        finishChildren.push(h(
          P.Banner,
          { key: 'finish-result', tone: 'success', title: 'Подбор аналогов завершён' },
          h(
            'div',
            { className: 'wc-finish__result', 'data-wc': 'finish-result' },
            h('p', { className: 'wc-finish__message' }, finishMsg),
            h(
              'ul',
              { className: 'wc-finish__result-list' },
              h('li', null, 'Отмечено «не использован»: ', h('strong', null, String(finishResult.marked_not_used == null ? 0 : finishResult.marked_not_used))),
              h('li', null, 'Новый этап: ', h('strong', null, stageText)),
              h('li', null, 'Ревизия проекта: ', h('strong', null, finishResult.revision != null ? 'r' + finishResult.revision : '—')),
              h('li', null, 'Готовность к расчёту: ', h('strong', null, finishResult.ready_for_calculation ? 'да' : 'нет'))
            )
          )
        ));
      } else if (finishDone) {
        finishChildren.push(h(
          P.Banner,
          { key: 'finish-done', tone: 'success', title: 'Подбор аналогов завершён' },
          'Все кандидаты рассмотрены, нерассмотренных не осталось. В расчёте участвуют только утверждённые аналоги.'
        ));
      }

      finishChildren.push(h(
        'div',
        { key: 'finish-top', className: 'wc-finish' },
        h(
          'div',
          { className: 'wc-finish__main' },
          h(
            'p',
            { className: 'wc-finish__desc' },
            'Нерассмотренные кандидаты получат статус «не использован» и останутся в истории; в расчёте участвуют только утверждённые.'
          ),
          h(
            'ul',
            { className: 'wc-finish__stats', 'aria-label': 'Сводка перед завершением подбора' },
            h('li', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Утверждено'), h('strong', { className: 'wc-stat__value' }, String(summaryApproved))),
            h('li', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Нерассмотрено'), h('strong', { className: 'wc-stat__value' }, String(summaryUnconsidered))),
            h('li', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Требуется по методике'), h('strong', { className: 'wc-stat__value' }, summaryMinText)),
            h('li', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Всего кандидатов'), h('strong', { className: 'wc-stat__value' }, String(items.length)))
          ),
          summaryMethodTitle
            ? h('p', { className: 'small muted wc-finish__method' }, 'Методика: ' + summaryMethodTitle)
            : null,
          readinessSummary
            ? h('p', { className: 'small wc-finish__readiness ' + (readinessReady ? 'wc-finish__readiness--ok' : 'wc-finish__readiness--wait') }, readinessSummary)
            : null,
          finishDone && !finishResult && summaryUnconsidered === 0
            ? h('p', { className: 'small muted', style: { margin: 0 } }, 'Нерассмотренных кандидатов нет — подбор закрыт.')
            : null
        ),
        h(
          'div',
          { className: 'wc-finish__actions' },
          h(
            P.Button,
            {
              variant: 'primary',
              iconLeft: h(P.Icon, { name: 'flag', size: 16 }),
              onClick: openFinish,
              disabled: finishDisabled,
              loading: finishOpen && finishBusy,
              title: finishDone
                ? 'Подбор уже завершён'
                : !canApprove
                  ? 'Нужно право comparable.approve'
                  : finishBlockedByStatus
                    ? 'Завершение подбора недоступно на этом этапе проекта'
                    : 'Нерассмотренные кандидаты получат статус «не использован»',
              'data-wc': 'finish-open'
            },
            finishDone ? 'Подбор завершён' : 'Завершить подбор аналогов'
          ),
          readinessReady
            ? h(
                P.Button,
                {
                  variant: 'secondary',
                  iconLeft: h(P.Icon, { name: 'calculator', size: 16 }),
                  onClick: goCalculation,
                  'data-wc': 'go-calculation'
                },
                'К расчёту'
              )
            : null
        ),
        h(
          'p',
          { key: 'finish-rule', className: 'wc-finish__rule small muted' },
          'Утверждённые аналоги сохраняют зафиксированный снимок. Завершение меняет ревизию проекта; при изменении ревизии сервер вернёт 409 и данные будут перечитаны.'
        )
      ));

      finishBoard = h(
        P.Card,
        {
          key: 'finish',
          className: 'wc-finish-card',
          title: 'Завершение подбора аналогов',
          actions: finishDone
            ? h(P.Badge, { tone: 'success', pill: true, dot: true }, 'Подбор завершён')
            : h(P.Badge, { tone: summaryUnconsidered > 0 ? 'warning' : 'neutral', pill: true, dot: true }, summaryUnconsidered > 0 ? 'Нерассмотрено: ' + summaryUnconsidered : 'Все рассмотрены')
        },
        h('div', { className: 'stack' }, finishChildren),
        !canApprove
          ? h('p', { className: 'small muted', style: { margin: '10px 0 0' } }, 'Завершение подбора и массовые действия доступны пользователю с правом comparable.approve.')
          : null,
        finishBlockedByStatus && !finishDone
          ? h('p', { className: 'small muted', style: { margin: '10px 0 0' } }, 'Текущий этап проекта не позволяет завершить подбор аналогов.')
          : null
      );
    }

    var listContent;
    if (comparablesState.loading && !items.length) {
      listContent = h(P.LoadingBlock, { label: 'Загрузка аналогов…' });
    } else if (!items.length) {
      listContent = h(P.EmptyState, {
        icon: 'binoculars',
        title: 'Аналогов пока нет',
        text: 'Запустите поиск по рынку или добавьте аналог вручную. Для расчёта нужно не менее одного утверждённого аналога.',
        action: h(P.Button, { variant: 'primary', onClick: function () { setSearchOpen(true); } }, 'Запустить поиск')
      });
    } else if (!filtered.length) {
      listContent = h(P.EmptyState, {
        icon: 'search',
        title: 'Ничего не найдено',
        text: 'В выбранном статусе нет аналогов, подходящих под поисковый запрос. Измените фильтр или сбросьте поиск.',
        action: h(
          P.Button,
          {
            variant: 'secondary',
            onClick: function () { setFilter('all'); setQuery(''); }
          },
          'Сбросить фильтр и поиск'
        )
      });
    } else {
      listContent = h(
        'ul',
        { className: 'wc-cmp-list', 'aria-label': 'Кандидаты и утверждённые аналоги' },
        filtered.map(function (item) {
          return h(ComparableCard, {
            key: item.id,
            item: item,
            selected: !!selectedMap[item.id],
            busy: bulkBusy || finishBusy,
            canApprove: canApprove,
            onToggle: function () { toggleSelected(item.id); },
            onApprove: function () { setDecision({ comparable: item, status: 'approved' }); },
            onReject: function () { setDecision({ comparable: item, status: 'rejected' }); },
            onCompare: function () { openItemCompare(item); },
            onOpenCard: function () { openObjectCard(item); }
          });
        })
      );
    }

    var bulkPanel = items.length ? h(
      'div',
      { className: 'wc-bulk', role: 'group', 'aria-label': 'Массовые действия с аналогами' },
      h(
        'div',
        { className: 'wc-bulk__head' },
        h(
          'div',
          { className: 'wc-bulk__count' },
          h('strong', null, 'Выбрано: ' + selectedCountLabel(selectedItems.length)),
          h('span', { className: 'small muted' }, ' · на странице: ' + filtered.length + ' из ' + items.length)
        ),
        h(
          'div',
          { className: 'wc-bulk__select' },
          h(P.Checkbox, {
            label: 'Выбрать все на странице',
            checked: allOnPageSelected,
            disabled: !pageIds.length || bulkBusy,
            onChange: toggleAllOnPage,
            'data-wc': 'select-all-page'
          }),
          h(
            P.Button,
            {
              variant: 'ghost',
              size: 'sm',
              iconLeft: h(P.Icon, { name: 'x', size: 14 }),
              onClick: clearSelection,
              disabled: !selectedItems.length || bulkBusy,
              'data-wc': 'clear-selection'
            },
            'Очистить выбор'
          )
        )
      ),
      !canApprove
        ? h(P.Banner, { tone: 'info' }, 'Массовые действия доступны пользователю с правом comparable.approve.')
        : null,
      h(
        'div',
        { className: 'wc-bulk__actions' },
        bulkItems.map(function (entry) {
          var meta = entry.meta;
          var disabled = !canApprove || bulkBusy || entry.eligible === 0;
          return h(
            P.Button,
            {
              key: meta.action,
              variant: meta.danger ? 'ghost' : 'secondary',
              size: 'sm',
              disabled: disabled,
              loading: bulkBusy && bulkRunningAction === meta.action && !bulkPending,
              iconLeft: meta.danger
                ? h(P.Icon, { name: 'x', size: 14 })
                : meta.action === 'approve'
                  ? h(P.Icon, { name: 'check', size: 15 })
                  : meta.action === 'restore'
                    ? h(P.Icon, { name: 'rotate-ccw', size: 14 })
                    : meta.action === 'select' || meta.action === 'unapprove'
                      ? h(P.Icon, { name: 'list-checks', size: 14 })
                      : meta.action === 'not_used'
                        ? h(P.Icon, { name: 'minus', size: 14 })
                        : h(P.Icon, { name: 'filter-x', size: 14 }),
              title: !canApprove
                ? 'Нужно право comparable.approve'
                : entry.eligible === 0
                  ? (selectedItems.length ? 'Среди выбранных нет аналогов, к которым применимо действие' : 'Сначала выберите аналоги')
                  : meta.description,
              onClick: function () { startBulk(meta.action); },
              'data-wc': 'bulk-' + meta.action
            },
            meta.label
          );
        }),
        h(
          P.Button,
          {
            variant: 'primary',
            size: 'sm',
            iconLeft: h(P.Icon, { name: 'columns', size: 15 }),
            disabled: compareSelectedDisabled,
            title: selectedItems.length ? 'Открыть сравнение выбранных аналогов' : 'Сначала выберите аналоги. Все утверждённые доступны по кнопке «К сравнению»',
            onClick: function () { openCompare(selectedItems); },
            'data-wc': 'compare-selected'
          },
          'Сравнить выбранные'
        )
      ),
      h(
        'div',
        { className: 'wc-bulk__reason' },
        h(P.Input, {
          id: 'comparables-bulk-reason',
          label: 'Причина / комментарий (необязательно)',
          value: bulkReason,
          maxLength: 2000,
          placeholder: 'Например, причина отклонения или исключения',
          onChange: function (event) { setBulkReason(event.target.value); },
          hint: 'До 2000 символов. Сохраняется в поле «Обоснование выбора» у обработанных аналогов (если указано).'
        })
      )
    ) : null;

    var topActions = [
      h(P.Button, {
        key: 'reload', variant: 'ghost', size: 'sm',
        iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }),
        onClick: reloadAll,
        loading: comparablesState.refreshing,
        'data-wc': 'reload'
      }, 'Обновить'),
      h(P.Button, {
        key: 'compare', variant: 'secondary', size: 'sm',
        iconLeft: h(P.Icon, { name: 'columns', size: 15 }),
        onClick: function () { openCompare(null); },
        'data-wc': 'compare-open'
      }, 'К сравнению'),
      h(P.Button, {
        key: 'search', variant: 'primary', size: 'sm',
        iconLeft: h(P.Icon, { name: 'search', size: 15 }),
        onClick: function () { setSearchOpen(true); }
      }, 'Запустить поиск'),
      h(P.Button, {
        key: 'add', variant: 'secondary', size: 'sm',
        iconLeft: h(P.Icon, { name: 'plus', size: 15 }),
        onClick: function () { setAddOpen(true); }
      }, 'Добавить вручную')
    ];

    return h(
      'div',
      { className: 'stack wc-comparables' },
      h(
        P.Card,
        { title: 'Подбор аналогов', actions: topActions },
        h(
          'p',
          { className: 'small muted', style: { marginTop: 0 } },
          'Поиск выполняется по опубликованным рыночным наблюдениям на дату оценки. Результат приходит фоновой задачей; кандидаты ранжируются по оценке близости. Утверждённые аналоги фиксируют снимок и участвуют в расчёте.'
        ),
        h(P.DetailList, {
          items: [
            { label: 'Кандидатов', value: proposed.length },
            { label: 'Выбрано пользователем', value: selectedList.length },
            { label: 'Утверждено', value: approved.length },
            { label: 'Всего', value: items.length }
          ]
        }),
        !canApprove && items.length
          ? h('p', { className: 'small muted', style: { margin: '10px 0 0' } }, 'Утверждение аналогов и массовые действия доступны пользователю с правом comparable.approve.')
          : null,
        h(
          'div',
          { className: 'row wc-top-links' },
          h(
            P.Button,
            { variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'list-filter', size: 14 }), onClick: function () { setFilter('proposed'); }, disabled: !items.length },
            'Рассмотреть предложенные (' + proposed.length + ')'
          ),
          h(
            P.Button,
            { variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'columns', size: 14 }), onClick: function () { openCompare(approved); }, disabled: !approved.length },
            'Сравнить утверждённые (' + approved.length + ')'
          )
        )
      ),

      finishBoard,

      searchError
        ? h(P.ProblemBanner, { error: searchError, title: 'Не удалось запустить поиск', onDismiss: function () { setSearchError(null); } })
        : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Поиск аналогов',
            onSuccess: function () {
              window.Toast.push('Поиск аналогов завершён.', { tone: 'success' });
              reloadAll();
              setJobId(null);
            },
            onFailure: function () {
              comparablesState.reload();
              readinessState.reload();
              setJobId(null);
            }
          })
        : null,

      comparablesState.error
        ? h(P.ProblemBanner, { error: comparablesState.error, onRetry: comparablesState.reload })
        : h(
            P.Card,
            {
              title: 'Кандидаты и утверждённые аналоги',
              actions: h(P.Badge, { tone: 'neutral' }, 'Показано ' + filtered.length + ' из ' + items.length)
            },
            h(P.Tabs, {
              label: 'Фильтр аналогов по статусу',
              value: filter,
              onChange: setFilter,
              items: FILTERS.map(function (item) { return { value: item.value, label: item.label, count: counts[item.value] || 0 }; })
            }),
            h(
              'div',
              { className: 'wc-list-toolbar' },
              h(
                'div',
                { className: 'wc-list-toolbar__search' },
                h(P.Input, {
                  id: 'comparables-search-query',
                  label: 'Поиск по кандидатам',
                  type: 'search',
                  value: query,
                  placeholder: 'Адрес, источник, обоснование, цена…',
                  onChange: function (event) { setQuery(event.target.value); },
                  'data-wc': 'comparables-search'
                })
              ),
              query
                ? h(
                    P.Button,
                    { variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'x', size: 14 }), onClick: function () { setQuery(''); } },
                    'Сбросить поиск'
                  )
                : null,
              h('span', { className: 'small muted wc-list-toolbar__hint' }, 'Поиск идёт по загруженным кандидатам на этой странице.')
            ),
            bulkNoticeBlock,
            bulkError && !bulkPending
              ? h(P.ProblemBanner, {
                  error: bulkError.error,
                  title: bulkError.title,
                  description: bulkError.description,
                  onDismiss: function () { setBulkError(null); },
                  onReload: bulkError.conflict ? function () { setBulkError(null); reloadAll(); } : null
                })
              : null,
            bulkPanel,
            h('div', { className: 'wc-list-body' }, listContent)
          ),

      h(SearchComparablesModal, {
        open: searchOpen,
        projectId: projectId,
        defaultDate: (project && project.valuation_date) || '',
        onClose: function () { setSearchOpen(false); },
        onStarted: function (accepted) {
          setSearchOpen(false);
          setSearchError(null);
          if (accepted && accepted.job_id) setJobId(accepted.job_id);
        },
        onError: function (error) { setSearchError(error); }
      }),

      h(ComparableDecisionModal, {
        decision: decision,
        projectId: projectId,
        projectRevision: expectedRevision,
        onProjectChange: function () {
          if (typeof props.onProjectChange === 'function') props.onProjectChange();
        },
        onClose: function () { setDecision(null); },
        onDone: function () {
          setDecision(null);
          setBulkNotice(null);
          setBulkError(null);
          comparablesState.reload();
          readinessState.reload();
          if (typeof props.onProjectChange === 'function') props.onProjectChange();
        }
      }),

      h(AddComparableModal, {
        open: addOpen,
        projectId: projectId,
        onClose: function () { setAddOpen(false); },
        onCreated: function () {
          setAddOpen(false);
          comparablesState.reload();
          readinessState.reload();
          if (typeof props.onProjectChange === 'function') props.onProjectChange();
        }
      }),

      fallbackCard
        ? h(ObjectSnapshotModal, { item: fallbackCard, onClose: function () { setFallbackCard(null); } })
        : null,

      h(BulkConfirmModal, {
        pending: bulkPending,
        busy: bulkBusy,
        error: bulkError,
        onClose: closeBulkModal,
        onConfirm: confirmBulk,
        onReload: function () { setBulkError(null); reloadAll(); },
        onDismissError: function () { setBulkError(null); }
      }),

      h(FinishSelectionModal, {
        open: finishOpen,
        summary: summary,
        busy: finishBusy,
        error: finishError,
        onClose: closeFinish,
        onConfirm: submitFinish,
        onReload: function () { setFinishError(null); reloadAll(); },
        onDismissError: function () { setFinishError(null); }
      })
    );
  }

  function selectedCountLabel(count) {
    return String(count) + ' ' + pluralize(count, 'аналог', 'аналога', 'аналогов');
  }

  /* ------------------------------------------------------------------ */
  /* Helpers shared with modal forms                                    */
  /* ------------------------------------------------------------------ */

  function methodRequestFromProject(project) {
    var out = {};
    if (!project) return out;
    if (project.selected_method_code) out.method_code = project.selected_method_code;
    if (project.selected_method_version) out.method_version = project.selected_method_version;
    var params = project.method_parameters;
    if (params && typeof params === 'object' && !Array.isArray(params) && Object.keys(params).length) out.parameters = params;
    return out;
  }

  /* ------------------------------------------------------------------ */
  /* Search                                                             */
  /* ------------------------------------------------------------------ */

  function SearchComparablesModal(props) {
    var form = Forms.useForm({
      key: 'comparables-search',
      initial: { as_of: props.defaultDate || U.toIsoDate(new Date()), radius_m: '', limit: '50' },
      validate: function (values) {
        return Forms.collect(
          ['as_of', Forms.dateISO(values.as_of)],
          ['radius_m', Forms.integer(values.radius_m, 0, 100000)],
          ['limit', Forms.integer(values.limit, 1, 200)]
        );
      },
      onSubmit: async function (values) {
        var payload = {};
        if (values.as_of) payload.as_of = values.as_of;
        if (values.radius_m !== '') payload.radius_m = Number(values.radius_m);
        if (values.limit !== '') payload.limit = Number(values.limit);
        var accepted = await API.post('/projects/' + props.projectId + '/comparables/search', payload);
        if (!accepted || !accepted.job_id) {
          throw new API.ApiError({ code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' }, { status: 202 });
        }
        props.onStarted(accepted);
        return accepted;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset({ as_of: props.defaultDate || U.toIsoDate(new Date()), radius_m: '', limit: '50' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Поиск аналогов по рынку',
        subtitle: 'Асинхронная задача: сервер вернёт 202 и job_id, прогресс опрашивается автоматически.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'run', variant: 'primary', onClick: form.submit, loading: form.submitting, iconLeft: h(P.Icon, { name: 'play', size: 16 }) }, 'Запустить поиск')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
        : null,
      h(P.Input, {
        id: 'search-as-of',
        label: 'Дата оценки (as_of)',
        type: 'date',
        value: form.values.as_of,
        onChange: function (event) { form.setField('as_of', event.target.value); },
        error: form.errors.as_of,
        hint: 'Будущие наблюдения отсекаются: нельзя использовать данные после даты оценки.'
      }),
      h(
        'div',
        { className: 'grid-2' },
        h(P.Input, {
          id: 'search-radius',
          label: 'Радиус, м',
          value: form.values.radius_m,
          onChange: function (event) { form.setField('radius_m', event.target.value); },
          error: form.errors.radius_m,
          inputMode: 'numeric',
          hint: 'Необязательно, до 100 000 м.'
        }),
        h(P.Input, {
          id: 'search-limit',
          label: 'Максимум кандидатов',
          value: form.values.limit,
          onChange: function (event) { form.setField('limit', event.target.value); },
          error: form.errors.limit,
          inputMode: 'numeric',
          hint: 'От 1 до 200.'
        })
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Approve / reject (single, existing flow)                           */
  /* ------------------------------------------------------------------ */

  function ComparableDecisionModal(props) {
    var decision = props.decision;
    var form = Forms.useForm({
      key: 'comparable-decision',
      initial: { selection_reason: '' },
      validate: function (values) {
        return Forms.collect(
          ['selection_reason', Forms.maxLen(values.selection_reason, 2000)],
          [
            'selection_reason',
            decision && decision.status === 'approved' && values.selection_reason.trim().length < 5
              ? 'Обоснование выбора обязательно (не короче 5 символов).'
              : ''
          ]
        );
      },
      onSubmit: async function (values) {
        var payload = {
          status: decision.status,
          expected_revision: props.projectRevision
        };
        if (values.selection_reason.trim()) payload.selection_reason = values.selection_reason.trim();
        var saved = await API.patch('/projects/' + props.projectId + '/comparables/' + decision.comparable.id, payload);
        window.Toast.push(decision.status === 'approved' ? 'Аналог утверждён, снимок зафиксирован.' : 'Аналог отклонён.', { tone: 'success' });
        form.reset();
        props.onDone(saved);
        return saved;
      }
    });

    React.useEffect(function () {
      if (decision) form.reset({ selection_reason: decision.comparable.selection_reason || '' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [decision]);

    if (!decision) return null;
    var item = decision.comparable;
    var approve = decision.status === 'approved';

    return h(
      P.Modal,
      {
        open: true,
        title: approve ? 'Утвердить аналог' : 'Отклонить аналог',
        subtitle: 'Снимок утверждённого аналога становится неизменяемым.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'apply', variant: approve ? 'primary' : 'danger', onClick: form.submit, loading: form.submitting }, approve ? 'Утвердить аналог' : 'Отклонить')
        ]
      },
      form.banner
        ? h(React.Fragment, null,
            h(Forms.ConflictPanel, {
              error: form.banner,
              revision: props.projectRevision,
              onReload: function () {
                form.clearBanner();
                if (props.onProjectChange) props.onProjectChange();
              }
            }),
            !form.banner.conflict
              ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
              : null
          )
        : null,
      h(P.Banner, { tone: approve ? 'info' : 'warning' },
        approve
          ? 'После утверждения снимок аналога сохраняется в неизменном виде: даже если рыночная запись изменится, расчёт и отчёт будут ссылаться на зафиксированные значения.'
          : 'Отклонённый кандидат не участвует в расчёте.'),
      h('div', { className: 'snapshot' }, h('div', { className: 'snapshot__head' }, h(P.Icon, { name: 'lock', size: 14 }), 'Текущий снимок кандидата'), h(SnapshotDetails, { snapshot: item.snapshot })),
      h(P.Textarea, {
        id: 'comparable-reason',
        label: approve ? 'Обоснование выбора' : 'Причина отклонения',
        rows: 3,
        value: form.values.selection_reason,
        onChange: function (event) { form.setField('selection_reason', event.target.value); },
        error: form.errors.selection_reason,
        maxLength: 2000,
        required: approve
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Manual comparable                                                  */
  /* ------------------------------------------------------------------ */

  function AddComparableModal(props) {
    var form = Forms.useForm({
      key: 'add-comparable',
      initial: {
        address: '',
        price: '',
        currency: 'RUB',
        area_m2: '',
        source: '',
        source_url: '',
        observed_at: '',
        observation_id: '',
        selection_reason: ''
      },
      validate: function (values) {
        var errors = Forms.collect(
          ['address', Forms.maxLen(values.address, 500)],
          ['price', values.price && !U.DECIMAL_RE.test(String(values.price).trim()) ? 'Цена — число.' : ''],
          ['area_m2', values.area_m2 && !U.AREA_RE.test(String(values.area_m2).replace(',', '.')) ? 'Площадь — число, до 2 знаков после точки.' : ''],
          ['source', Forms.maxLen(values.source, 200)],
          ['source_url', values.source_url && !U.safeExternalUrl(values.source_url) ? 'Ссылка должна начинаться с http:// или https://.' : ''],
          ['selection_reason', Forms.maxLen(values.selection_reason, 2000)]
        );
        if (!values.address.trim() && !values.price && !values.source_url) {
          errors.address = 'Заполните хотя бы адрес, цену или ссылку на источник.';
        }
        return errors;
      },
      onSubmit: async function (values) {
        var snapshot = {};
        if (values.address.trim()) snapshot.address = values.address.trim();
        if (values.price) snapshot.price = String(values.price).trim();
        if (values.currency.trim()) snapshot.currency = values.currency.trim().toUpperCase();
        if (values.area_m2) snapshot.area_m2 = String(values.area_m2).trim().replace(',', '.');
        if (values.source.trim()) snapshot.source = values.source.trim();
        if (values.source_url.trim()) snapshot.source_url = U.safeExternalUrl(values.source_url) || values.source_url.trim();
        if (values.observed_at) snapshot.observed_at = U.fromDateTimeLocal(values.observed_at);
        var payload = { snapshot: snapshot };
        if (values.observation_id.trim()) payload.observation_id = values.observation_id.trim();
        if (values.selection_reason.trim()) payload.selection_reason = values.selection_reason.trim();
        var comparable = await API.post('/projects/' + props.projectId + '/comparables', payload);
        window.Toast.push('Аналог добавлен. Утвердите его, чтобы зафиксировать снимок.', { tone: 'success' });
        form.reset();
        props.onCreated(comparable);
        return comparable;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset();
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Ручное добавление аналога',
        subtitle: 'Снимок сохраняется как есть; значения не пересчитываются.',
        size: 'lg',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Добавить аналог')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors }, onDismiss: form.clearBanner })
        : null,
      h(
        'div',
        { className: 'grid-2' },
        h(P.Input, {
          id: 'comparable-address',
          label: 'Адрес',
          value: form.values.address,
          onChange: function (event) { form.setField('address', event.target.value); },
          error: form.errors.address,
          maxLength: 500
        }),
        h(P.Input, {
          id: 'comparable-source',
          label: 'Источник',
          value: form.values.source,
          onChange: function (event) { form.setField('source', event.target.value); },
          error: form.errors.source,
          maxLength: 200,
          placeholder: 'Авито, ЦИАН, отчёт конкурента'
        }),
        h(P.Input, {
          id: 'comparable-price',
          label: 'Цена',
          value: form.values.price,
          onChange: function (event) { form.setField('price', event.target.value); },
          error: form.errors.price,
          inputMode: 'decimal',
          placeholder: '12500000'
        }),
        h(P.Input, {
          id: 'comparable-currency',
          label: 'Валюта',
          value: form.values.currency,
          onChange: function (event) { form.setField('currency', event.target.value); },
          maxLength: 3
        }),
        h(P.Input, {
          id: 'comparable-area',
          label: 'Площадь, м²',
          value: form.values.area_m2,
          onChange: function (event) { form.setField('area_m2', event.target.value); },
          error: form.errors.area_m2,
          inputMode: 'decimal'
        }),
        h(P.Input, {
          id: 'comparable-observed',
          label: 'Дата наблюдения',
          type: 'datetime-local',
          value: form.values.observed_at,
          onChange: function (event) { form.setField('observed_at', event.target.value); }
        }),
        h(P.Input, {
          id: 'comparable-url',
          label: 'Ссылка на источник',
          value: form.values.source_url,
          onChange: function (event) { form.setField('source_url', event.target.value); },
          error: form.errors.source_url,
          placeholder: 'https://…'
        }),
        h(P.Input, {
          id: 'comparable-observation',
          label: 'ID рыночного наблюдения',
          value: form.values.observation_id,
          onChange: function (event) { form.setField('observation_id', event.target.value); },
          placeholder: 'Необязательно'
        })
      ),
      h(P.Textarea, {
        id: 'comparable-reason-new',
        label: 'Обоснование выбора',
        rows: 2,
        value: form.values.selection_reason,
        onChange: function (event) { form.setField('selection_reason', event.target.value); },
        error: form.errors.selection_reason,
        maxLength: 2000
      })
    );
  }

  window.ProjectComparables = ProjectComparables;
})();
