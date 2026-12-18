/* =====================================================================
   Market analytics v2 — navigation, global filters, notices, methodology.
   Attached as window.AnalyticsFilters.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var Core = window.AnalyticsCore;
  /* The router remounts the screen when the tab hash changes, so the intent
     to focus the newly active tab has to survive that remount. */
  var pendingFocusTab = null;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Six sections: accessible tablist with roving tabindex               */
  /* ------------------------------------------------------------------ */

  function AnalyticsTabs(props) {
    var tab = props.tab;
    var refs = React.useRef({});
    var items = Core.TABS;

    React.useEffect(function () {
      if (pendingFocusTab !== tab) return;
      pendingFocusTab = null;
      var node = refs.current[tab];
      if (node && node.focus) {
        window.setTimeout(function () { if (node.focus) node.focus(); }, 0);
      }
    }, [tab]);

    function handleKeyDown(event, index) {
      var nextIndex = null;
      if (event.key === 'ArrowRight') nextIndex = (index + 1) % items.length;
      else if (event.key === 'ArrowLeft') nextIndex = (index - 1 + items.length) % items.length;
      else if (event.key === 'Home') nextIndex = 0;
      else if (event.key === 'End') nextIndex = items.length - 1;
      if (nextIndex === null) return;
      event.preventDefault();
      var nextValue = items[nextIndex].value;
      pendingFocusTab = nextValue;
      if (typeof props.onChange === 'function') props.onChange(nextValue);
      /* Fallback when onChange does not cause a remount (e.g. same route). */
      window.setTimeout(function () {
        if (pendingFocusTab !== nextValue) return;
        var node = refs.current[nextValue];
        if (node && node.focus) node.focus();
      }, 160);
    }
    return h('div', {
      className: 'section-tabs an-tabs',
      role: 'tablist',
      'aria-label': 'Подразделы аналитики рынка'
    }, items.map(function (item, index) {
      var active = item.value === tab;
      return h('button', {
        key: item.value,
        ref: function (node) { refs.current[item.value] = node; },
        id: 'analytics-tab-' + item.value,
        type: 'button',
        role: 'tab',
        'aria-selected': active ? 'true' : 'false',
        'aria-controls': 'analytics-panel',
        tabIndex: active ? 0 : -1,
        'data-analytics-tab': item.value,
        className: U.cx('section-tabs__item an-tabs__item', active ? 'section-tabs__item--active' : ''),
        onClick: function () { if (typeof props.onChange === 'function') props.onChange(item.value); },
        onKeyDown: function (event) { handleKeyDown(event, index); }
      },
        h(P.Icon, { name: item.icon, size: 16 }),
        h('span', null, item.label)
      );
    }));
  }

  /* ------------------------------------------------------------------ */
  /* Global filters                                                     */
  /* ------------------------------------------------------------------ */

  function FilterSelect(props) {
    return h(P.Select, {
      id: props.id,
      name: props.name,
      label: props.label,
      value: props.value,
      options: props.options,
      onChange: props.onChange,
      disabled: props.disabled
    });
  }

  function Filters(props) {
    var draft = props.draft;
    var committed = props.committed;
    var meta = props.meta;
    var anchor = Core.metaAnchor(meta).anchor;
    var options = Core.buildFilterOptions(meta, props.dependentMeta, props.dependentIsCurrent, draft, props.cityMeta);
    var summary = Core.filterSummary(committed, meta, anchor);
    var draftComparable = Core.isComparableFilters(draft);
    var hasPending = !!props.dirty;

    function change(field, event) {
      if (typeof props.onChange === 'function') props.onChange(field, event.target.value);
    }
    function submit(event) {
      event.preventDefault();
      if (typeof props.onApply === 'function') props.onApply();
    }

    return h('form', {
      className: 'ock-card an-filters',
      onSubmit: submit,
      'aria-label': 'Глобальные фильтры аналитики',
      noValidate: true
    },
      h('div', { className: 'an-filters__bar' },
        h('div', { className: 'an-filters__heading' },
          h('h2', { className: 'an-block-title' }, 'Фильтры выборки'),
          h('p', { className: 'small muted an-filters__lead' },
            'Едины для всех подразделов. По умолчанию открыт сопоставимый сегмент «квартира · продажа».')
        ),
        h('div', { className: 'an-filters__state' },
          hasPending
            ? h('span', { role: 'status', 'aria-live': 'polite' }, h(P.Badge, { tone: 'warning', dot: true }, 'Есть неприменённые изменения'))
            : h('span', { className: 'small muted' }, 'Все изменения применены')
        )
      ),
      h('div', { className: 'an-filters__grid' },
        h(FilterSelect, {
          id: 'analytics-property-type', name: 'property_type', label: 'Тип объекта',
          value: draft.property_type, options: options.property_types,
          onChange: function (event) { change('property_type', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-deal-type', name: 'deal_type', label: 'Тип сделки',
          value: draft.deal_type, options: options.deal_types,
          onChange: function (event) { change('deal_type', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-market-segment', name: 'market_segment', label: 'Сегмент рынка',
          value: draft.market_segment, options: options.market_segments,
          onChange: function (event) { change('market_segment', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-region-code', name: 'region_code', label: 'Регион',
          value: draft.region_code, options: options.regions,
          onChange: function (event) { change('region_code', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-city', name: 'city', label: 'Город',
          value: draft.city, options: options.cities,
          onChange: function (event) { change('city', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-district', name: 'district', label: 'Район',
          value: draft.district, options: options.districts,
          onChange: function (event) { change('district', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-source-code', name: 'source_code', label: 'Источник',
          value: draft.source_code, options: options.sources,
          onChange: function (event) { change('source_code', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-is-active', name: 'is_active', label: 'Актуальность',
          value: draft.is_active, options: options.is_active,
          onChange: function (event) { change('is_active', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-period', name: 'period', label: 'Период',
          value: draft.period, options: options.periods,
          onChange: function (event) { change('period', event); }
        }),
        h(FilterSelect, {
          id: 'analytics-currency', name: 'currency', label: 'Валюта',
          value: draft.currency, options: options.currencies,
          onChange: function (event) { change('currency', event); }
        })
      ),
      h('div', { className: 'an-filters__meta' },
        h('div', { className: 'an-filters__summary small' },
          h('span', { className: 'strong' }, 'Применённая выборка: '),
          h('span', { id: 'analytics-filter-summary' }, summary)
        ),
        props.depLoading
          ? h('span', { className: 'small muted an-filters__dep', role: 'status', 'aria-live': 'polite' },
              h(P.Spinner, null), ' Уточняем города и районы по meta…')
          : h('span', { className: 'small muted an-filters__dep' },
              'Города и районы уточняются при выборе региона и города.')
      ),
      hasPending && !draftComparable
        ? h('p', { className: 'an-filters__draft-note small', role: 'status' },
            'Выбран несопоставимый набор: после применения ценовые показатели рассчитываться не будут. Будут доступны количества и разбивка по сегментам.')
        : null,
      h('div', { className: 'an-filters__actions' },
        h(P.Button, {
          id: 'analytics-apply', type: 'submit', variant: 'primary',
          iconLeft: h(P.Icon, { name: 'sliders-horizontal', size: 16 })
        }, 'Применить'),
        h(P.Button, {
          id: 'analytics-reset', type: 'button', variant: 'ghost',
          iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 16 }),
          onClick: function () { if (typeof props.onReset === 'function') props.onReset(); }
        }, 'Сбросить фильтры'),
        h('span', { className: 'small muted an-filters__hint' },
          'Тяжёлые запросы выполняются по кнопке «Применить». Период пересчитывается в observed_from / observed_to от последней даты данных.')
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Methodology disclosure                                             */
  /* ------------------------------------------------------------------ */

  function Methodology() {
    return h('details', { className: 'an-method' },
      h('summary', { className: 'an-method__summary' },
        h(P.Icon, { name: 'info', size: 16 }),
        h('span', null, 'Формулы и методика расчёта'),
        h('span', { className: 'small muted' }, ' — что именно показывают графики и таблицы')
      ),
      h('div', { className: 'an-method__body' },
        h('p', null,
          h('strong', null, 'Цены предложения, а не сделки. '),
          'Все ценовые показатели — заявленные цены в объявлениях (asking prices). Это не цены совершённых сделок и не подтверждённые результаты продаж.'
        ),
        h('p', null,
          h('strong', null, 'Удельная цена. '),
          'Для продажи квартир, комнат, домов, коммерческой недвижимости и гаражей: unit_price = price / area_m2. Для земли: unit_price = price / (area_m2 / 100), то есть цена за сотку. Для долгосрочной аренды price_unit = RUB_PER_MONTH (цена объекта в месяц), для посуточной — RUB_PER_DAY (в сутки).'
        ),
        h('p', null,
          h('strong', null, 'Медианы, перцентили и полоса. '),
          'Медиана — 50-й перцентиль (P50) распределения. P10, P25, P75 и P90 — соответствующие перцентили; полоса на графике динамики — диапазон P25–P75 (межквартильный). Среднее — арифметическое среднее значений. Перцентили считаются сервером (t-digest) по очищенной выборке.'
        ),
        h('p', null,
          h('strong', null, 'Сопоставимость. '),
          'Ценовые агрегаты рассчитываются только для одного типа объекта и одного вида сделки (продажа, долгосрочная или посуточная аренда) в одной валюте. Для смешанного набора ценовые показатели не считаются: показываются количества и разбивка по сегментам.'
        ),
        h('p', null,
          h('strong', null, 'Аномалии и IQR. '),
          'Выбросы определяются по удельной цене внутри группы (регион, тип объекта, сделка, сегмент, единица, валюта) правилом Q1 − 1.5·IQR … Q3 + 1.5·IQR, где IQR = Q3 − Q1. Группы меньше 8 наблюдений или с IQR = 0 не фильтруются. Исходные наблюдения не удаляются; счётчики аномалий доступны в разделе «Качество данных».'
        ),
        h('p', null,
          h('strong', null, 'Ликвидность. '),
          'Это наблюдение за объявлениями: длительность присутствия и изменения цены в когорте по первому наблюдению в периоде. Исчезновение объявления не равно подтверждённой продаже.'
        ),
        h('p', null,
          h('strong', null, 'Период, backfill и актуальность. '),
          'Период 12/24/36/60 месяцев пересчитывается в observed_from и observed_to от последней даты данных (date_max / latest_observed_at) и включает observed_to. «Всё время» не ограничивает даты. Backfill — заполнение витрин; при незавершённом backfill данные могут быть неполными. latest_observed_at — последнее наблюдение, mart_rebuilt_at — пересборка витрин.'
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Notices                                                            */
  /* ------------------------------------------------------------------ */

  var MIXED_TEXT = 'Ценовые показатели не рассчитываются для смешанных сегментов — выберите один тип объекта и один тип сделки (продажа, долгосрочная или посуточная аренда). Показаны количества и разбивка по сегментам.';

  function isMixed(filters) {
    return !Core.isComparableFilters(filters);
  }

  function MixedNotice(props) {
    var structural = props.structural;
    var serverBlocked = props.serverBlocked;
    if (!structural && !serverBlocked) return null;
    var body = structural
      ? MIXED_TEXT
      : 'Ценовые показатели не рассчитываются для текущей выборки: сервер вернул comparable = false. Возможные причины — смешение валют или недостаток сопоставимых данных. Показаны количества и разбивка по сегментам.';
    return h(P.Banner, {
      tone: 'warning',
      title: structural ? 'Смешанные сегменты: цены не рассчитываются' : 'Ценовые показатели недоступны для выборки',
      className: 'an-mixed-notice'
    }, h('div', null, body));
  }

  function WarningsList(props) {
    var warnings = Core.normalizeWarnings(props.warnings);
    if (!warnings.length) return null;
    return h(P.Banner, {
      tone: props.tone || 'warning',
      title: props.title || 'Предупреждения по данным',
      className: 'an-warnings-banner'
    },
      h('ul', { className: 'an-warning-list' }, warnings.map(function (text, index) {
        return h('li', { key: index }, text);
      }))
    );
  }

  function firstValue(list) {
    for (var i = 0; i < list.length; i += 1) {
      if (list[i] != null && list[i] !== '') return list[i];
    }
    return null;
  }

  function ActualityStrip(props) {
    var meta = props.meta || {};
    var data = props.data || {};
    var coverage = data.coverage || {};
    var latestObserved = firstValue([
      meta.latest_observed_at, coverage.latest_observed_at, data.latest_observed_at,
      data.last_observed_at, data.backfill && data.backfill.latest_observed_at
    ]);
    var martRebuilt = firstValue([
      data.mart_rebuilt_at, data.latest_rebuilt_at, meta.mart_rebuilt_at,
      coverage.mart_rebuilt_at, coverage.latest_rebuilt_at
    ]);
    var algorithm = data.algorithm_version || null;
    return h('div', { className: 'an-actuality', 'aria-label': 'Актуальность данных' },
      h('span', { className: 'small muted an-actuality__label' }, 'Актуальность'),
      h('span', { title: latestObserved ? 'latest_observed_at: ' + String(latestObserved) : 'latest_observed_at отсутствует' },
        h(P.Badge, { tone: latestObserved ? 'brand' : 'neutral', dot: true },
          'Наблюдения: ' + (latestObserved ? Core.fmtDate(latestObserved) : 'нет данных')
        )
      ),
      h('span', { title: martRebuilt ? 'mart_rebuilt_at: ' + String(martRebuilt) : 'mart_rebuilt_at отсутствует' },
        h(P.Badge, { tone: 'neutral' },
          'Витрина: ' + (martRebuilt ? Core.fmtDateTime(martRebuilt) : 'нет данных')
        )
      ),
      h(P.Badge, { tone: 'outline' }, 'Цены предложения, не сделки'),
      algorithm ? h('span', { className: 'small muted an-actuality__algo' }, 'Алгоритм ' + algorithm) : null
    );
  }

  function deriveBackfillNotice(meta, data) {
    var m = meta || {};
    var d = data || {};
    var coverage = d.coverage && typeof d.coverage === 'object' ? d.coverage : null;
    var bf = d.backfill && typeof d.backfill === 'object' ? d.backfill : null;
    var mbf = m.backfill && typeof m.backfill === 'object' ? m.backfill : null;

    var progress = firstValue([
      bf && Core.num(bf.progress_percent),
      coverage && Core.num(coverage.backfill_progress_percent),
      mbf && Core.num(mbf.progress_percent)
    ]);
    if (progress !== null) progress = Core.num(progress);
    var pending = firstValue([bf && Core.num(bf.pending), mbf && Core.num(mbf.pending)]);
    var running = !!(bf && bf.running) || !!(mbf && mbf.running);
    var failed = firstValue([bf && Core.num(bf.failed), mbf && Core.num(mbf.failed)]);
    var doneTasks = bf && Core.num(bf.done_tasks);
    var totalTasks = bf && Core.num(bf.total_tasks);

    var coverageWarnings = Core.normalizeWarnings(coverage && coverage.warnings);
    var metaWarnings = Core.normalizeWarnings(m.warnings);
    var dataWarnings = Core.normalizeWarnings(d.warnings);
    var dataBackfillWarnings = dataWarnings.filter(function (text) { return Core.isBackfillWarning(text); });
    var metaBackfillWarnings = metaWarnings.filter(function (text) { return Core.isBackfillWarning(text); });
    var completenessWarnings = [];

    if (coverage && coverage.complete === false) {
      completenessWarnings = completenessWarnings.concat(coverageWarnings);
    }
    /* Prefer the more specific data/coverage warnings; fall back to meta
       warnings only when the endpoint did not bring its own backfill text. */
    if (dataBackfillWarnings.length) completenessWarnings = completenessWarnings.concat(dataBackfillWarnings);
    else if (!completenessWarnings.length) completenessWarnings = completenessWarnings.concat(metaBackfillWarnings);
    if (coverage && coverage.complete === false) {
      coverageWarnings.forEach(function (text) { completenessWarnings.push(text); });
    }
    completenessWarnings = Core.unique(completenessWarnings.filter(Boolean));

    var incomplete = (progress !== null && progress < 99.95) ||
      !!(coverage && coverage.complete === false) ||
      (pending !== null && pending > 0) || running ||
      (failed !== null && failed > 0);
    var show = incomplete || completenessWarnings.length > 0;
    if (!show) return null;

    var details = [];
    if (progress !== null) details.push('Заполнение витрин: ' + Core.fmtPercent(progress, 1) + '.');
    if (coverage && coverage.complete === false) details.push('Сервер отмечает неполное покрытие периода.');
    if (doneTasks !== null && totalTasks !== null) details.push('Задач выполнено: ' + Core.fmtInt(doneTasks) + ' из ' + Core.fmtInt(totalTasks) + '.');
    if (pending !== null && pending > 0) details.push('В очереди: ' + Core.fmtInt(pending) + '.');
    if (running) details.push('Есть выполняющиеся задачи backfill.');
    if (failed !== null && failed > 0) details.push('Ошибок: ' + Core.fmtInt(failed) + '.');
    if (!details.length) details.push('Данные могут быть неполными: backfill ещё не завершён.');

    return {
      incomplete: incomplete,
      progress: progress,
      title: incomplete ? 'Данные неполные: backfill ещё не завершён' : 'Предупреждение о полноте данных',
      details: details,
      warnings: completenessWarnings
    };
  }

  function BackfillNotice(props) {
    var info = deriveBackfillNotice(props.meta, props.data);
    if (!info) return null;
    var shownWarnings = info.warnings.slice(0, 3);
    var restCount = info.warnings.length - shownWarnings.length;
    return h(P.Banner, {
      tone: 'warning',
      title: info.title,
      className: 'an-backfill-banner'
    },
      h('div', null, info.details.join(' ')),
      shownWarnings.length
        ? h('div', { className: 'an-backfill-banner__warnings' },
            shownWarnings.join(' · ') + (restCount > 0 ? ' · и ещё ' + restCount + ' предупреждени' + (restCount === 1 ? 'е' : 'я') : '')
          )
        : null
    );
  }

  window.AnalyticsFilters = {
    AnalyticsTabs: AnalyticsTabs,
    Filters: Filters,
    Methodology: Methodology,
    MixedNotice: MixedNotice,
    WarningsList: WarningsList,
    ActualityStrip: ActualityStrip,
    BackfillNotice: BackfillNotice,
    deriveBackfillNotice: deriveBackfillNotice,
    isMixed: isMixed,
    MIXED_TEXT: MIXED_TEXT
  };
})();
