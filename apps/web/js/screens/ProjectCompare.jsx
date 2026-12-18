/* =====================================================================
   ProjectCompare — comparison of the subject asset with approved
   (and user-selected / «added from card») comparables.

   Read-only page: GET comparables, assets, calculations; POST readiness
   (read-only check). Mutations (approve / exclude) go through the same
   bulk endpoint as ProjectComparables with expected_revision.

   Requires window.CompareUtils (js/screens/compare-utils.js) loaded first.
   window.ObjectCard is optional: when absent a snapshot fallback modal is
   shown. localStorage key ocenka.compare.ids.<projectId> is shared with
   ObjectCard and ProjectComparables («Добавить к сравнению»).
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var AppStore = window.AppStore;
  var L = window.Layout;
  var CU = window.CompareUtils;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var SORT_OPTIONS = [
    { value: 'rank', label: 'По ранжированию (№)' },
    { value: 'score', label: 'По сходству (score)' },
    { value: 'price_per_m2', label: 'По цене за м²' },
    { value: 'area', label: 'По площади' }
  ];

  /* ------------------------------------------------------------------ */
  /* Small helpers                                                      */
  /* ------------------------------------------------------------------ */

  function readRouteQuery(route) {
    if (route && route.query && typeof route.query === 'object') return route.query;
    try {
      var raw = String(window.location.hash || '').replace(/^#/, '');
      var qi = raw.indexOf('?');
      var out = {};
      if (qi !== -1 && typeof URLSearchParams !== 'undefined') {
        new URLSearchParams(raw.slice(qi + 1)).forEach(function (value, key) { out[key] = value; });
      }
      return out;
    } catch (error) {
      return {};
    }
  }

  function matchesRefs(item, refs) {
    if (!refs || !refs.length) return false;
    var itemRefs = CU.comparableRefs(item);
    for (var i = 0; i < refs.length; i += 1) {
      if (itemRefs.indexOf(refs[i]) !== -1) return true;
    }
    return false;
  }

  function pageHead(title, subtitle, actions) {
    if (L && typeof L.PageHead === 'function') {
      return h(L.PageHead, { title: title, subtitle: subtitle, actions: actions });
    }
    return h(
      'div',
      { className: 'ock-page-head wc-compare__pagehead' },
      h(
        'div',
        { className: 'ock-page-head__main' },
        h('h1', { className: 'ock-page-head__title' }, title),
        subtitle ? h('p', { className: 'ock-page-head__subtitle' }, subtitle) : null
      ),
      actions ? h('div', { className: 'ock-page-head__actions' }, actions) : null
    );
  }

  function cellClass(cell) {
    var cls = 'wc-cell';
    if (!cell) return cls + ' wc-cell--na';
    if (cell.state === 'missing' || cell.missing) cls += ' wc-cell--missing';
    else if (cell.state === 'diff') cls += ' wc-cell--diff';
    else if (cell.state === 'match') cls += ' wc-cell--match';
    else if (cell.state === 'calc' || cell.calc) cls += ' wc-cell--calc';
    else if (cell.state === 'na') cls += ' wc-cell--na';
    if (cell.badge) cls += ' wc-cell--status';
    return cls;
  }

  function renderCell(cell) {
    if (!cell) return null;
    var out = [];
    if (cell.badge) {
      out.push(h(P.Badge, { key: 'badge', tone: cell.badge.tone || 'neutral', pill: true, dot: true }, cell.badge.label));
    } else {
      out.push(h('span', { key: 'main', className: 'wc-cell__main' }, cell.main));
    }
    if (cell.diff) out.push(h('span', { key: 'diff', className: 'wc-cell__diff' }, cell.diff));
    if (cell.note) out.push(h('span', { key: 'note', className: 'wc-cell__note' }, cell.note));
    return out;
  }

  /* ------------------------------------------------------------------ */
  /* Optional ObjectCard — fallback modal with the frozen snapshot      */
  /* ------------------------------------------------------------------ */

  function snapshotRows(item) {
    var snapshot = CU.readSnapshot(item);
    var rows = [
      { label: 'Адрес', value: CU.readAddress(item) },
      { label: 'Тип объекта', value: CU.kindLabel(CU.readPropertyType(snapshot)) },
      { label: 'Цена', value: CU.readPrice(snapshot) == null ? '' : U.fmtMoney(CU.readPrice(snapshot), CU.readCurrency(snapshot)) },
      { label: 'Валюта', value: CU.readCurrency(snapshot) },
      { label: 'Площадь', value: CU.readArea(snapshot) == null ? '' : U.fmtNumber(CU.readArea(snapshot), 2) + ' м²' },
      { label: 'Цена за м²', value: (function () { var info = CU.pricePerM2Info(snapshot); return info ? U.fmtMoney(info.value, CU.readCurrency(snapshot)) + ' / м²' + (info.computed ? ' (расчётно)' : '') : ''; })() },
      { label: 'Комнаты', value: CU.readRooms(snapshot) == null ? '' : CU.roomsText(CU.readRooms(snapshot)) },
      { label: 'Этаж', value: CU.readFloor(snapshot) == null ? '' : String(CU.readFloor(snapshot)) + ' эт.' },
      { label: 'Этажность', value: CU.readFloorsTotal(snapshot) == null ? '' : String(CU.readFloorsTotal(snapshot)) + ' эт.' },
      { label: 'Год постройки', value: CU.readYearBuilt(snapshot) == null ? '' : String(CU.readYearBuilt(snapshot)) + ' г.' },
      { label: 'Стены', value: CU.readWalls(snapshot) },
      { label: 'Состояние', value: CU.readCondition(snapshot) },
      { label: 'Тип сделки', value: snapshot.deal_type == null ? '' : String(snapshot.deal_type) },
      { label: 'Источник', value: CU.readSource(item) },
      { label: 'Дата наблюдения', value: CU.readObservedAt(item) ? U.fmtDateTime(CU.readObservedAt(item)) : '' },
      { label: 'Listing ID', value: CU.readListingId(item) },
      { label: 'Observation ID', value: CU.readObservationId(item) }
    ];
    return rows.filter(function (row) { return row.value != null && row.value !== ''; });
  }

  function CompareSnapshotModal(props) {
    var item = props.item;
    if (!item) return null;
    var url = CU.readSourceUrl(item);
    var meta = CU.statusMeta(item.status);
    var snapshot = CU.readSnapshot(item);
    var rows = snapshotRows(item);
    return h(
      P.Modal,
      {
        open: true,
        title: 'Карточка объекта — данные снимка',
        subtitle: 'Полная карточка объекта недоступна. Ниже — зафиксированный снимок аналога; после утверждения он не меняется.',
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
          { className: 'wc-fallback__head' },
          h(P.Badge, { tone: meta.tone, pill: true, dot: true }, meta.label),
          h('span', { className: 'wc-fallback__score' }, 'Сходство ' + CU.fmtScore100(item.score) + ' / 100'),
          h('span', { className: 'small muted mono' }, U.shortId(item.id, 8))
        ),
        h('p', { className: 'wc-fallback__address' }, CU.readAddress(item) || 'Адрес не указан'),
        rows.length
          ? h(
              'dl',
              { className: 'wc-fallback__dl' },
              rows.map(function (row) {
                return h(React.Fragment, { key: row.label }, h('dt', null, row.label), h('dd', null, row.value));
              })
            )
          : h('p', { className: 'muted small' }, 'Снимок не содержит данных.'),
        !url
          ? h('p', { className: 'small muted', style: { margin: 0 } }, 'Ссылка на источник в снимке не указана.')
          : null,
        h(
          'details',
          { className: 'wc-fallback__raw' },
          h('summary', { className: 'small muted' }, 'Все поля снимка (JSON)'),
          h('pre', { className: 'wc-json' }, JSON.stringify(snapshot, null, 2))
        ),
        h(
          'p',
          { className: 'small muted', style: { margin: 0 } },
          'Это данные из снимка, а не полная карточка из Market. Снимок утверждённого аналога неизменяем.'
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Approve / exclude single comparable from the table                 */
  /* ------------------------------------------------------------------ */

  function CompareActionModal(props) {
    var ask = props.ask;
    if (!ask) return null;
    var item = ask.item;
    var approve = ask.kind === 'approve';
    var meta = CU.statusMeta(item.status);
    var address = CU.readAddress(item) || 'Адрес не указан';
    return h(
      P.Modal,
      {
        open: true,
        title: approve ? 'Утвердить аналог' : 'Исключить аналог из выборки',
        subtitle: approve
          ? 'Утверждение фиксирует снимок; аналог начнёт участвовать в расчёте.'
          : 'Исключённый аналог не участвует в расчёте и не считается нерассмотренным; его можно восстановить в подборе.',
        size: 'md',
        busy: props.busy,
        onClose: props.busy ? undefined : props.onClose,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: props.busy }, 'Отмена'),
          h(
            P.Button,
            {
              key: 'confirm',
              variant: approve ? 'primary' : 'danger',
              onClick: props.onConfirm,
              loading: props.busy,
              'data-wc': 'action-confirm'
            },
            approve ? 'Утвердить' : 'Исключить'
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
          'div',
          { className: 'wc-action-summary' },
          h('div', { className: 'wc-action-summary__title' }, address),
          h(
            'div',
            { className: 'row' },
            h(P.Badge, { tone: meta.tone, pill: true, dot: true }, meta.label),
            h('span', { className: 'small muted' }, 'Ранг ' + (item.rank == null ? '—' : item.rank) + ' · сходство ' + CU.fmtScore100(item.score) + ' / 100'),
            CU.readPrice(CU.readSnapshot(item)) != null
              ? h('span', { className: 'small muted' }, U.fmtMoney(CU.readPrice(CU.readSnapshot(item)), CU.readCurrency(CU.readSnapshot(item))))
              : null
          )
        ),
        h(
          P.Banner,
          { tone: approve ? 'info' : 'warning' },
          approve
            ? 'Снимок аналога фиксируется и далее не изменяется. Утверждённый аналог участвует в расчёте после завершения подбора.'
            : 'Аналог получит статус «исключён» и не будет учитываться в расчёте. Снимок и история сохранятся — аналог можно восстановить массовым действием в подборе.'
        ),
        h(P.Textarea, {
          id: 'wc-compare-action-reason',
          label: approve ? 'Обоснование выбора (необязательно)' : 'Причина исключения (необязательно)',
          rows: 3,
          value: props.reason,
          maxLength: 2000,
          placeholder: approve ? 'Почему этот аналог выбран для сравнения' : 'Например, аналог не сопоставим по характеристикам',
          onChange: function (event) { props.onReasonChange(event.target.value); },
          hint: 'До 2000 символов. Если поле пустое, ранее сохранённое обоснование не изменяется.'
        })
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Explanation blocks                                                 */
  /* ------------------------------------------------------------------ */

  function ExplanationDetail(props) {
    var item = props.item;
    var ex = CU.explanationOf(item);
    var score = ex.score != null ? ex.score : CU.scorePercent(item.score);
    if (!ex.present) {
      return h('p', { className: 'small muted wc-why__empty' }, 'Объяснение не передано сервером: критерии оценки близости для этого аналога недоступны.');
    }
    if (!ex.structured) {
      return h(
        'div',
        { className: 'wc-why__body' },
        h(
          'div',
          { className: 'wc-why__table-wrap' },
          h(
            'table',
            { className: 'wc-why-table' },
            h('caption', { className: 'visually-hidden' }, 'Объяснение оценки близости (упрощённый формат)'),
            h(
              'thead',
              null,
              h('tr', null, h('th', { scope: 'col' }, 'Показатель'), h('th', { scope: 'col' }, 'Значение'))
            ),
            h(
              'tbody',
              null,
              ex.legacy.map(function (entry) {
                return h('tr', { key: entry.key }, h('th', { scope: 'row' }, entry.label), h('td', null, entry.value));
              })
            )
          )
        ),
        h('p', { className: 'wc-why__warn' }, 'Высокая оценка близости не доказывает пригодность аналога для расчёта — проверьте характеристики, источник и дату наблюдения.')
      );
    }
    return h(
      'div',
      { className: 'wc-why__body' },
      h(
        'p',
        { className: 'wc-why__meta small muted' },
        'Алгоритм: ' + (ex.algorithm || 'не указан') +
          ' · score: ' + (score == null ? '—' : U.fmtNumber(score, 1) + ' из 100') +
          ' · сумма весов доступных критериев: ' + U.fmtNumber(ex.weightSum, 2)
      ),
      ex.components.length
        ? h(
            'div',
            { className: 'wc-why__table-wrap' },
            h(
              'table',
              { className: 'wc-why-table' },
              h('caption', { className: 'visually-hidden' }, 'Почему аналог предложен: критерий, вес, вклад и детали'),
              h(
                'thead',
                null,
                h(
                  'tr',
                  null,
                  h('th', { scope: 'col' }, 'Критерий'),
                  h('th', { scope: 'col' }, 'Вес критерия'),
                  h('th', { scope: 'col' }, 'Вклад в сходство'),
                  h('th', { scope: 'col' }, 'Значение'),
                  h('th', { scope: 'col' }, 'Детали')
                )
              ),
              h(
                'tbody',
                null,
                ex.components.map(function (c) {
                  return h(
                    'tr',
                    { key: c.name },
                    h('th', { scope: 'row' }, c.label),
                    h(
                      'td',
                      { className: 'mono' },
                      U.fmtNumber(c.weight, 2),
                      c.weightPct != null ? h('span', { className: 'wc-why__sub' }, U.fmtPercent(c.weightPct, 1) + ' от Σ') : null
                    ),
                    h(
                      'td',
                      { className: 'mono' },
                      c.points == null ? '—' : U.fmtNumber(c.points, 1) + ' из 100',
                      c.contribution != null ? h('span', { className: 'wc-why__sub' }, 'вклад: ' + U.fmtNumber(c.contribution, 4)) : null
                    ),
                    h('td', { className: 'mono' }, c.valueText),
                    h('td', { title: c.detail || undefined }, c.detailText || '—')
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
                  h('td', { className: 'mono' }, U.fmtNumber(ex.weightSum, 2)),
                  h('td', { className: 'mono strong' }, ex.scoreFromComponents == null ? '—' : U.fmtNumber(ex.scoreFromComponents, 1) + ' из 100'),
                  h('td', { className: 'mono' }, score == null ? '—' : 'score ' + U.fmtNumber(score, 2)),
                  h('td', null, 'Σ вкладов / Σ весов × 100')
                )
              )
            )
          )
        : h('p', { className: 'small muted' }, 'Сервер не передал компоненты оценки близости.'),
      ex.missing.length
        ? h(
            'p',
            { className: 'wc-why__missing' },
            'Не участвовали в оценке (нет данных): ' +
              ex.missing.map(function (m) { return m.label + (m.weight != null ? ' (вес ' + U.fmtNumber(m.weight, 2) + ')' : ''); }).join(', ') + '.'
          )
        : null,
      h(
        'p',
        { className: 'small muted wc-why__formula' },
        'Вес в таблице — исходный вес критерия из score_explanation; доля и вклад пересчитаны относительно суммы весов только доступных критериев (Σ = ' +
          U.fmtNumber(ex.weightSum, 2) + '). Сумма вкладов равна итоговому score (' +
          (ex.scoreFromComponents == null ? '—' : U.fmtNumber(ex.scoreFromComponents, 1) + ' из 100') + ').'
      ),
      h(
        'p',
        { className: 'wc-why__warn' },
        'Высокая оценка близости отражает формальное сходство доступных характеристик и не доказывает пригодность аналога для расчёта. Проверьте карточку, источник, дату наблюдения и корректировки.'
      )
    );
  }

  function WhySection(props) {
    var items = props.items || [];
    return h(
      P.Card,
      {
        title: 'Почему предложен',
        actions: h(P.Badge, { tone: 'neutral' }, String(items.length))
      },
      h(
        P.Banner,
        { tone: 'warning', title: 'Сходство — не пригодность' },
        'Высокая степень сходства означает лишь формальную близость характеристик и не доказывает пригодность аналога для расчёта. Оценка не заменяет проверку карточки объекта, источника и даты наблюдения.'
      ),
      h(
        'div',
        { className: 'wc-why-list' },
        items.map(function (item) {
          var meta = CU.statusMeta(item.status);
          return h(
            'details',
            { key: item.id, className: 'wc-why', 'data-wc': 'why-details', 'data-comparable-id': item.id },
            h(
              'summary',
              { className: 'wc-why__summary' },
              h('span', { className: 'wc-why__num mono' }, '№ ' + (item.rank == null ? '—' : item.rank)),
              h('span', { className: 'wc-why__addr' }, CU.readAddress(item) || 'Адрес не указан'),
              h(P.Badge, { tone: meta.tone, pill: true, dot: true }, meta.label),
              h('span', { className: 'wc-why__score' }, 'Сходство ' + CU.fmtScore100(item.score) + ' / 100'),
              h(P.Icon, { name: 'chevron-down', size: 16, className: 'wc-why__chevron' })
            ),
            h('div', { className: 'wc-why__content' }, h(ExplanationDetail, { item: item }))
          );
        })
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Main screen                                                        */
  /* ------------------------------------------------------------------ */

  function ProjectCompare(props) {
    if (!CU) {
      return h(
        'div',
        { className: 'stack wc-compare' },
        pageHead('Сравнение аналогов', 'Экран сравнения недоступен: не загружен модуль compare-utils.js.'),
        h(
          P.Card,
          { title: 'Модуль compare-utils.js не подключён' },
          h(
            'p',
            { className: 'small', style: { margin: 0 } },
            'Перед js/screens/ProjectCompare.jsx подключите js/screens/compare-utils.js (window.CompareUtils). Без него экран сравнения не может разобрать снимки, score_explanation и корректировки.'
          )
        )
      );
    }

    var project = props.project || {};
    var projectId = props.projectId || project.id || '';
    var navigate = typeof props.navigate === 'function' ? props.navigate : null;
    var canApprove = AppStore.can('comparable.approve');

    var [sort, setSort] = React.useState('rank');
    var [includeSelected, setIncludeSelected] = React.useState(true);
    var [chosenMap, setChosenMap] = React.useState({});
    var [pinned, setPinned] = React.useState(function () {
      try { return CU.readCompareIds(projectId); } catch (error) { return []; }
    });
    var [knownRevision, setKnownRevision] = React.useState(Number(project.revision) || 0);
    var [actionAsk, setActionAsk] = React.useState(null);
    var [actionReason, setActionReason] = React.useState('');
    var [actionBusy, setActionBusy] = React.useState(false);
    var [actionError, setActionError] = React.useState(null);
    var [actionNotice, setActionNotice] = React.useState(null);
    var [pageError, setPageError] = React.useState(null);
    var [fallbackItem, setFallbackItem] = React.useState(null);

    var initRef = React.useRef(false);
    var knownPoolRef = React.useRef([]);

    var comparablesState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/comparables', { signal: signal }); },
      [projectId]
    );
    var assetsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/assets', { signal: signal }); },
      [projectId]
    );
    var calculationsState = Forms.useAsync(
      function (signal) {
        return API.get('/projects/' + projectId + '/calculations', { signal: signal }).catch(function (error) {
          if (API.isAbort(error)) throw error;
          return { items: [] };
        });
      },
      [projectId]
    );
    var readinessReq = CU.methodRequestFromProject(project);
    var readinessState = Forms.useAsync(
      function (signal) {
        return API.post('/projects/' + projectId + '/readiness', readinessReq, { signal: signal }).catch(function (error) {
          if (API.isAbort(error)) throw error;
          return null;
        });
      },
      [projectId, project.revision, project.selected_method_code || '', project.selected_method_version || 0, JSON.stringify(project.method_parameters || {})]
    );

    var items = (comparablesState.data && comparablesState.data.items) || [];
    var assets = (assetsState.data && assetsState.data.items) || [];
    var asset = assets.length ? assets[0] : null;
    var subject = CU.subjectOf(asset || {});
    var calculations = (calculationsState.data && calculationsState.data.items) || [];
    var calcState = CU.calculationStaleness(calculations, project);
    var readinessData = readinessState.data && typeof readinessState.data === 'object' ? readinessState.data : null;
    var rcounts = CU.readinessComparables(readinessData);
    var readinessReady = !!(readinessData && readinessData.ready === true);
    var readinessSummary = readinessData && typeof readinessData.summary === 'string' ? readinessData.summary : '';

    var expectedRevision = Math.max(Number(project.revision) || 0, Number(knownRevision) || 0);

    var routeQuery = readRouteQuery(props.route);
    var queryIds = String(routeQuery.cmp_ids || '').split(',').map(function (value) { return value.trim(); }).filter(Boolean);
    var queryKey = queryIds.join('|');
    var pinnedKey = pinned.join('|');
    var itemsKey = items.map(function (item) { return item.id + ':' + item.status; }).join('|');

    var approvedItems = items.filter(function (item) { return item.status === 'approved'; });
    var selectedItems = items.filter(function (item) { return item.status === 'selected'; });

    var pinnedMatch = {};
    var queryMatch = {};
    items.forEach(function (item) {
      if (matchesRefs(item, pinned)) pinnedMatch[item.id] = true;
      if (matchesRefs(item, queryIds)) queryMatch[item.id] = true;
    });
    var pinnedItems = items.filter(function (item) { return !!pinnedMatch[item.id]; });
    var pinnedMatchedRefs = [];
    pinnedItems.forEach(function (item) {
      CU.comparableRefs(item).forEach(function (ref) {
        if (pinned.indexOf(ref) !== -1 && pinnedMatchedRefs.indexOf(ref) === -1) pinnedMatchedRefs.push(ref);
      });
    });

    var pool = items.filter(function (item) {
      if (item.status === 'approved') return true;
      if (item.status === 'selected' && includeSelected) return true;
      return !!(pinnedMatch[item.id] || queryMatch[item.id]);
    });
    var poolIds = pool.map(function (item) { return item.id; });
    var poolKey = pool.map(function (item) { return item.id + ':' + item.status; }).join('|');

    function sortValue(item, key) {
      if (key === 'score') {
        var score = CU.scorePercent(item.score);
        return score == null ? null : score;
      }
      if (key === 'price_per_m2') {
        var info = CU.pricePerM2Info(CU.readSnapshot(item));
        return info ? info.value : null;
      }
      if (key === 'area') return CU.readArea(CU.readSnapshot(item));
      return item.rank == null ? null : Number(item.rank);
    }

    var poolSorted = pool.slice().sort(function (a, b) {
      var av = sortValue(a, sort);
      var bv = sortValue(b, sort);
      if (sort === 'score') {
        if (av == null && bv != null) return 1;
        if (av != null && bv == null) return -1;
        if (av != null && bv != null && av !== bv) return bv - av;
      } else {
        if (av == null && bv != null) return 1;
        if (av != null && bv == null) return -1;
        if (av != null && bv != null && av !== bv) return av - bv;
      }
      var ra = a.rank == null ? 1000000 : Number(a.rank);
      var rb = b.rank == null ? 1000000 : Number(b.rank);
      if (ra !== rb) return ra - rb;
      return String(a.id || '').localeCompare(String(b.id || ''));
    });

    var visible = poolSorted.filter(function (item) { return !!chosenMap[item.id]; });
    var tableRows = visible.length ? CU.buildComparisonRows(subject, visible) : [];

    /* ---------------- hooks: revision / project reset / chosen ---------------- */

    React.useEffect(function () {
      var pr = Number(project.revision) || 0;
      if (pr > 0) setKnownRevision(function (prev) { return pr > prev ? pr : prev; });
    }, [project.revision]);

    React.useEffect(function () {
      initRef.current = false;
      knownPoolRef.current = [];
      setChosenMap({});
      setPinned(CU.readCompareIds(projectId));
      setActionAsk(null);
      setActionError(null);
      setActionNotice(null);
      setPageError(null);
      setFallbackItem(null);
      setKnownRevision(Number(project.revision) || 0);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [projectId]);

    React.useEffect(function () {
      if (!items.length) return;
      var ids = pool.map(function (item) { return item.id; });
      setChosenMap(function (prev) {
        var next = {};
        if (!initRef.current) {
          initRef.current = true;
          var initial = [];
          if (queryIds.length) {
            pool.forEach(function (item) { if (queryMatch[item.id]) initial.push(item.id); });
            pool.forEach(function (item) { if (pinnedMatch[item.id] && initial.indexOf(item.id) === -1) initial.push(item.id); });
            if (!initial.length) initial = ids.slice();
          } else {
            initial = ids.slice();
          }
          initial.forEach(function (id) { next[id] = true; });
          return next;
        }
        Object.keys(prev).forEach(function (id) {
          if (prev[id] && ids.indexOf(id) !== -1) next[id] = true;
        });
        /* Новые «добавленные из карточки» / пришедшие по cmp_ids — в сравнение. */
        pool.forEach(function (item) {
          if ((pinnedMatch[item.id] || queryMatch[item.id]) && knownPoolRef.current.indexOf(item.id) === -1) next[item.id] = true;
        });
        /* Новые утверждённые (например, после утверждения в этом же экране или в подборе) — по умолчанию в сравнение. */
        pool.forEach(function (item) {
          if (item.status === 'approved' && knownPoolRef.current.indexOf(item.id) === -1) next[item.id] = true;
        });
        return next;
      });
      knownPoolRef.current = ids;
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [itemsKey, poolKey, pinnedKey, queryKey, includeSelected]);

    /* ---------------- early states ---------------- */

    var loadingInitial = (comparablesState.loading && !comparablesState.data) || (assetsState.loading && !assetsState.data);
    if (loadingInitial) {
      return h(
        'div',
        { className: 'stack wc-compare' },
        pageHead('Сравнение аналогов', 'Загружаем объект оценки и утверждённые аналоги…'),
        h(P.Card, null, h(P.SkeletonRows, { count: 7 }), h('div', { style: { marginTop: 16 } }, h(P.SkeletonRows, { count: 4 })))
      );
    }

    if (comparablesState.error && !items.length) {
      return h(
        'div',
        { className: 'stack wc-compare' },
        pageHead('Сравнение аналогов', 'Объект оценки и утверждённые аналоги'),
        h(P.ProblemBanner, {
          error: comparablesState.error,
          title: 'Не удалось загрузить аналоги для сравнения',
          onRetry: function () { comparablesState.reload(); assetsState.reload(); },
          onReload: reloadAll
        }),
        h(P.Button, { variant: 'secondary', iconLeft: h(P.Icon, { name: 'arrow-left', size: 16 }), onClick: function () { goComparables(); } }, 'К подбору аналогов')
      );
    }

    /* ---------------- handlers ---------------- */

    function reloadAll() {
      comparablesState.reload();
      assetsState.reload();
      calculationsState.reload();
      readinessState.reload();
      try { setPinned(CU.readCompareIds(projectId)); } catch (error) { /* noop */ }
      if (typeof props.onProjectChange === 'function') props.onProjectChange();
    }

    function goTab(tab) {
      if (navigate) {
        navigate('/projects/' + projectId + '/' + tab);
        return;
      }
      if (typeof props.onTabChange === 'function') {
        props.onTabChange(tab);
        return;
      }
      window.location.hash = '#/projects/' + projectId + '/' + tab;
    }

    function goComparables() { goTab('comparables'); }
    function goCalculation() { goTab('calculation'); }

    function toggleChosen(id) {
      setChosenMap(function (prev) {
        var next = Object.assign({}, prev);
        if (next[id]) delete next[id];
        else next[id] = true;
        return next;
      });
    }

    function selectAllChosen() {
      var next = {};
      poolIds.forEach(function (id) { next[id] = true; });
      setChosenMap(next);
    }

    function clearChosen() {
      setChosenMap({});
    }

    function toggleIncludeSelected(checked) {
      setIncludeSelected(checked);
      setChosenMap(function (prev) {
        var next = Object.assign({}, prev);
        selectedItems.forEach(function (item) {
          if (checked) next[item.id] = true;
          else if (!pinnedMatch[item.id] && !queryMatch[item.id]) delete next[item.id];
        });
        return next;
      });
    }

    function clearPinned() {
      CU.clearCompareIds(projectId);
      setPinned([]);
      setChosenMap(function (prev) {
        var next = {};
        items.forEach(function (item) {
          if (!prev[item.id]) return;
          if (item.status === 'approved') next[item.id] = true;
          else if (item.status === 'selected' && includeSelected) next[item.id] = true;
          else if (queryMatch[item.id]) next[item.id] = true;
        });
        return next;
      });
    }

    function openObjectCard(item) {
      var listingId = CU.readListingId(item);
      var observationId = CU.readObservationId(item);
      if (window.ObjectCard && typeof window.ObjectCard.open === 'function' && (listingId || observationId)) {
        try {
          window.ObjectCard.open({
            projectId: projectId,
            listingId: listingId || null,
            observationId: observationId || null,
            onChanged: reloadAll,
            onClosed: reloadAll
          });
          return;
        } catch (error) {
          /* fall through to the snapshot panel */
        }
      }
      setFallbackItem(item);
    }

    function openAction(kind, item) {
      setActionAsk({ kind: kind, item: item });
      setActionReason('');
      setActionError(null);
      setActionNotice(null);
      setPageError(null);
    }

    function closeAction() {
      if (actionBusy) return;
      setActionAsk(null);
      setActionError(null);
    }

    function buildActionError(error) {
      if (error.code === 'revision_conflict') {
        return {
          error: error,
          conflict: true,
          title: 'Конфликт версий — данные перечитаны',
          description: API.errorText(error) + ' Ревизия, аналоги и готовность перечитаны с сервера. Проверьте таблицу и повторите действие.'
        };
      }
      if (error.code === 'comparable_not_found') {
        return {
          error: error,
          conflict: false,
          title: 'Список аналогов изменился',
          description: API.errorText(error) + ' Список перечитан — выберите аналог заново.'
        };
      }
      return { error: error, conflict: error.status === 409, title: 'Не удалось выполнить действие', description: API.errorText(error) };
    }

    async function submitAction() {
      if (!actionAsk || actionBusy) return;
      var ask = actionAsk;
      var approve = ask.kind === 'approve';
      setActionBusy(true);
      setActionError(null);
      setPageError(null);
      try {
        var payload = { action: ask.kind, ids: [ask.item.id], expected_revision: expectedRevision };
        var reason = actionReason.trim();
        if (reason) payload.reason = reason;
        var result = await API.post('/projects/' + projectId + '/comparables/bulk', payload);
        setActionAsk(null);
        setActionReason('');
        setActionNotice({
          kind: ask.kind,
          item: ask.item,
          updated: result && result.updated != null ? result.updated : 0,
          skipped: result && result.skipped != null ? result.skipped : 0,
          revision: result && result.revision != null ? result.revision : null
        });
        if (result && result.revision) {
          setKnownRevision(function (prev) { return Math.max(prev, Number(result.revision) || 0); });
        }
        var updated = result && result.updated != null ? result.updated : 0;
        if (updated > 0) {
          window.Toast.push(approve ? 'Аналог утверждён, снимок зафиксирован.' : 'Аналог исключён из выборки.', { tone: 'success' });
        } else {
          window.Toast.push(approve ? 'Аналог уже утверждён.' : 'Аналог уже исключён из выборки.', { tone: 'default' });
        }
        reloadAll();
      } catch (error) {
        if (API.isAbort(error)) return;
        if (error.code === 'comparable_not_found') {
          setActionAsk(null);
          setPageError(buildActionError(error));
          reloadAll();
        } else {
          setActionError(buildActionError(error));
          if (error.status === 409) reloadAll();
        }
      } finally {
        setActionBusy(false);
      }
    }

    /* ---------------- page head ---------------- */

    var headActions = [
      h(
        P.Button,
        {
          key: 'back', variant: 'secondary', size: 'sm',
          iconLeft: h(P.Icon, { name: 'arrow-left', size: 15 }),
          onClick: goComparables,
          'data-wc': 'back-to-comparables'
        },
        'К подбору аналогов'
      ),
      h(
        P.Button,
        {
          key: 'reload', variant: 'ghost', size: 'sm',
          iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }),
          onClick: reloadAll,
          loading: comparablesState.refreshing || assetsState.refreshing || readinessState.refreshing || calculationsState.refreshing,
          'data-wc': 'compare-reload'
        },
        'Обновить'
      ),
      readinessReady
        ? h(
            P.Button,
            {
              key: 'calc', variant: 'primary', size: 'sm',
              iconLeft: h(P.Icon, { name: 'calculator', size: 15 }),
              onClick: goCalculation,
              'data-wc': 'compare-go-calculation'
            },
            'К расчёту'
          )
        : null
    ];

    /* ---------------- overview card ---------------- */

    var subjectFacts = [];
    if (subject.kindLabel) subjectFacts.push({ label: 'Тип объекта', value: subject.kindLabel });
    if (subject.areaM2 != null) subjectFacts.push({ label: 'Площадь', value: U.fmtNumber(subject.areaM2, 2) + ' м²' });
    if (subject.rooms != null) subjectFacts.push({ label: 'Комнаты', value: CU.roomsText(subject.rooms) });
    if (subject.floor != null) subjectFacts.push({ label: 'Этаж', value: String(subject.floor) });
    if (subject.floorsTotal != null) subjectFacts.push({ label: 'Этажность', value: String(subject.floorsTotal) });
    if (subject.yearBuilt != null) subjectFacts.push({ label: 'Год постройки', value: String(subject.yearBuilt) + ' г.' });
    if (subject.walls) subjectFacts.push({ label: 'Стены', value: subject.walls });
    if (subject.condition) subjectFacts.push({ label: 'Состояние', value: subject.condition });
    if (subject.cadastralNo) subjectFacts.push({ label: 'Кадастровый номер', value: subject.cadastralNo });

    var subjectMissing = [];
    if (subject.rooms == null) subjectMissing.push('комнаты');
    if (subject.floor == null) subjectMissing.push('этаж');
    if (subject.floorsTotal == null) subjectMissing.push('этажность');
    if (subject.yearBuilt == null) subjectMissing.push('год постройки');
    if (!subject.walls) subjectMissing.push('стены');
    if (!subject.condition) subjectMissing.push('состояние');
    var subjectHasCoords = subject.lat != null && subject.lon != null;

    var overviewCard = h(
      P.Card,
      {
        title: 'Объект оценки и состав сравнения',
        actions: h(P.Badge, { tone: 'brand', pill: true, dot: true }, 'Сравнение')
      },
      h(
        'div',
        { className: 'wc-overview' },
        h(
          'div',
          { className: 'wc-overview__subject', 'data-wc': 'subject-summary' },
          h('p', { className: 'wc-overview__eyebrow' }, 'Объект оценки'),
          h('h2', { className: 'wc-overview__address' }, subject.address || 'Адрес не указан'),
          subjectFacts.length
            ? h(
                'dl',
                { className: 'wc-overview__facts' },
                subjectFacts.map(function (fact) {
                  return h(
                    'div',
                    { key: fact.label, className: 'wc-overview__fact' },
                    h('dt', null, fact.label),
                    h('dd', null, fact.value)
                  );
                })
              )
            : h('p', { className: 'small muted' }, 'В карточке объекта не заполнены характеристики.'),
          subjectMissing.length
            ? h('p', { className: 'small muted wc-overview__missing' }, 'В карточке объекта нет данных: ' + subjectMissing.join(', ') + '. В таблице они показаны как «нет данных».')
            : null,
          !subjectHasCoords
            ? h('p', { className: 'small muted wc-overview__missing' }, 'Координаты объекта оценки не заданы — расстояние по координатам не рассчитывается (может быть доступно только из оценки близости).')
            : null
        ),
        h(
          'div',
          { className: 'wc-overview__side' },
          h(
            'div',
            { className: 'wc-statgrid' },
            h('div', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Утверждено'), h('strong', { className: 'wc-stat__value' }, String(approvedItems.length))),
            h('div', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Выбрано пользователем'), h('strong', { className: 'wc-stat__value' }, String(selectedItems.length))),
            h('div', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'В сравнении'), h('strong', { className: 'wc-stat__value' }, visible.length + ' из ' + pool.length)),
            rcounts
              ? h('div', { className: 'wc-stat' }, h('span', { className: 'wc-stat__label' }, 'Требуется по методике'), h('strong', { className: 'wc-stat__value' }, rcounts.required ? '≥ ' + rcounts.min : 'не требуется'))
              : null
          ),
          h(
            'div',
            { className: 'wc-overview__controls' },
            h(P.Checkbox, {
              label: 'Включать выбранные (selected) — ' + selectedItems.length,
              checked: includeSelected,
              onChange: function (event) { toggleIncludeSelected(!!event.target.checked); },
              'data-wc': 'include-selected'
            }),
            pinnedItems.length
              ? h(
                  P.Button,
                  {
                    variant: 'ghost', size: 'sm',
                    iconLeft: h(P.Icon, { name: 'x', size: 14 }),
                    onClick: clearPinned,
                    'data-wc': 'clear-pinned'
                  },
                  'Очистить добавленные из карточек (' + pinnedItems.length + ')'
                )
              : null
          ),
          pinnedItems.length
            ? h(
                'p',
                { className: 'small muted wc-overview__pinned' },
                'Добавлены из карточек: ' + pinnedItems.map(function (item) { return CU.readAddress(item) || U.shortId(item.id, 8); }).join('; ') + '.'
              )
            : null,
          readinessSummary
            ? h(
                'p',
                { className: 'small wc-overview__readiness ' + (readinessReady ? 'wc-overview__readiness--ok' : 'wc-overview__readiness--wait') },
                readinessSummary
              )
            : null
        )
      ),
      rcounts && rcounts.required && approvedItems.length < rcounts.min
        ? h(
            P.Banner,
            { tone: 'warning', title: 'Утверждённых аналогов недостаточно' },
            'Утверждено ' + approvedItems.length + ', требуется ≥' + rcounts.min + ' по выбранной методике' +
              (readinessData && readinessData.method_title ? ' «' + readinessData.method_title + '»' : '') +
              '. Утвердите подходящие аналоги кнопкой «Утвердить» в строке действий или вернитесь к подбору.'
          )
        : null
    );

    /* ---------------- calculation staleness ---------------- */

    var calcBanner = null;
    if (calcState.known) {
      var latest = calcState.latest;
      var calcRev = latest.project_revision != null ? latest.project_revision : latest.revision;
      var calcStatus = U.CALC_STATUS[latest.status] || latest.status || '—';
      calcBanner = calcState.stale
        ? h(
            P.Banner,
            { tone: 'warning', title: 'Расчёт устарел' },
            'Последний расчёт выполнен для ревизии r' + (calcRev == null ? '?' : calcRev) + ', текущая ревизия проекта — r' + (project.revision == null ? '?' : project.revision) +
              '. После изменения состава или статусов аналогов расчёт нужно выполнить заново — иначе результат не отражает актуальные данные.'
          )
        : h(
            P.Banner,
            { tone: 'info', title: 'Расчёт актуален' },
            'Последний расчёт соответствует ревизии r' + (calcRev == null ? '?' : calcRev) + ' (статус: ' + calcStatus + ').'
          );
    }

    /* ---------------- chips / toolbar ---------------- */

    var chips = poolSorted.map(function (item) {
      var checked = !!chosenMap[item.id];
      var meta = CU.statusMeta(item.status);
      var address = CU.readAddress(item) || 'Адрес не указан';
      var shortAddress = address.length > 42 ? address.slice(0, 41) + '…' : address;
      return h(
        'label',
        {
          key: item.id,
          className: U.cx('wc-chip', checked ? 'wc-chip--on' : '', 'wc-chip--' + item.status),
          title: address + ' · ' + meta.label + ' · сходство ' + CU.fmtScore100(item.score) + ' / 100',
          'data-wc': 'compare-chip',
          'data-comparable-id': item.id
        },
        h('input', {
          type: 'checkbox',
          checked: checked,
          onChange: function () { toggleChosen(item.id); },
          'aria-label': 'Включить в сравнение: ' + address + ' (' + meta.label + ')',
          'data-wc': 'compare-chip-input'
        }),
        h('span', { className: 'wc-chip__rank mono' }, '№ ' + (item.rank == null ? '—' : item.rank)),
        h('span', { className: 'wc-chip__label' }, shortAddress),
        h('span', { className: U.cx('wc-chip__dot', 'wc-chip__dot--' + item.status), 'aria-hidden': 'true' }),
        h('span', { className: 'wc-chip__score mono' }, CU.fmtScore100(item.score))
      );
    });

    var toolbar = h(
      'div',
      { className: 'wc-toolbar' },
      h(
        'div',
        { className: 'wc-toolbar__head' },
        h(
          'div',
          { className: 'wc-toolbar__title' },
          h('span', { className: 'strong' }, 'Аналоги для сравнения'),
          h('span', { className: 'small muted' }, ' · отмечено ' + visible.length + ' из ' + poolSorted.length + ' · снимите галочку, чтобы убрать колонку')
        ),
        h(
          'div',
          { className: 'wc-toolbar__buttons' },
          h(P.Button, { variant: 'ghost', size: 'sm', onClick: selectAllChosen, disabled: !poolSorted.length || visible.length === poolSorted.length, 'data-wc': 'select-all-compare' }, 'Выбрать все'),
          h(P.Button, { variant: 'ghost', size: 'sm', onClick: clearChosen, disabled: !visible.length, 'data-wc': 'clear-compare' }, 'Сбросить выбор')
        )
      ),
      h('div', { className: 'wc-chips', role: 'group', 'aria-label': 'Выбор аналогов для сравнения' }, chips),
      h(
        'div',
        { className: 'wc-toolbar__controls' },
        h(
          'label',
          { className: 'wc-select-wrap', htmlFor: 'wc-compare-sort' },
          h('span', { className: 'wc-select-wrap__label' }, 'Сортировка колонок'),
          h(
            'select',
            {
              id: 'wc-compare-sort',
              className: 'wc-select',
              value: sort,
              onChange: function (event) { setSort(event.target.value); },
              'aria-label': 'Сортировка аналогов в таблице',
              'data-wc': 'compare-sort'
            },
            SORT_OPTIONS.map(function (option) { return h('option', { key: option.value, value: option.value }, option.label); })
          )
        ),
        h(
          'div',
          { className: 'wc-toolbar__hint small muted' },
          'Порядок колонок меняется сортировкой; в таблице всегда первым идёт объект оценки.'
        )
      )
    );

    /* ---------------- table ---------------- */

    var tableBlock = null;
    if (!pool.length) {
      var noPoolText = 'В подборе пока нет утверждённых или выбранных аналогов. Утвердите аналоги или выберите их, чтобы увидеть сравнение.';
      if (selectedItems.length && !includeSelected) {
        noPoolText = 'Выбранные пользователем аналоги сейчас не включены. Утвердите их или включите переключатель «Включать выбранные (selected)» в блоке выше.';
      }
      tableBlock = h(P.EmptyState, {
        icon: 'columns',
        title: 'Нет утверждённых или выбранных аналогов',
        text: noPoolText,
        action: h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'arrow-left', size: 16 }), onClick: goComparables, 'data-wc': 'empty-go-comparables' }, 'К подбору аналогов')
      });
    } else if (!visible.length) {
      tableBlock = h(P.EmptyState, {
        icon: 'columns',
        title: 'Аналоги для сравнения не выбраны',
        text: 'Отметьте один или несколько аналогов в списке выше, чтобы построить сравнительную таблицу.',
        action: h(P.Button, { variant: 'primary', onClick: selectAllChosen, 'data-wc': 'empty-select-all' }, 'Выбрать все аналоги')
      });
    } else {
      var subjectHead = h(
        'th',
        { scope: 'col', className: 'wc-compare__colhead wc-compare__colhead--subject' },
        h(
          'div',
          { className: 'wc-colhead' },
          h('span', { className: 'wc-colhead__eyebrow' }, 'Объект оценки'),
          h('span', { className: 'wc-colhead__title', title: subject.address || '' }, subject.address || 'Адрес не указан'),
          h(
            'span',
            { className: 'wc-colhead__meta' },
            [subject.kindLabel || 'тип не указан', subject.areaM2 != null ? U.fmtNumber(subject.areaM2, 2) + ' м²' : 'площадь не указана'].join(' · ')
          ),
          h('span', { className: 'wc-colhead__badges' }, h(P.Badge, { tone: 'brand', pill: true, dot: true }, 'База сравнения'))
        )
      );

      var compHeads = visible.map(function (item, index) {
        var meta = CU.statusMeta(item.status);
        var snapshot = CU.readSnapshot(item);
        var address = CU.readAddress(item) || 'Адрес не указан';
        var source = CU.readSource(item);
        var observed = CU.readObservedAt(item);
        var price = CU.readPrice(snapshot);
        var currency = CU.readCurrency(snapshot);
        var metaParts = [];
        if (source) metaParts.push(source);
        if (observed) metaParts.push(U.fmtDate(observed));
        if (price != null) metaParts.push(U.fmtMoney(price, currency));
        return h(
          'th',
          { scope: 'col', key: item.id, className: 'wc-compare__colhead wc-compare__colhead--comp', 'data-wc': 'comp-col', 'data-comparable-id': item.id },
          h(
            'div',
            { className: 'wc-colhead' },
            h('span', { className: 'wc-colhead__eyebrow' }, 'Аналог №' + (index + 1) + (item.rank != null ? ' · ранг ' + item.rank : '')),
            h('span', { className: 'wc-colhead__title', title: address }, address),
            h('span', { className: 'wc-colhead__meta' }, metaParts.length ? metaParts.join(' · ') : 'источник и дата не указаны'),
            h(
              'span',
              { className: 'wc-colhead__badges' },
              h(P.Badge, { tone: meta.tone, pill: true, dot: true }, meta.label),
              h('span', { className: 'wc-colhead__score' }, 'Сходство ' + CU.fmtScore100(item.score) + ' / 100')
            )
          )
        );
      });

      var bodyRows = tableRows.map(function (row) {
        return h(
          'tr',
          { key: row.key, className: 'wc-compare__row wc-compare__row--' + row.key, 'data-row': row.key },
          h(
            'th',
            { scope: 'row', className: 'wc-compare__rowhead', title: row.hint || undefined },
            h('span', { className: 'wc-compare__rowlabel' }, row.label),
            row.key === 'adj_price' && row.hint ? h('span', { className: 'wc-compare__rowhint' }, row.hint) : null
          ),
          h('td', { className: cellClass(row.subject) + ' wc-cell--subject', 'data-state': (row.subject && row.subject.state) || 'plain' }, renderCell(row.subject)),
          row.cells.map(function (cell, index) {
            return h(
              'td',
              {
                key: visible[index].id,
                className: cellClass(cell) + ' wc-cell--comp',
                'data-state': (cell && cell.state) || 'plain',
                'data-comparable-id': visible[index].id
              },
              renderCell(cell)
            );
          })
        );
      });

      var actionCells = visible.map(function (item) {
        var address = CU.readAddress(item) || 'Адрес не указан';
        var url = CU.readSourceUrl(item);
        var buttons = [];
        if (item.status !== 'approved') {
          buttons.push(h(
            P.Button,
            {
              key: 'approve',
              variant: 'secondary',
              size: 'sm',
              className: 'wc-mini-btn',
              disabled: !canApprove || actionBusy,
              title: canApprove ? 'Утвердить аналог и зафиксировать снимок' : 'Нужно право comparable.approve',
              onClick: function () { openAction('approve', item); },
              'aria-label': 'Утвердить аналог: ' + address,
              'data-wc': 'compare-approve'
            },
            'Утвердить'
          ));
        }
        if (item.status !== 'rejected' && item.status !== 'excluded') {
          buttons.push(h(
            P.Button,
            {
              key: 'exclude',
              variant: 'ghost',
              size: 'sm',
              className: 'wc-mini-btn',
              disabled: !canApprove || actionBusy,
              title: canApprove ? 'Исключить аналог из выборки' : 'Нужно право comparable.approve',
              onClick: function () { openAction('exclude', item); },
              'aria-label': 'Исключить аналог из выборки: ' + address,
              'data-wc': 'compare-exclude'
            },
            'Исключить'
          ));
        }
        buttons.push(h(
          P.Button,
          {
            key: 'card',
            variant: 'ghost',
            size: 'sm',
            className: 'wc-mini-btn',
            iconLeft: h(P.Icon, { name: 'file-text', size: 14 }),
            onClick: function () { openObjectCard(item); },
            'aria-label': 'Открыть карточку: ' + address,
            'data-wc': 'compare-card'
          },
          'Открыть карточку'
        ));
        if (url) {
          buttons.push(h(
            'a',
            {
              key: 'source',
              href: url,
              target: '_blank',
              rel: 'noopener noreferrer',
              className: 'ock-btn ock-btn--ghost ock-btn--sm wc-mini-btn wc-link-btn',
              'aria-label': 'Открыть источник: ' + address,
              'data-wc': 'compare-source'
            },
            'Открыть источник',
            h('span', { className: 'ock-btn__icon', 'aria-hidden': 'true' }, h(P.Icon, { name: 'external-link', size: 12 }))
          ));
        }
        return h(
          'td',
          { key: item.id, className: 'wc-cell wc-cell--comp wc-cell--actions', 'data-comparable-id': item.id },
          h('div', { className: 'wc-action-stack' }, buttons)
        );
      });

      var table = h(
        'div',
        {
          className: 'wc-table-wrap',
          tabIndex: 0,
          role: 'region',
          'aria-label': 'Сравнительная таблица — горизонтальная прокрутка',
          'data-wc': 'compare-table-wrap'
        },
        h(
          'table',
          { className: 'wc-compare-table', 'aria-describedby': 'wc-compare-legend', 'data-wc': 'compare-table' },
          h(
            'caption',
            { className: 'wc-caption' },
            'Сравнение объекта оценки с выбранными аналогами: характеристики, отклонения от объекта оценки, корректировки и расчётная скорректированная цена за м²'
          ),
          h('thead', null, h('tr', null, h('th', { scope: 'col', className: 'wc-compare__corner' }, 'Характеристика'), subjectHead, compHeads)),
          h('tbody', null, bodyRows),
          h(
            'tbody',
            { className: 'wc-compare__actions-body' },
            h(
              'tr',
              { className: 'wc-compare__actions-row' },
              h('th', { scope: 'row', className: 'wc-compare__rowhead' }, 'Действия'),
              h('td', { className: 'wc-cell wc-cell--subject wc-cell--na' }, h('span', { className: 'small muted' }, 'база сравнения')),
              actionCells
            )
          )
        )
      );

      var legend = h(
        'div',
        { className: 'wc-legend', id: 'wc-compare-legend', 'aria-label': 'Обозначения ячеек таблицы' },
        h('span', { className: 'wc-legend__title' }, 'Обозначения:'),
        h('span', { className: 'wc-legend__item' }, h('span', { className: 'wc-legend__swatch wc-legend__swatch--diff', 'aria-hidden': 'true' }), 'отличие от объекта оценки'),
        h('span', { className: 'wc-legend__item' }, h('span', { className: 'wc-legend__swatch wc-legend__swatch--match', 'aria-hidden': 'true' }), 'совпадение'),
        h('span', { className: 'wc-legend__item' }, h('span', { className: 'wc-legend__swatch wc-legend__swatch--missing', 'aria-hidden': 'true' }), 'нет данных'),
        h('span', { className: 'wc-legend__item' }, h('span', { className: 'wc-legend__swatch wc-legend__swatch--calc', 'aria-hidden': 'true' }), 'расчётно, до округления'),
        h('span', { className: 'wc-legend__item' }, h('span', { className: 'wc-legend__swatch wc-legend__swatch--na', 'aria-hidden': 'true' }), 'не применяется / база сравнения')
      );

      var notes = h(
        'div',
        { className: 'wc-notes' },
        h(
          'p',
          { className: 'wc-note' },
          h('strong', null, 'Скорректированная цена за м² — расчётно, до округления. '),
          'Формула: (Цена / Площадь) × (1 + (Торг + Локация + Ремонт/состояние + Этаж) / 100). ',
          'Поправки складываются алгебраически и применяются одним множителем; веса и итоговое округление применяет valuation при запуске расчёта. Это предварительный расчёт по данным снимка, а не результат расчёта.'
        ),
        h(
          'p',
          { className: 'wc-note' },
          'Отсутствующие характеристики показаны как «нет данных» и не заменяются нулями. Разница с объектом оценки рассчитывается только когда есть оба значения; «совпадает» / «отличается» — по доступным данным.'
        ),
        h(
          'p',
          { className: 'wc-note' },
          'Корректировки берутся из snapshot.adjustments (torg/loc/rep/flr, %). Если поправки не заданы, методика принимает их за 0% — это указано в примечании к ячейке. Формат поправок, который не удалось распознать, не участвует в расчётной формуле (показано «нет данных» / «формат поправок не распознан»).'
        ),
        h(
          'p',
          { className: 'wc-note' },
          'Данные аналогов — из зафиксированных снимков; источник, дата наблюдения, цена и площадь указаны в заголовках колонок. Утверждённый снимок не изменяется. Расстояние берётся из оценки близости (distance_m) или рассчитывается по координатам, если они заданы у обоих объектов.'
        )
      );

      tableBlock = h(React.Fragment, null, table, legend, notes);
    }

    var actionNoticeBlock = null;
    if (actionNotice) {
      var noticeLabel = actionNotice.kind === 'approve' ? 'Аналог утверждён' : 'Аналог исключён из выборки';
      var noticeUpdated = actionNotice.updated || 0;
      var noticeSkipped = actionNotice.skipped || 0;
      var noticeTone = noticeUpdated > 0 ? 'success' : 'warning';
      var noticeTitle = noticeUpdated > 0
        ? noticeLabel + ': ' + (CU.readAddress(actionNotice.item) || 'аналог')
        : 'Действие не изменило статус: ' + (CU.readAddress(actionNotice.item) || 'аналог');
      var noticeParts = [];
      if (actionNotice.kind === 'approve' && noticeUpdated > 0) {
        noticeParts.push('Снимок зафиксирован, аналог участвует в расчёте после завершения подбора.');
      } else if (actionNotice.kind === 'exclude' && noticeUpdated > 0) {
        noticeParts.push('Аналог исключён из выборки и не участвует в расчёте. Восстановить можно в подборе.');
      }
      if (noticeSkipped > 0) noticeParts.push('Пропущено: ' + noticeSkipped + ' — аналог уже был в целевом статусе.');
      if (actionNotice.revision != null) noticeParts.push('Ревизия проекта: r' + actionNotice.revision + '.');
      actionNoticeBlock = h(
        P.Banner,
        { tone: noticeTone, title: noticeTitle, onDismiss: function () { setActionNotice(null); }, 'data-wc': 'action-notice' },
        noticeParts.join(' ')
      );
    }

    var pageErrorBlock = pageError
      ? h(P.ProblemBanner, {
          error: pageError.error,
          title: pageError.title,
          description: pageError.description,
          onDismiss: function () { setPageError(null); }
        })
      : null;

    var whyBlock = visible.length ? h(WhySection, { items: visible }) : null;

    var tableCard = h(
      P.Card,
      {
        title: 'Сравнительная таблица',
        actions: h(P.Badge, { tone: 'neutral' }, 'В сравнении: ' + visible.length + ' из ' + pool.length)
      },
      pageErrorBlock,
      actionNoticeBlock,
      pool.length ? toolbar : null,
      tableBlock
    );

    return h(
      'div',
      { className: 'stack wc-compare' },
      pageHead(
        'Сравнение аналогов',
        'Объект оценки и выбранные аналоги: характеристики, отклонения от объекта, корректировки и расчётная цена за м². Высокая оценка сходства не доказывает пригодность аналога.',
        headActions
      ),
      assetsState.error
        ? h(P.ProblemBanner, {
            error: assetsState.error,
            title: 'Не удалось загрузить карточку объекта оценки',
            description: 'Характеристики объекта могут отображаться как «нет данных». Повторите загрузку или откройте подбор аналогов.',
            onRetry: assetsState.reload
          })
        : null,
      overviewCard,
      calcBanner,
      tableCard,
      whyBlock,
      h(CompareActionModal, {
        ask: actionAsk,
        busy: actionBusy,
        error: actionError,
        reason: actionReason,
        onReasonChange: setActionReason,
        onClose: closeAction,
        onConfirm: submitAction,
        onReload: function () { setActionError(null); reloadAll(); },
        onDismissError: function () { setActionError(null); }
      }),
      fallbackItem ? h(CompareSnapshotModal, { item: fallbackItem, onClose: function () { setFallbackItem(null); } }) : null
    );
  }

  window.ProjectCompare = ProjectCompare;
})();
