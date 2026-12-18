/* =====================================================================
   Market analytics v2 — six sections.

   All displayed values come only from the v2 API responses. No synthetic
   data, no invented zeros: missing values render as «—» or «нет данных».
   Attached as window.AnalyticsSections.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var Core = window.AnalyticsCore;
  var Charts = window.AnalyticsCharts;
  var Tables = window.AnalyticsTables;
  var GeoMap = window.AnalyticsGeoMap.GeoMap;
  var Filters = window.AnalyticsFilters;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Shared bits                                                        */
  /* ------------------------------------------------------------------ */

  function dataComparable(data, filters) {
    if (data && data.comparable === false) return false;
    if (data && data.comparable === true) return true;
    return Core.isComparableFilters(filters);
  }

  function EmptyPanel(props) {
    return h('div', { className: 'ock-card an-empty-panel' },
      h(P.EmptyState, {
        icon: props.icon || 'inbox',
        title: props.title || 'Нет данных',
        text: props.text || '',
        action: props.onReset
          ? h(P.Button, {
              variant: 'secondary',
              iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 16 }),
              onClick: props.onReset
            }, props.actionLabel || 'Сбросить фильтры')
          : null
      })
    );
  }

  function KpiCard(props) {
    return h('article', {
      className: 'ock-kpi an-kpi' + (props.small ? ' an-kpi--small' : '') + (props.className ? ' ' + props.className : ''),
      title: props.title || undefined
    },
      h('div', { className: 'ock-kpi__label an-kpi__label' }, props.label),
      h('div', { className: 'an-kpi__value' }, props.value),
      props.hint ? h('div', { className: 'an-kpi__hint small muted' }, props.hint) : null
    );
  }

  function KpiGrid(props) {
    return h('section', {
      className: 'an-kpi-grid' + (props.className ? ' ' + props.className : ''),
      'aria-label': props.ariaLabel || 'Ключевые показатели'
    }, (props.items || []).map(function (item, index) {
      return h(KpiCard, Object.assign({ key: item.key || item.label || index }, item));
    }));
  }

  function fmtRange(a, b, formatter) {
    var an = Core.num(a);
    var bn = Core.num(b);
    if (an === null || bn === null) return '—';
    return formatter(an) + ' – ' + formatter(bn);
  }

  function fmtDays(value) {
    var n = Core.num(value);
    if (n === null) return '—';
    return Core.fmtNumber(n, 1) + ' ' + Core.plural(n, 'день', 'дня', 'дней');
  }

  function segmentLabel(row, meta) {
    var parts = [];
    if (row && row.property_type) parts.push(Core.labelFor('property_type', row.property_type, meta));
    if (row && row.deal_type) parts.push(Core.labelFor('deal_type', row.deal_type, meta));
    return parts.length ? parts.join(' · ') : 'Сегмент не указан';
  }

  function territoryLabel(row, meta) {
    if (!row) return 'Без территории';
    var explicit = String(row.label || '').trim();
    if (explicit) return explicit;
    var parts = [];
    if (row.region_code) parts.push(Core.labelFor('region_code', row.region_code, meta));
    if (row.city) parts.push(String(row.city));
    if (row.district) parts.push(String(row.district));
    return Core.unique(parts.filter(Boolean)).join(' · ') || 'Без территории';
  }

  function rowCurrency(row, data, filters) {
    return (row && row.currency) || (data && data.currency) || (filters && filters.currency) || 'RUB';
  }

  function sufficientBadge(value) {
    if (value === true) return h(P.Badge, { tone: 'success' }, 'Достаточно');
    if (value === false) return h(P.Badge, { tone: 'warning' }, 'Мало данных');
    return h(P.Badge, { tone: 'neutral' }, 'нет данных');
  }

  function metaOrEmpty(value) {
    return value == null || value === '' ? 'нет данных' : value;
  }

  /* ------------------------------------------------------------------ */
  /* 1. Overview                                                        */
  /* ------------------------------------------------------------------ */

  function hasAnyQuantile(q) {
    return ['p10', 'p25', 'p50', 'p75', 'p90'].some(function (key) { return Core.num(q[key]) !== null; });
  }

  function buildPriceQuantiles(kpis, distribution) {
    var q = {
      p10: Core.num(kpis.p10_price),
      p25: Core.num(kpis.p25_price),
      p50: Core.num(kpis.p50_price),
      p75: Core.num(kpis.p75_price),
      p90: Core.num(kpis.p90_price)
    };
    if (q.p50 === null) q.p50 = Core.num(kpis.median_price);
    var list = Array.isArray(distribution) ? distribution : [];
    list.forEach(function (item) {
      if (!item) return;
      var key = String(item.key || '').toLowerCase();
      if (['p10', 'p25', 'p50', 'p75', 'p90'].indexOf(key) !== -1 && q[key] === null) {
        q[key] = Core.num(item.value);
      }
    });
    return q;
  }

  function buildUnitQuantiles(kpis) {
    var q = {
      p10: Core.num(kpis.p10_unit_price),
      p25: Core.num(kpis.p25_unit_price),
      p50: Core.num(kpis.p50_unit_price),
      p75: Core.num(kpis.p75_unit_price),
      p90: Core.num(kpis.p90_unit_price)
    };
    if (q.p50 === null) q.p50 = Core.num(kpis.median_unit_price);
    return q;
  }

  function OverviewSection(props) {
    var data = props.data || {};
    var meta = props.meta;
    var filters = props.filters || {};
    var totals = data.totals || {};
    var kpis = data.kpis || {};
    var coverage = data.coverage || {};
    var segments = Array.isArray(data.segments) ? data.segments : [];
    var top = Array.isArray(data.top_territories) ? data.top_territories.slice(0, 8) : [];
    var comparable = dataComparable(data, filters);
    var currency = data.currency || filters.currency || 'RUB';
    var unit = data.unit || '';
    var unitLabel = Core.responseUnitLabel(data) || '—';
    var listings = Core.num(totals.listings);
    var versions = Core.num(totals.versions);

    var hasData = (listings !== null && listings > 0) || (versions !== null && versions > 0) ||
      segments.length > 0 || top.length > 0 ||
      ['avg_price', 'median_price', 'avg_unit_price', 'median_unit_price'].some(function (key) { return Core.num(kpis[key]) !== null; });
    if (!hasData) {
      return h('div', { className: 'an-stack' },
        h(Filters.WarningsList, { warnings: data.warnings }),
        h(EmptyPanel, {
          icon: 'bar-chart-3',
          title: 'Нет данных по выбранным фильтрам',
          text: 'Среди объявлений нет наблюдений для выбранного сегмента и периода. Измените фильтры или сбросьте их.',
          onReset: props.onReset
        })
      );
    }

    /* coverage.warnings are shown in the header BackfillNotice (it includes
       completeness warnings while coverage.complete === false); the section
       only adds its own data-level warnings to avoid a duplicate banner. */
    var warnings = Core.normalizeWarnings(data.warnings);
    var message = data.message ? Core.warningText(data.message) : '';
    var showMessage = !!message && (comparable || !/смешан|несопоставим/i.test(message));

    var kpiItems = [];
    if (comparable) {
      kpiItems = [
        {
          key: 'listings', label: 'Объявлений', value: Core.fmtInt(totals.listings),
          hint: 'уникальных объявлений в текущем срезе', title: 'Текущий срез: одна последняя версия на объявление'
        },
        {
          key: 'versions', label: 'Версий', value: Core.fmtInt(totals.versions),
          hint: 'все наблюдения (версии) в выборке', title: 'versions считаются отдельно: все observation_id'
        },
        {
          key: 'median_price', label: 'Медиана цены', value: Core.fmtPrice(kpis.median_price != null ? kpis.median_price : kpis.p50_price, currency),
          hint: 'цена предложения · выборка: ' + Core.fmtInt(totals.price_sample),
          title: 'P50 — 50-й перцентиль цен предложения'
        },
        {
          key: 'median_unit', label: 'Медиана уд. цены', value: Core.fmtUnit(kpis.median_unit_price != null ? kpis.median_unit_price : kpis.p50_unit_price, unit, currency, unitLabel),
          hint: unitLabel + ' · выборка: ' + Core.fmtInt(totals.unit_price_sample),
          title: 'P50 — 50-й перцентиль удельных цен предложения'
        },
        {
          key: 'avg_price', label: 'Средняя цена', value: Core.fmtPrice(kpis.avg_price, currency),
          hint: 'арифметическое среднее · выборка: ' + Core.fmtInt(totals.price_sample)
        },
        {
          key: 'avg_unit', label: 'Средняя уд. цена', value: Core.fmtUnit(kpis.avg_unit_price, unit, currency, unitLabel),
          hint: 'арифметическое среднее · ' + unitLabel
        },
        {
          key: 'p25p75_price', label: 'P25 / P75 цены', small: true,
          value: Core.fmtPrice(kpis.p25_price, currency) + ' / ' + Core.fmtPrice(kpis.p75_price, currency),
          hint: '25-й / 75-й перцентили · ' + currency,
          title: 'Нижняя и верхняя границы межквартильного диапазона цен'
        },
        {
          key: 'p25p75_unit', label: 'P25 / P75 уд. цены', small: true,
          value: Core.fmtUnit(kpis.p25_unit_price, unit, currency, unitLabel) + ' / ' + Core.fmtUnit(kpis.p75_unit_price, unit, currency, unitLabel),
          hint: '25-й / 75-й перцентили · ' + unitLabel,
          title: 'Нижняя и верхняя границы межквартильного диапазона удельных цен'
        }
      ];
    } else {
      kpiItems = [
        { key: 'listings', label: 'Объявлений', value: Core.fmtInt(totals.listings), hint: 'только количество; цены не агрегируются' },
        { key: 'versions', label: 'Версий', value: Core.fmtInt(totals.versions), hint: 'все наблюдения в выборке' },
        { key: 'price_sample', label: 'Ценовых наблюдений', value: Core.fmtInt(totals.price_sample), hint: 'число объявлений с ценой' },
        { key: 'unit_price_sample', label: 'Удельная цена рассчитана', value: Core.fmtInt(totals.unit_price_sample), hint: 'число объявлений с единицей и площадью' },
        { key: 'priced', label: 'Цена указана', value: Core.fmtInt(totals.priced), hint: 'объявлений с заполненной ценой' },
        { key: 'area_valid', label: 'С площадью', value: Core.fmtInt(totals.area_valid), hint: 'объявлений с корректной площадью' }
      ];
    }

    var sampleBits = [];
    sampleBits.push('объявлений: ' + Core.fmtInt(totals.listings));
    if (totals.price_sample != null) sampleBits.push('ценовых наблюдений: ' + Core.fmtInt(totals.price_sample));
    if (totals.unit_price_sample != null) sampleBits.push('удельная цена рассчитана для: ' + Core.fmtInt(totals.unit_price_sample));
    if (totals.area_valid != null) sampleBits.push('с площадью: ' + Core.fmtInt(totals.area_valid));
    if (comparable) {
      sampleBits.push('единица: ' + unitLabel);
      sampleBits.push('валюта: ' + (currency || '—'));
    } else {
      sampleBits.push('ценовые агрегаты: не рассчитываются (смешанные сегменты)');
    }

    var priceQ = buildPriceQuantiles(kpis, data.price_distribution);
    var unitQ = buildUnitQuantiles(kpis);
    var distributionBody;
    if (!comparable) {
      distributionBody = h(P.EmptyState, {
        icon: 'chart-no-axes-combined',
        title: 'Ценовое распределение не рассчитывается',
        text: 'Выборка несопоставима: смешаны типы объектов или виды сделки. Выберите один тип объекта и одну сделку — либо смотрите разбивку по сегментам ниже.'
      });
    } else if (!hasAnyQuantile(priceQ) && !hasAnyQuantile(unitQ)) {
      distributionBody = h(P.EmptyState, {
        icon: 'chart-no-axes-combined',
        title: 'Нет данных для распределения',
        text: 'Сервер не вернул перцентили P10…P90 для текущей выборки.'
      });
    } else {
      distributionBody = h('div', { className: 'an-dist-stack' },
        h('p', { className: 'an-card-note small muted' },
          'P10…P90 — перцентили распределения цены предложения; P25–P75 — межквартильный диапазон. ',
          'Это цены предложения, а не цены сделок. Наведите на подписи P10…P90, чтобы увидеть определение.'
        ),
        hasAnyQuantile(priceQ)
          ? h(Charts.DistributionChart, {
              label: 'Цена предложения',
              unitLabel: currency,
              quantiles: priceQ,
              formatValue: function (value) { return Core.fmtPrice(value, currency); },
              ariaLabel: 'Распределение цены предложения P10–P90'
            })
          : null,
        hasAnyQuantile(unitQ)
          ? h(Charts.DistributionChart, {
              label: 'Удельная цена',
              unitLabel: unitLabel,
              quantiles: unitQ,
              formatValue: function (value) { return Core.fmtUnit(value, unit, currency, unitLabel); },
              ariaLabel: 'Распределение удельной цены предложения P10–P90'
            })
          : null
      );
    }

    var backfillPct = Core.num(coverage.backfill_progress_percent);
    if (backfillPct === null && meta && meta.backfill) backfillPct = Core.num(meta.backfill.progress_percent);
    var latestObserved = coverage.latest_observed_at || (meta && meta.latest_observed_at) || null;
    var martRebuilt = data.mart_rebuilt_at || data.latest_rebuilt_at || (meta && meta.mart_rebuilt_at) || null;
    var complete = coverage.complete;
    var details = [
      { label: 'Период покрытия', value: coverage.period_from || coverage.period_to ? Core.fmtDateNoData(coverage.period_from) + ' — ' + Core.fmtDateNoData(coverage.period_to) : 'нет данных' },
      { label: 'Месяцев в покрытии', value: Core.fmtCountOrNoData(coverage.months) },
      { label: 'Последнее наблюдение', value: Core.fmtDateTimeNoData(latestObserved) },
      { label: 'Витрина пересобрана', value: Core.fmtDateTimeNoData(martRebuilt) },
      { label: 'Единица / валюта', value: comparable ? (unitLabel + ' · ' + (currency || '—')) : 'по сегментам' },
      { label: 'Алгоритм', value: data.algorithm_version || 'нет данных' },
      { label: 'Сформировано', value: Core.fmtDateTimeNoData(data.generated_at) }
    ];

    var topItems = top.map(function (row, index) {
      var label = territoryLabel(row, meta);
      var listingText = Core.fmtInt(row.listings) + ' ' + Core.plural(row.listings, 'объявление', 'объявления', 'объявлений');
      if (comparable) {
        return {
          key: row.region_code || label || String(index),
          label: label,
          value: Core.num(row.median_unit_price),
          displayValue: Core.fmtUnit(row.median_unit_price, unit, currency, unitLabel),
          meta: listingText + ' · выборка: ' + Core.fmtInt(row.sample_size) + (row.sufficient === false ? ' · мало данных' : '')
        };
      }
      return {
        key: row.region_code || label || String(index),
        label: label,
        value: Core.num(row.listings),
        displayValue: Core.fmtInt(row.listings) + ' объявл.',
        meta: 'медиана не рассчитывается для смешанной выборки'
      };
    });

    var segmentsTable = h(Tables.DataTable, {
      rows: segments,
      columns: [
        {
          key: 'segment', header: 'Сегмент', defaultDir: 'asc',
          sortValue: function (row) { return segmentLabel(row, meta); },
          render: function (row) {
            return h('div', null,
              h('div', { className: 'strong' }, segmentLabel(row, meta)),
              h('div', { className: 'small muted' }, row.price_unit ? Core.unitLabelFor(row.price_unit, row.currency || currency) : 'единица не указана')
            );
          }
        },
        { key: 'listings', header: 'Объявлений', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.listings); } },
        { key: 'sample_size', header: 'Выборка', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.sample_size); } },
        {
          key: 'median_price', header: 'Медиана цены', align: 'right', numeric: true,
          sortValue: function (row) { return Core.num(row.median_price); },
          render: function (row) { return Core.fmtPrice(row.median_price, rowCurrency(row, data, filters)); }
        },
        {
          key: 'median_unit_price', header: 'Медиана уд. цены', align: 'right', numeric: true,
          sortValue: function (row) { return Core.num(row.median_unit_price); },
          render: function (row) {
            var cur = rowCurrency(row, data, filters);
            return Core.fmtUnit(row.median_unit_price, row.price_unit || unit, cur, row.price_unit ? null : unitLabel);
          }
        }
      ],
      getRowKey: function (row, index) { return [row.property_type || '', row.deal_type || '', row.price_unit || '', row.currency || '', index].join('|'); },
      searchText: function (row) { return [segmentLabel(row, meta), row.property_type, row.deal_type, row.price_unit, row.currency].join(' '); },
      searchPlaceholder: 'Поиск по сегменту или единице',
      searchLabel: 'Поиск по сегментам выборки',
      pageSize: 6,
      initialSort: { key: 'listings', dir: 'desc' },
      caption: 'Разбивка выборки по сегментам: тип объекта, тип сделки, единица и медианы',
      ariaLabel: 'Таблица сегментов выборки',
      empty: h(P.EmptyState, { icon: 'table-2', title: 'Сегменты не вернулись', text: 'Сервер не передал разбивку segments для этой выборки.' })
    });

    return h('div', { className: 'an-stack' },
      showMessage ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
      h(Filters.WarningsList, { warnings: warnings }),
      h(KpiGrid, { items: kpiItems, ariaLabel: comparable ? 'Ключевые показатели рынка' : 'Количества по несопоставимой выборке' }),
      h('div', { className: 'an-sample-line small' },
        h('span', { className: 'strong' }, 'В выборке: '),
        h('span', { id: 'analytics-overview-sample' }, sampleBits.join(' · '))
      ),
      h('div', { className: 'an-overview-grid' },
        h(P.Card, { title: 'Распределение цен предложения', className: 'an-card an-card--distribution' }, distributionBody),
        h(P.Card, { title: 'О данных', className: 'an-card' },
          h('div', { className: 'an-data-status' },
            h('span', { className: 'small muted' }, 'Полнота покрытия: '),
            complete === true ? h(P.Badge, { tone: 'success' }, 'Полное покрытие')
              : complete === false ? h(P.Badge, { tone: 'warning' }, 'Неполное покрытие')
              : h(P.Badge, { tone: 'neutral' }, 'нет данных')
          ),
          backfillPct !== null
            ? h(P.ProgressBar, {
                value: Core.clamp(backfillPct, 0, 100),
                label: 'Backfill витрин',
                tone: backfillPct < 99.95 ? 'warning' : 'brand',
                ariaLabel: 'Прогресс backfill витрин'
              })
            : h('p', { className: 'small muted' }, 'Прогресс backfill: нет данных'),
          h('div', { className: 'an-data-details' }, h(P.DetailList, { items: details })),
          h('p', { className: 'an-card-note small muted' },
            'latest_observed_at — последнее наблюдение в данных; mart_rebuilt_at — время пересборки витрин. ',
            'Цены в интерфейсе — цены предложения, не сделок.'
          )
        )
      ),
      h('div', { className: 'an-overview-grid an-overview-grid--bottom' },
        h(P.Card, { title: 'Сегменты выборки', className: 'an-card' },
          h('p', { className: 'an-card-note small muted' },
            'Разбивка по сегментам не смешивает единицы: у каждой строки своя единица и валюта. ',
            'Для смешанного набора это единственный корректный способ показать цены.'
          ),
          segmentsTable
        ),
        h(P.Card, {
          title: comparable ? 'Топ-8 территорий по медиане уд. цены' : 'Топ-8 территорий по числу объявлений',
          className: 'an-card'
        },
          top.length
            ? h('div', null,
                h('p', { className: 'an-card-note small muted' },
                  comparable
                    ? 'Первые восемь территорий из top_territories. Длина бара — медиана удельной цены; в подписи — число объявлений и выборка.'
                    : 'Длина бара — число объявлений. Ценовые показатели для смешанной выборки не рассчитываются.'
                ),
                h(Charts.HorizontalBars, {
                  items: topItems,
                  ariaLabel: comparable
                    ? 'Топ-8 территорий по медиане удельной цены: ' + topItems.map(function (item) { return item.label + ' — ' + item.displayValue; }).join('; ')
                    : 'Топ-8 территорий по числу объявлений: ' + topItems.map(function (item) { return item.label + ' — ' + item.displayValue; }).join('; ')
                })
              )
            : h(P.EmptyState, { icon: 'map-pin', title: 'Нет территорий в выборке', text: 'Сервер не вернул top_territories для выбранных фильтров.' })
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* 2. Geo                                                             */
  /* ------------------------------------------------------------------ */

  function GeoSection(props) {
    var data = props.data || {};
    var meta = props.meta;
    var view = props.view || {};
    var filters = props.filters || {};
    var comparable = dataComparable(data, filters);
    var currency = data.currency || filters.currency || 'RUB';
    var unit = data.unit || '';
    var unitLabel = Core.responseUnitLabel(data) || '—';
    var cells = Array.isArray(data.cells) ? data.cells : [];
    var territories = Array.isArray(data.territories) ? data.territories : [];
    var warnings = Core.normalizeWarnings(data.warnings).filter(function (text) { return !Core.isBackfillWarning(text); });
    var message = data.message ? Core.warningText(data.message) : '';
    var showMessage = !!message && (comparable || !/смешан|несопоставим/i.test(message));
    var totalCells = Core.num(data.total_cells);

    var territoryColumns = [
      {
        key: 'territory', header: 'Территория', defaultDir: 'asc',
        sortValue: function (row) { return territoryLabel(row, meta); },
        render: function (row) {
          return h('span', { className: 'strong' }, territoryLabel(row, meta));
        }
      },
      { key: 'listings', header: 'Объявлений', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.listings); } }
    ];
    if (comparable) {
      territoryColumns.push({
        key: 'median_unit_price', header: 'Медиана уд. цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.median_unit_price); },
        render: function (row) { return Core.fmtUnit(row.median_unit_price, unit, currency, unitLabel); }
      });
      territoryColumns.push({
        key: 'median_price', header: 'Медиана цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.median_price); },
        render: function (row) { return Core.fmtPrice(row.median_price, currency); }
      });
    }
    territoryColumns.push({ key: 'sample_size', header: 'Выборка', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.sample_size); } });

    return h('div', { className: 'an-stack' },
      showMessage ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
      h(Filters.WarningsList, { warnings: warnings }),
      data.truncated
        ? h(P.Banner, { tone: 'warning', title: 'Показаны не все H3-ячейки' },
            'Ответ усечён лимитом: ' + Core.fmtInt(cells.length) +
            (totalCells !== null ? ' из ' + Core.fmtInt(totalCells) : '') +
            ' ячеек. Сузьте фильтры, выберите область или измените масштаб, чтобы увидеть детальнее.')
        : null,
      h(P.Card, { title: 'Схематичная карта H3', className: 'an-card an-geo-card' },
        h(GeoMap, {
          data: data,
          zoom: view.geoZoom,
          bbox: view.geoBbox,
          onZoomChange: props.onGeoZoom,
          onBboxChange: props.onGeoBbox
        }),
        h('p', { className: 'an-card-note small muted an-geo-caption' },
          'Ячеек в ответе: ' + Core.fmtInt(cells.length) +
          (totalCells !== null ? ' из ' + Core.fmtInt(totalCells) + ' (total_cells)' : '') +
          '. ' + (comparable
            ? 'Heatmap — по медиане удельной цены; размер — по числу объявлений.'
            : 'Heatmap — по числу объявлений: ценовые показатели для смешанной выборки не рассчитываются.') +
          ' Показаны только агрегированные H3-ячейки; отдельных точек объявлений на карте нет.'
        )
      ),
      h(P.Card, { title: 'Территории в выборке', className: 'an-card' },
        !comparable
          ? h('p', { className: 'an-card-note small muted' }, 'Ценовые колонки скрыты: выборка несопоставима. Показаны только количество и выборка.')
          : null,
        territories.length
          ? h(Tables.DataTable, {
              rows: territories,
              columns: territoryColumns,
              getRowKey: function (row, index) { return [row.region_code || '', row.city || '', row.district || '', index].join('|'); },
              searchText: function (row) { return [territoryLabel(row, meta), row.region_code, row.city, row.district].join(' '); },
              searchPlaceholder: 'Поиск по региону, городу или району',
              searchLabel: 'Поиск по территориям',
              pageSize: 8,
              initialSort: { key: 'listings', dir: 'desc' },
              caption: 'Территории выборки: количество объявлений, медианы и размер выборки',
              ariaLabel: 'Таблица территорий выборки',
              minWidth: comparable ? 760 : 560,
              empty: h(P.EmptyState, { icon: 'map-pin', title: 'Территории не вернулись', text: 'Сервер не передал territories для выбранных фильтров.' })
            })
          : h(P.EmptyState, { icon: 'map-pin', title: 'Нет территорий в выборке', text: 'Для выбранных фильтров territories не заполнены.' }),
        props.onReset ? h('div', { className: 'an-card-actions' },
          h(P.Button, { variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }), onClick: props.onReset }, 'Сбросить фильтры')
        ) : null
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* 3. Trends                                                          */
  /* ------------------------------------------------------------------ */

  function seriesKey(row) {
    return String(row && (row.start || row.label) || '');
  }

  function compositionWarning(series) {
    if (!Array.isArray(series) || series.length < 2) return null;
    var listings = [];
    var samples = [];
    var newSum = 0;
    var hasNew = false;
    series.forEach(function (row) {
      var l = Core.num(row.listings);
      var s = Core.num(row.price_sample);
      var n = Core.num(row.new_listings);
      if (l !== null) listings.push(l);
      if (s !== null) samples.push(s);
      if (n !== null) { hasNew = true; newSum += n; }
    });
    var lMin = listings.length ? Math.min.apply(null, listings) : null;
    var lMax = listings.length ? Math.max.apply(null, listings) : null;
    var sMin = samples.length ? Math.min.apply(null, samples) : null;
    var sMax = samples.length ? Math.max.apply(null, samples) : null;
    var varies = (lMin !== null && lMin !== lMax) || (sMin !== null && sMin !== sMax) || (hasNew && newSum > 0);
    if (!varies) return null;
    var parts = [];
    if (lMin !== null) parts.push('объявлений в периоде: от ' + Core.fmtInt(lMin) + ' до ' + Core.fmtInt(lMax));
    if (sMin !== null) parts.push('ценовая выборка: от ' + Core.fmtInt(sMin) + ' до ' + Core.fmtInt(sMax));
    if (hasNew) parts.push('новых объявлений за все периоды: ' + Core.fmtInt(newSum));
    return parts.join('; ') + '. Состав когорты между периодами меняется — сравнивайте периоды как описательные, а не как одну и ту же панель.';
  }

  function TrendsSection(props) {
    var data = props.data || {};
    var filters = props.filters || {};
    var view = props.view || {};
    var meta = props.meta;
    var detailed = dataComparable(data, filters);
    var currency = data.currency || filters.currency || 'RUB';
    var unit = data.unit || '';
    var unitLabel = Core.responseUnitLabel(data) || '—';
    var granularity = data.granularity || view.granularity || 'month';
    var metric = view.metric === 'price' ? 'price' : 'unit';
    var series = (Array.isArray(data.series) ? data.series : []).slice().sort(function (a, b) {
      return String(a && (a.start || a.label) || '').localeCompare(String(b && (b.start || b.label) || ''));
    });
    var selectedState = React.useState(null);
    var selectedStart = selectedState[0];
    var setSelectedStart = selectedState[1];
    var selectedRow = null;
    series.forEach(function (row) { if (seriesKey(row) === String(selectedStart || '')) selectedRow = row; });
    var composition = compositionWarning(series);
    var message = data.message ? Core.warningText(data.message) : '';
    var showMessage = !!message && (detailed || !/смешан|несопоставим/i.test(message));
    var warnings = Core.normalizeWarnings(data.warnings).filter(function (text) { return !Core.isBackfillWarning(text); });
    if (composition) {
      /* The backend may send a generic composition-change warning; our
         structured banner already carries the period sample ranges. */
      warnings = warnings.filter(function (text) { return !/состав.*выборк|изменени.*медиан/i.test(text); });
    }

    var metricTitle = metric === 'price' ? 'цены объекта' : 'удельной цены';
    var metricUnit = metric === 'price' ? Core.currencySymbol(currency) : unitLabel;
    var priceChartTitle = 'Медиана ' + metricTitle + ', ' + metricUnit;
    var fmtMetric = function (value) {
      return metric === 'price' ? Core.fmtPrice(value, currency) : Core.fmtUnit(value, unit, currency, unitLabel);
    };

    var controls = h('div', { className: 'ock-card an-trends-controls' },
      h('div', { className: 'an-trends-controls__row' },
        h('div', { className: 'an-trends-controls__group' },
          h('span', { className: 'an-filters__label', id: 'analytics-granularity-label' }, 'Гранулярность'),
          h('div', { className: 'an-seg', role: 'group', 'aria-labelledby': 'analytics-granularity-label' },
            [{ value: 'month', label: 'Месяц' }, { value: 'quarter', label: 'Квартал' }, { value: 'year', label: 'Год' }].map(function (item) {
              var active = granularity === item.value;
              return h(P.Button, {
                key: item.value, size: 'sm', variant: active ? 'primary' : 'secondary',
                'aria-pressed': active ? 'true' : 'false', 'data-granularity': item.value,
                onClick: function () { if (typeof props.onGranularity === 'function') props.onGranularity(item.value); }
              }, item.label);
            })
          )
        ),
        detailed
          ? h('div', { className: 'an-trends-controls__group' },
              h('span', { className: 'an-filters__label', id: 'analytics-metric-label' }, 'Метрика цены'),
              h('div', { className: 'an-seg', role: 'group', 'aria-labelledby': 'analytics-metric-label' },
                [{ value: 'unit', label: 'Удельная цена' }, { value: 'price', label: 'Цена объекта' }].map(function (item) {
                  var active = metric === item.value;
                  return h(P.Button, {
                    key: item.value, size: 'sm', variant: active ? 'primary' : 'secondary',
                    'aria-pressed': active ? 'true' : 'false', 'data-metric': item.value,
                    onClick: function () { if (typeof props.onMetric === 'function') props.onMetric(item.value); }
                  }, item.label);
                })
              )
            )
          : null,
        h('p', { className: 'small muted an-trends-controls__hint' },
          'Период: ' + Core.fmtDateNoData(data.coverage && data.coverage.period_from) + ' — ' + Core.fmtDateNoData(data.coverage && data.coverage.period_to) + '. ',
          'Цены предложения; не сделки.'
        )
      )
    );

    var notices = h(React.Fragment, null,
      showMessage ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
      h(Filters.WarningsList, { warnings: warnings }),
      !detailed
        ? h(P.Banner, { tone: 'info', title: 'Ценовые графики не строятся' },
            'comparable = false: выборка несопоставима, ценовые показатели не рассчитываются. Ниже показаны только количество наблюдений, объём данных и таблица периодов.'
          )
        : null,
      detailed && composition
        ? h(P.Banner, { tone: 'warning', title: 'Состав выборки меняется между периодами' }, composition)
        : null
    );

    if (!series.length) {
      return h('div', { className: 'an-stack' },
        controls,
        notices,
        h(EmptyPanel, {
          icon: 'trending-up',
          title: 'Нет точек динамики',
          text: 'За выбранный период и фильтры сервер не вернул ни одного периода. Попробуйте выбрать «Всё время» или изменить фильтры.',
          onReset: props.onReset
        })
      );
    }

    var priceCard = null;
    if (detailed) {
      priceCard = h(P.Card, { title: priceChartTitle, className: 'an-card an-trends-card' },
        h('p', { className: 'an-card-note small muted' },
          'Медиана ' + (metric === 'price' ? 'цены объекта' : 'удельной цены') + ' за период; полоса — P25–P75. ',
          'Цены предложения, не сделки. Клик по точке или Enter на сфокусированном графике открывает детализацию периода.'
        ),
        h(Charts.TrendPriceChart, {
          series: series,
          metric: metric,
          unit: unit,
          currency: currency,
          unitLabel: unitLabel,
          granularity: granularity,
          selectedStart: selectedRow ? selectedStart : null,
          onSelect: function (row) { setSelectedStart(seriesKey(row)); },
          formatValue: fmtMetric
        })
      );
    }

    var countsCard = h(P.Card, { title: 'Объём данных по периодам', className: 'an-card an-trends-card' },
      h('p', { className: 'an-card-note small muted' },
        'Объявления — последняя версия объявления в периоде; версии — все наблюдения; новые объявления — впервые появившиеся в когорте за период. ',
        'Количество не зависит от сопоставимости цен.'
      ),
      h(Charts.TrendCountChart, {
        series: series,
        granularity: granularity,
        selectedStart: selectedRow ? selectedStart : null,
        onSelect: function (row) { setSelectedStart(seriesKey(row)); }
      })
    );

    var detailNode = null;
    if (selectedRow) {
      var tiles = [];
      if (detailed) {
        tiles.push({ key: 'median_price', label: 'Медиана цены', value: Core.fmtPrice(selectedRow.median_price, currency) });
        tiles.push({ key: 'median_unit', label: 'Медиана уд. цены', value: Core.fmtUnit(selectedRow.median_unit_price, unit, currency, unitLabel) });
        tiles.push({ key: 'avg_price', label: 'Средняя цена', value: Core.fmtPrice(selectedRow.avg_price, currency) });
        tiles.push({ key: 'avg_unit', label: 'Средняя уд. цены', value: Core.fmtUnit(selectedRow.avg_unit_price, unit, currency, unitLabel) });
        tiles.push({ key: 'p25p75_price', label: 'P25–P75 цены', small: true, value: fmtRange(selectedRow.p25_price, selectedRow.p75_price, function (v) { return Core.fmtPrice(v, currency); }) });
        tiles.push({ key: 'p25p75_unit', label: 'P25–P75 уд. цены', small: true, value: fmtRange(selectedRow.p25_unit_price, selectedRow.p75_unit_price, function (v) { return Core.fmtUnit(v, unit, currency, unitLabel); }) });
      }
      tiles.push({ key: 'versions', label: 'Версий', value: Core.fmtInt(selectedRow.versions) });
      tiles.push({ key: 'listings', label: 'Объявлений', value: Core.fmtInt(selectedRow.listings) });
      tiles.push({ key: 'new_listings', label: 'Новых объявлений', value: Core.fmtInt(selectedRow.new_listings) });
      tiles.push({ key: 'price_sample', label: 'Ценовая выборка', value: Core.fmtInt(selectedRow.price_sample) });
      detailNode = h('section', {
        className: 'ock-card an-selection',
        'aria-label': 'Детализация выбранного периода',
        'aria-live': 'polite',
        id: 'analytics-trend-selection'
      },
        h('div', { className: 'an-selection__head' },
          h('div', null,
            h('h3', { className: 'an-selection__title' }, 'Детализация периода: ' + (selectedRow.label || selectedRow.start || '—')),
            h('p', { className: 'small muted an-selection__sub' },
              (selectedRow.start ? 'Начало периода: ' + Core.fmtDateNoData(selectedRow.start) + '. ' : '') +
              (detailed ? 'Метрика на графике: ' + (metric === 'price' ? 'цена объекта' : 'удельная цена') + '.' : 'Ценовые показатели не рассчитываются для смешанной выборки.')
            )
          ),
          h(P.IconButton, {
            bordered: true, size: 'sm', 'aria-label': 'Закрыть детализацию периода',
            onClick: function () { setSelectedStart(null); }
          }, h(P.Icon, { name: 'x', size: 16 }))
        ),
        h('div', { className: 'an-metric-grid' }, tiles.map(function (tile) {
          return h('div', { key: tile.key, className: 'an-metric' },
            h('div', { className: 'an-metric__label small muted' }, tile.label),
            h('div', { className: 'an-metric__value' + (tile.small ? ' an-metric__value--small' : '') }, tile.value)
          );
        }))
      );
    }

    var tableRows = series;
    var trendColumns = [
      {
        key: 'period', header: 'Период', defaultDir: 'asc',
        sortValue: function (row) { return String(row.start || row.label || ''); },
        render: function (row) {
          return h('div', null,
            h('div', { className: 'strong' }, row.label || Core.fmtDateNoData(row.start)),
            row.start && row.label ? h('div', { className: 'small muted' }, Core.fmtDateNoData(row.start)) : null
          );
        }
      },
      { key: 'listings', header: 'Объявлений', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.listings); } },
      { key: 'versions', header: 'Версий', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.versions); } },
      { key: 'new_listings', header: 'Новых', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.new_listings); } }
    ];
    if (detailed) {
      trendColumns.push({ key: 'price_sample', header: 'Выборка', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.price_sample); } });
      trendColumns.push({
        key: 'median_price', header: 'Медиана цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.median_price); },
        render: function (row) { return Core.fmtPrice(row.median_price, currency); }
      });
      trendColumns.push({
        key: 'median_unit_price', header: 'Медиана уд. цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.median_unit_price); },
        render: function (row) { return Core.fmtUnit(row.median_unit_price, unit, currency, unitLabel); }
      });
      trendColumns.push({
        key: 'p25p75_unit', header: 'P25–P75 уд. цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.p25_unit_price); },
        render: function (row) { return fmtRange(row.p25_unit_price, row.p75_unit_price, function (v) { return Core.fmtUnit(v, unit, currency, unitLabel); }); }
      });
    }

    var tableCard = h(P.Card, { title: 'Точки динамики', className: 'an-card' },
      h(Tables.DataTable, {
        rows: tableRows,
        columns: trendColumns,
        getRowKey: function (row, index) { return (seriesKey(row) || String(index)) + '|' + index; },
        searchText: function (row) { return [row.label, row.start].join(' '); },
        searchPlaceholder: 'Поиск по периоду',
        searchLabel: 'Поиск по периодам динамики',
        pageSize: 8,
        initialSort: { key: 'period', dir: 'asc' },
        caption: 'Точки динамики цен и объёмов по периодам',
        ariaLabel: 'Таблица точек динамики',
        minWidth: detailed ? 1040 : 640,
        rowClassName: function (row) { return selectedRow && seriesKey(row) === String(selectedStart) ? 'an-row--selected' : ''; },
        empty: h(P.EmptyState, { icon: 'table-2', title: 'Нет точек', text: 'Сервер не вернул series для выбранных фильтров.' })
      }),
      h('p', { className: 'an-card-note small muted' },
        'Таблица содержит те же точки, что и графики. Сортировка и поиск работают по загруженным точкам; длинные наборы разбиты на страницы.'
      )
    );

    return h('div', { className: 'an-stack' },
      controls,
      notices,
      priceCard,
      countsCard,
      detailNode,
      tableCard
    );
  }

  /* ------------------------------------------------------------------ */
  /* 4. Compare                                                         */
  /* ------------------------------------------------------------------ */

  function compareTerritoryFromRow(row) {
    if (!row) return null;
    return Core.cleanTerritory({
      label: row.label || '',
      region_code: row.region_code || '',
      city: row.city || '',
      district: row.district || ''
    });
  }

  function sameTerritory(a, b) {
    return Core.territoryKey(a) === Core.territoryKey(b);
  }

  function CompareSection(props) {
    var data = props.data || {};
    var meta = props.meta;
    var filters = props.filters || {};
    var view = props.view || {};
    var mode = view.compareMode === 'territories' ? 'territories' : 'group';
    var groupBy = view.compareGroup || 'region';
    var territories = Array.isArray(view.compareTerritories) ? view.compareTerritories : [];
    var idle = !!props.idle;
    var pagination = props.pagination || null;
    var allOptions = Core.buildFilterOptions(meta, null, false, Core.DEFAULT_FILTERS);
    var metaReady = meta != null;

    var pickState = React.useState({ region: '', city: '', district: '' });
    var pick = pickState[0];
    var setPick = pickState[1];
    var feedbackState = React.useState('');
    var feedback = feedbackState[0];
    var setFeedback = feedbackState[1];

    function changePick(field, value) {
      var next = Object.assign({}, pick);
      next[field] = value;
      if (field === 'region') { next.city = ''; next.district = ''; }
      if (field === 'city') { next.district = ''; }
      setPick(next);
      setFeedback('');
    }

    function pickerTerritory() {
      if (!pick.region && !pick.city && !pick.district) return null;
      var regionLabel = pick.region ? Core.optionLabel(allOptions.regions, pick.region, pick.region) : '';
      var cityLabel = pick.city || '';
      var districtLabel = pick.district || '';
      var labelParts = Core.unique([regionLabel, cityLabel, districtLabel].filter(Boolean));
      return Core.cleanTerritory({
        label: labelParts.join(' · '),
        region_code: pick.region,
        city: pick.city,
        district: pick.district
      });
    }

    function addPick() {
      if (territories.length >= Core.MAX_COMPARE_TERRITORIES) {
        setFeedback('Можно сравнить не более 4 территорий.');
        return;
      }
      var t = pickerTerritory();
      if (!t) {
        setFeedback('Выберите регион, город и/или район.');
        return;
      }
      if (territories.some(function (item) { return sameTerritory(item, t); })) {
        setFeedback('Такая территория уже добавлена в сравнение.');
        return;
      }
      setFeedback('');
      setPick({ region: pick.region, city: '', district: '' });
      if (typeof props.onViewChange === 'function') {
        props.onViewChange({ compareMode: 'territories', compareTerritories: territories.concat([t]) });
      }
    }

    function removeTerritory(t) {
      var next = territories.filter(function (item) { return !sameTerritory(item, t); });
      setFeedback('');
      if (typeof props.onViewChange === 'function') props.onViewChange({ compareTerritories: next });
    }

    function addFromRow(row) {
      if (territories.length >= Core.MAX_COMPARE_TERRITORIES) {
        setFeedback('Можно сравнить не более 4 территорий.');
        return;
      }
      var t = compareTerritoryFromRow(row);
      if (!t) return;
      if (territories.some(function (item) { return sameTerritory(item, t); })) {
        setFeedback('Территория уже добавлена в сравнение.');
        return;
      }
      setFeedback('');
      if (typeof props.onViewChange === 'function') {
        props.onViewChange({ compareMode: 'territories', compareTerritories: territories.concat([t]) });
      }
    }

    var comparable = !idle && data && data.comparable !== false && (data.comparable === true || Core.isComparableFilters(filters));
    var currency = data.currency || filters.currency || 'RUB';
    var unit = data.unit || '';
    var unitLabel = Core.responseUnitLabel(data) || '—';
    var rows = Array.isArray(data.rows) ? data.rows : [];
    var message = data.message ? Core.warningText(data.message) : '';
    var showMessage = !!message && (comparable || !/смешан|несопоставим/i.test(message));
    var warnings = Core.normalizeWarnings(data.warnings).filter(function (text) { return !Core.isBackfillWarning(text); });
    var groupOptions = [
      { value: 'region', label: 'Регионы' },
      { value: 'city', label: 'Города' },
      { value: 'district', label: 'Районы' }
    ];

    var controlsCard = h('div', { className: 'ock-card an-compare-controls' },
      h('div', { className: 'an-compare-controls__head' },
        h('div', null,
          h('h2', { className: 'an-block-title' }, 'Параметры сравнения'),
          h('p', { className: 'small muted an-filters__lead' }, 'До 4 выбранных территорий или автоматическая группировка по региону, городу или району. Фильтры и период — общие.')
        ),
        h('div', { className: 'an-seg', role: 'group', 'aria-label': 'Режим сравнения' },
          h(P.Button, {
            size: 'sm', variant: mode === 'group' ? 'primary' : 'secondary', 'aria-pressed': mode === 'group' ? 'true' : 'false',
            'data-cmp-mode': 'group', onClick: function () { if (typeof props.onViewChange === 'function') props.onViewChange({ compareMode: 'group' }); }
          }, 'По группировке'),
          h(P.Button, {
            size: 'sm', variant: mode === 'territories' ? 'primary' : 'secondary', 'aria-pressed': mode === 'territories' ? 'true' : 'false',
            'data-cmp-mode': 'territories', onClick: function () { if (typeof props.onViewChange === 'function') props.onViewChange({ compareMode: 'territories' }); }
          }, 'Выбранные территории')
        )
      ),
      mode === 'group'
        ? h('div', { className: 'an-compare-controls__body' },
            h('div', { className: 'an-compare-group-field' },
              h(P.Select, {
                id: 'analytics-compare-group', label: 'Группировать по',
                value: groupBy, options: groupOptions,
                onChange: function (event) {
                  if (typeof props.onViewChange === 'function') props.onViewChange({ compareGroup: event.target.value });
                }
              })
            ),
            h('p', { className: 'small muted an-compare-controls__hint' },
              'Можно добавить до 4 территорий из таблицы кнопкой «В сравнение» — тогда откроется режим выбранных территорий.'
            )
          )
        : h('div', { className: 'an-compare-controls__body an-compare-picker' },
            h('div', { className: 'an-compare-picker__grid' },
              h(P.Select, {
                id: 'analytics-compare-region', label: 'Регион',
                value: pick.region, options: allOptions.regions,
                onChange: function (event) { changePick('region', event.target.value); }
              }),
              h(P.Select, {
                id: 'analytics-compare-city', label: 'Город',
                value: pick.city, options: allOptions.cities,
                onChange: function (event) { changePick('city', event.target.value); }
              }),
              h(P.Select, {
                id: 'analytics-compare-district', label: 'Район',
                value: pick.district, options: allOptions.districts,
                onChange: function (event) { changePick('district', event.target.value); }
              }),
              h(P.Button, {
                id: 'analytics-compare-add', variant: 'secondary',
                iconLeft: h(P.Icon, { name: 'plus', size: 16 }),
                disabled: territories.length >= Core.MAX_COMPARE_TERRITORIES || (!pick.region && !pick.city && !pick.district),
                onClick: addPick
              }, 'Добавить территорию')
            ),
            h('p', { className: 'small muted an-compare-controls__hint' },
              'Территория задаётся выбранными полями: только регион, город или район, либо их комбинация. Списки — из meta; сервер считает каждую территорию с теми же фильтрами.'
            ),
            h('div', { className: 'an-compare-chips-row' },
              h('div', { className: 'small' },
                h('span', { className: 'strong' }, 'Выбрано: '), territories.length + ' из ' + Core.MAX_COMPARE_TERRITORIES
              ),
              territories.length
                ? h('ul', { className: 'an-chips', 'aria-label': 'Выбранные территории' }, territories.map(function (t) {
                    return h('li', { key: Core.territoryKey(t), className: 'an-chip' },
                      h('span', { className: 'an-chip__label' }, t.label || territoryLabel(t, meta)),
                      h(P.IconButton, {
                        size: 'sm', 'aria-label': 'Убрать территорию ' + (t.label || territoryLabel(t, meta)),
                        onClick: function () { removeTerritory(t); }
                      }, h(P.Icon, { name: 'x', size: 14 }))
                    );
                  }))
                : h('span', { className: 'small muted' }, 'Территории ещё не добавлены.')
            ),
          )
    );

    if (idle) {
      return h('div', { className: 'an-stack' },
        controlsCard,
        h(EmptyPanel, {
          icon: 'git-compare',
          title: 'Выберите территории для сравнения',
          text: 'Добавьте до четырёх территорий через селекторы выше или выберите режим «По группировке», чтобы сравнить регионы, города или районы автоматически.'
        })
      );
    }

    var serverPaging = !!pagination;
    var tableRows = rows;
    var barRows = serverPaging ? rows.slice(0, Core.PAGE_SIZE) : rows;
    var apiRowsForBars = barRows;

    var barUseUnit = false;
    var barUsePrice = false;
    if (comparable) {
      barUseUnit = apiRowsForBars.some(function (row) { return Core.num(row.median_unit_price) !== null; });
      barUsePrice = !barUseUnit && apiRowsForBars.some(function (row) { return Core.num(row.median_price) !== null; });
    }

    var barCard = null;
    if (!rows.length) {
      barCard = null;
    } else if (comparable && !barUseUnit && !barUsePrice) {
      barCard = h(P.Card, { title: 'Сравнительные бары', className: 'an-card' },
        h(P.EmptyState, { icon: 'bar-chart-3', title: 'Нет ценовых данных для баров', text: 'У территорий текущей выборки нет рассчитанных медиан. Таблица ниже показывает количества и статус достаточности.' })
      );
    } else {
      var barItems;
      if (!comparable) {
        barItems = apiRowsForBars.map(function (row, index) {
          return {
            key: (row.key || row.label || index) + '-' + index,
            label: territoryLabel(row, meta),
            value: Core.num(row.listings),
            displayValue: Core.fmtInt(row.listings) + ' объявл.',
            meta: 'выборка: ' + Core.fmtInt(row.sample_size)
          };
        }).sort(function (a, b) { return (b.value || 0) - (a.value || 0); }).slice(0, 8);
      } else {
        var valueKey = barUseUnit ? 'median_unit_price' : 'median_price';
        barItems = apiRowsForBars.filter(function (row) { return Core.num(row[valueKey]) !== null; }).map(function (row, index) {
          return {
            key: (row.key || row.label || index) + '-' + index,
            label: territoryLabel(row, meta),
            value: Core.num(row[valueKey]),
            displayValue: barUseUnit
              ? Core.fmtUnit(row.median_unit_price, unit, currency, unitLabel)
              : Core.fmtPrice(row.median_price, currency),
            meta: Core.fmtInt(row.listings) + ' объявл. · выборка: ' + Core.fmtInt(row.sample_size)
          };
        }).sort(function (a, b) { return (b.value || 0) - (a.value || 0); }).slice(0, 8);
      }
      var omittedCount = Math.max(0, apiRowsForBars.length - barItems.length);
      var barTitle = !comparable
        ? 'Сравнение по числу объявлений'
        : barUseUnit ? 'Сравнение медиан удельной цены' : 'Сравнение медиан цены';
      barCard = h(P.Card, { title: barTitle, className: 'an-card' },
        h('p', { className: 'an-card-note small muted' },
          comparable
            ? (barUseUnit ? 'Медиана удельной цены, ' + unitLabel + '. ' : 'Медиана цены, ' + Core.currencySymbol(currency) + '. ') +
              'Цены предложения, не сделки. Бары — по строкам текущей выборки/страницы (поиск и сортировка таблицы на них не влияют).'
            : 'Ценовые показатели для смешанной выборки не рассчитываются; сравнивается число объявлений и достаточность выборки.'
        ),
        h(Charts.HorizontalBars, {
          items: barItems,
          ariaLabel: barTitle + ': ' + barItems.map(function (item) { return item.label + ' — ' + item.displayValue; }).join('; ')
        }),
        omittedCount > 0
          ? h('p', { className: 'small muted an-card-note' }, 'Не показано на барах: ' + omittedCount + ' (нет ценовой медианы или сверх первых 8 строк).')
          : null
      );
    }

    var territoryColumns = [
      {
        key: 'territory', header: 'Территория', defaultDir: 'asc',
        sortValue: function (row) { return territoryLabel(row, meta); },
        render: function (row) {
          var label = territoryLabel(row, meta);
          return h('div', null,
            h('div', { className: 'strong an-territory-name' }, label),
            (row.region_code || row.city || row.district)
              ? h('div', { className: 'small muted' }, [row.region_code, row.city, row.district].filter(Boolean).join(' · '))
              : null
          );
        }
      },
      { key: 'listings', header: 'Объявлений', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.listings); } }
    ];
    if (comparable) {
      territoryColumns.push({
        key: 'median_price', header: 'Медиана цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.median_price); },
        render: function (row) { return Core.fmtPrice(row.median_price, currency); }
      });
      territoryColumns.push({
        key: 'median_unit_price', header: 'Медиана уд. цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.median_unit_price); },
        render: function (row) { return Core.fmtUnit(row.median_unit_price, unit, currency, unitLabel); }
      });
      territoryColumns.push({
        key: 'p25p75_unit', header: 'P25–P75 уд. цены', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.p25_unit_price); },
        render: function (row) { return fmtRange(row.p25_unit_price, row.p75_unit_price, function (v) { return Core.fmtUnit(v, unit, currency, unitLabel); }); }
      });
    }
    territoryColumns.push({ key: 'sample_size', header: 'Выборка', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.sample_size); } });
    territoryColumns.push({
      key: 'sufficient', header: 'Достаточно', align: 'center', numeric: true,
      sortValue: function (row) { return row.sufficient === true ? 1 : row.sufficient === false ? 0 : -1; },
      render: function (row) { return sufficientBadge(row.sufficient); }
    });
    if (mode === 'group') {
      territoryColumns.push({
        key: 'compare_action', header: 'В сравнение', sortable: false, align: 'right',
        render: function (row) {
          var t = compareTerritoryFromRow(row);
          var already = !!t && territories.some(function (item) { return sameTerritory(item, t); });
          var full = territories.length >= Core.MAX_COMPARE_TERRITORIES;
          var noFields = !(row.region_code || row.city || row.district);
          var disabled = !t || already || full || noFields;
          var title = !t || noFields ? 'У строки нет полей территории для сравнения' : already ? 'Территория уже в сравнении' : full ? 'Достигнут лимит 4 территории' : 'Добавить территорию в сравнение';
          return h(P.Button, {
            size: 'sm', variant: already ? 'ghost' : 'secondary',
            iconLeft: h(P.Icon, { name: already ? 'check' : 'plus', size: 14 }),
            disabled: disabled, title: title,
            'aria-label': 'Добавить территорию ' + territoryLabel(row, meta) + ' в сравнение',
            'data-add-territory': row.key || row.label || '',
            onClick: function () { addFromRow(row); }
          }, already ? 'Добавлено' : 'В сравнение');
        }
      });
    }

    var tableCard = h(P.Card, { title: 'Сравнение территорий', className: 'an-card an-compare-table-card' },
      !comparable
        ? h('p', { className: 'an-card-note small muted' }, 'Ценовые колонки скрыты: выборка несопоставима. В таблице — объявления, выборка и достаточность.')
        : null,
      (serverPaging || mode === 'territories')
        ? h('p', { className: 'an-card-note small muted' },
            serverPaging
              ? 'Серверная пагинация включена: limit/offset передаются в запрос. Поиск и сортировка применяются к загруженным строкам (сервер отдаёт не более 50 строк за запрос).'
              : 'Показаны выбранные территории (до 4). Поиск и сортировка работают по загруженному набору.'
          )
        : h('p', { className: 'an-card-note small muted' },
            'Сервер не вернул total/has_more — включена клиентская постраничная навигация по загруженным строкам (до ' + Core.COMPARE_INITIAL_LIMIT + ').'
          ),
      rows.length
        ? h(Tables.DataTable, {
            rows: rows,
            columns: territoryColumns,
            getRowKey: function (row, index) { return [row.key || row.region_code || '', row.city || '', row.district || '', index].join('|'); },
            searchText: function (row) { return [territoryLabel(row, meta), row.region_code, row.city, row.district, row.key].join(' '); },
            searchPlaceholder: 'Поиск по территории',
            searchLabel: 'Поиск по территориям сравнения',
            pageSize: Core.PAGE_SIZE,
            caption: 'Сравнение территорий по объявлениям, медианам, P25–P75, выборке и достаточности',
            ariaLabel: 'Таблица сравнения территорий',
            minWidth: comparable ? 1020 : 680,
            externalPagination: pagination || undefined,
            empty: h(P.EmptyState, { icon: 'git-compare', title: 'Нет строк для сравнения', text: 'По выбранным территориям и фильтрам нет данных. Измените состав территорий или сбросьте фильтры.', action: props.onReset ? h(P.Button, { variant: 'secondary', onClick: props.onReset }, 'Сбросить фильтры') : null })
          })
        : h(P.EmptyState, {
            icon: 'git-compare',
            title: mode === 'territories' ? 'По выбранным территориям нет данных' : 'Нет территорий для сравнения',
            text: mode === 'territories'
              ? 'Сервер не вернул строки для выбранных территорий и фильтров. Измените состав территорий или фильтры.'
              : 'Для выбранной группировки и фильтров строки не вернулись. Смените группировку или сбросьте фильтры.',
            action: props.onReset ? h(P.Button, { variant: 'secondary', onClick: props.onReset }, 'Сбросить фильтры') : null
          })
    );

    return h('div', { className: 'an-stack' },
      controlsCard,
      showMessage ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
      h(Filters.WarningsList, { warnings: warnings }),
      feedback ? h('p', { className: 'small an-compare-feedback', role: 'status', 'aria-live': 'polite' }, feedback) : null,
      barCard,
      tableCard
    );
  }

  /* ------------------------------------------------------------------ */
  /* 5. Liquidity                                                       */
  /* ------------------------------------------------------------------ */

  function LiquiditySection(props) {
    var data = props.data || {};
    var filters = props.filters || {};
    var listings = Core.num(data.listings);
    var buckets = Array.isArray(data.duration_buckets) ? data.duration_buckets : [];
    var hasAny = !(listings !== null && listings === 0) && ((listings !== null && listings > 0) ||
      Core.num(data.avg_duration_days) !== null || Core.num(data.median_duration_days) !== null ||
      buckets.length > 0 || Core.num(data.price_cut_listings) !== null || Core.num(data.price_changed_listings) !== null);
    var disclaimer = data.disclaimer || 'Наблюдение за объявлением; исчезновение не равно подтверждённой продаже.';
    var insufficient = data.insufficient === true || (data.insufficient == null && listings !== null && listings < 30);
    var warnings = Core.normalizeWarnings(data.warnings).filter(function (text) {
      return !Core.isBackfillWarning(text) && !(insufficient && /Недостаточно данных для оценки ликвидности/i.test(text));
    });
    var message = data.message ? Core.warningText(data.message) : '';

    var disclaimerBanner = h(P.Banner, { tone: 'info', title: 'Наблюдение, а не подтверждённая продажа', className: 'an-liquidity-disclaimer' },
      h('div', null, disclaimer, ' Показатели ликвидности описывают поведение объявлений в когорте и не являются подтверждёнными сделками.')
    );

    if (!hasAny) {
      return h('div', { className: 'an-stack' },
        disclaimerBanner,
        h(Filters.WarningsList, { warnings: warnings }),
        h(EmptyPanel, {
          icon: 'activity',
          title: 'Нет данных о ликвидности',
          text: 'За выбранный период и фильтры не нашлось объявлений для когорты ликвидности. Измените период или сбросьте фильтры.',
          onReset: props.onReset
        })
      );
    }

    var bucketTotal = 0;
    var bucketHasTotal = false;
    buckets.forEach(function (b) {
      var n = Core.num(b && b.count);
      if (n !== null) { bucketHasTotal = true; bucketTotal += n; }
    });

    var kpiItems = [
      {
        key: 'listings', label: 'Объявлений в когорте', value: Core.fmtInt(listings),
        hint: 'когорта по первому наблюдению (first_observed_at) в периоде'
      },
      {
        key: 'avg_duration', label: 'Средняя длительность наблюдения', value: fmtDays(data.avg_duration_days),
        hint: 'дней от первого до последнего наблюдения'
      },
      {
        key: 'median_duration', label: 'Медианная длительность', value: fmtDays(data.median_duration_days),
        hint: 'P25–P75: ' + fmtDays(data.p25_duration_days) + ' – ' + fmtDays(data.p75_duration_days)
      },
      {
        key: 'price_cut_share', label: 'Доля снижения цены', value: Core.fmtShare(data.price_cut_share),
        hint: 'снижали цену: ' + Core.fmtInt(data.price_cut_listings) + ' ' + Core.plural(data.price_cut_listings, 'объявление', 'объявления', 'объявлений')
      },
      {
        key: 'avg_cut', label: 'Средний размер снижения', value: Core.fmtPercent(data.avg_cut_pct, 1),
        hint: 'медианное снижение: ' + Core.fmtPercent(data.median_cut_pct, 1)
      },
      {
        key: 'price_changed', label: 'Изменения цены', value: Core.fmtInt(data.price_changed_listings),
        hint: 'доля от когорты: ' + Core.fmtShare(data.price_changed_share)
      }
    ];

    var bucketColumns = [
      {
        key: 'bucket', header: 'Корзина длительности', defaultDir: 'asc',
        sortValue: function (row) { return String(row.key); },
        render: function (row) { return h('span', { className: 'strong' }, row.key); }
      },
      {
        key: 'count', header: 'Объявлений', align: 'right', numeric: true,
        sortValue: function (row) { return Core.num(row.count); },
        render: function (row) { return Core.fmtInt(row.count); }
      }
    ];

    var priceCutBody = h('div', { className: 'an-pricecut' },
      h('p', { className: 'an-card-note small muted' },
        'Снижение и изменение цены — по наблюдениям за объявлениями в когорте. Это не подтверждённые сделки и не срок экспозиции до продажи.'
      ),
      Core.num(data.price_cut_share) !== null
        ? h(P.ProgressBar, {
            value: Core.clamp(Core.shareToPercent(data.price_cut_share), 0, 100),
            label: 'Снижали цену',
            tone: 'warning',
            ariaLabel: 'Доля объявлений, снизивших цену'
          })
        : h('p', { className: 'small muted' }, 'Доля снижения: нет данных'),
      Core.num(data.price_changed_share) !== null
        ? h(P.ProgressBar, {
            value: Core.clamp(Core.shareToPercent(data.price_changed_share), 0, 100),
            label: 'Цена менялась',
            tone: 'brand',
            ariaLabel: 'Доля объявлений, у которых менялась цена'
          })
        : h('p', { className: 'small muted' }, 'Доля изменений цены: нет данных'),
      h(P.DetailList, {
        items: [
          { label: 'Снижали цену', value: Core.fmtInt(data.price_cut_listings) + ' объявл. · ' + Core.fmtShare(data.price_cut_share) },
          { label: 'Средний размер снижения', value: Core.fmtPercent(data.avg_cut_pct, 1) },
          { label: 'Медианный размер снижения', value: Core.fmtPercent(data.median_cut_pct, 1) },
          { label: 'Цена менялась', value: Core.fmtInt(data.price_changed_listings) + ' объявл. · ' + Core.fmtShare(data.price_changed_share) }
        ]
      })
    );

    var bucketsCardBody;
    if (!buckets.length) {
      bucketsCardBody = h(P.EmptyState, { icon: 'bar-chart-3', title: 'Корзины длительности не вернулись', text: 'Сервер не передал duration_buckets для этой когорты.' });
    } else {
      bucketsCardBody = h(React.Fragment, null,
        h(Charts.DurationHistogram, { buckets: buckets }),
        h('p', { className: 'an-card-note small muted' },
          'Гистограмма построена по duration_buckets с сервера. Доля в подсказке — от суммы по показанным корзинам' +
          (bucketHasTotal && bucketTotal > 0 ? ' (' + Core.fmtInt(bucketTotal) + ' объявлений).' : '.')
        )
      );
    }

    return h('div', { className: 'an-stack' },
      disclaimerBanner,
      message ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
      insufficient
        ? h(P.Banner, { tone: 'warning', title: 'Выборка недостаточна для устойчивых выводов' },
            'В когорте ' + Core.fmtIntNoData(listings) + ' ' + Core.plural(listings, 'объявление', 'объявления', 'объявлений') + ' — меньше порога 30. Показатели описательные; не делайте на их основе категоричных выводов.')
        : null,
      h(Filters.WarningsList, { warnings: warnings }),
      h(KpiGrid, { items: kpiItems, className: 'an-kpi-grid--three', ariaLabel: 'Показатели ликвидности' }),
      h('div', { className: 'an-overview-grid' },
        h(P.Card, { title: 'Длительность наблюдения', className: 'an-card' }, bucketsCardBody),
        h(P.Card, { title: 'Снижение цены (price cut)', className: 'an-card an-pricecut-card' }, priceCutBody)
      ),
      buckets.length
        ? h(P.Card, { title: 'Корзины длительности', className: 'an-card' },
            h(Tables.DataTable, {
              rows: buckets,
              columns: bucketColumns,
              getRowKey: function (row, index) { return String(row.key) + '|' + index; },
              searchText: function (row) { return String(row.key || ''); },
              searchPlaceholder: 'Поиск по корзине',
              searchLabel: 'Поиск по корзинам длительности',
              pageSize: 6,
              caption: 'Корзины длительности наблюдения и число объявлений',
              ariaLabel: 'Таблица корзин длительности',
              empty: h(P.EmptyState, { icon: 'table-2', title: 'Корзины не вернулись', text: 'Сервер не передал duration_buckets.' })
            }),
            h('p', { className: 'an-card-note small muted' }, 'Порядок корзин — как в ответе сервера; сортировка доступна по заголовкам столбцов.')
          )
        : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* 6. Quality                                                         */
  /* ------------------------------------------------------------------ */

  var COMPLETENESS_DEFS = [
    { key: 'price', title: 'Цена', knownKey: 'priced', missingKey: 'missing_price', note: 'Заполненное поле цены' },
    { key: 'area', title: 'Площадь', knownKey: 'area_valid', missingKey: 'missing_area', note: 'Корректная площадь' },
    { key: 'coords', title: 'Координаты', knownKey: 'coords_valid', missingKey: 'missing_coords', note: 'Корректные координаты' },
    { key: 'rooms', title: 'Комнатность', knownKey: 'rooms_known', missingKey: 'missing_rooms', note: 'Известное число комнат' },
    { key: 'year', title: 'Год постройки', knownKey: 'year_built_known', missingKey: 'missing_year_built', note: 'Известный год постройки' },
    { key: 'walls', title: 'Стены', knownKey: 'walls_known', missingKey: 'missing_walls', note: 'Известный материал стен' },
    { key: 'condition', title: 'Состояние', knownKey: 'condition_known', missingKey: 'missing_condition', note: 'Известное состояние' }
  ];

  var ANOMALY_DEFS = [
    { key: 'price_anomaly', label: 'Аномалии цены' },
    { key: 'price_per_m2_anomaly', label: 'Аномалии уд. цены' },
    { key: 'area_anomaly', label: 'Аномалии площади' },
    { key: 'rooms_anomaly', label: 'Аномалии комнатности' },
    { key: 'iqr_outliers', label: 'IQR-выбросы' }
  ];

  function QualitySection(props) {
    var data = props.data || {};
    var meta = props.meta;
    var filters = props.filters || {};
    var listings = Core.num(data.listings);
    var warningsRaw = data.warnings;
    var warnings = Core.normalizeWarnings(warningsRaw);
    var sources = Array.isArray(data.sources) ? data.sources : [];
    var anomalies = data.anomalies && typeof data.anomalies === 'object' ? data.anomalies : {};
    var bf = data.backfill && typeof data.backfill === 'object' ? data.backfill : {};
    var message = data.message ? Core.warningText(data.message) : '';

    var hasAny = data && Object.keys(data).length > 0 && !(listings === 0 && !sources.length && Object.keys(anomalies).length === 0 && !data.backfill);
    if (!hasAny || listings === 0) {
      return h('div', { className: 'an-stack' },
        message ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
        h(Filters.WarningsList, { warnings: warnings }),
        h(EmptyPanel, {
          icon: 'shield-check',
          title: 'Нет данных для оценки качества',
          text: 'По выбранным фильтрам объявлений нет, поэтому полноту и аномалии оценить нельзя. Измените фильтры или сбросьте их.',
          onReset: props.onReset
        })
      );
    }

    var completenessCards = COMPLETENESS_DEFS.map(function (def) {
      var known = Core.num(data[def.knownKey]);
      var missing = Core.num(data[def.missingKey]);
      var total = listings;
      if (known === null && missing !== null && total !== null) known = Math.max(0, total - missing);
      var pct = known !== null && total !== null && total > 0 ? (known / total) * 100 : null;
      if (pct !== null) pct = Core.clamp(pct, 0, 100);
      var pctText = pct === null ? 'нет данных' : Core.fmtPercent(pct, 1);
      return h('article', {
        key: def.key,
        className: 'an-completeness' + (pct === null ? ' an-completeness--unknown' : ''),
        title: def.title + ': доля заполненных = ' + def.knownKey + ' / listings. ' + def.note + '.'
      },
        h('div', { className: 'an-completeness__head' },
          h('h3', { className: 'an-completeness__title' }, def.title),
          pct !== null ? h('span', { className: 'an-completeness__pct' }, pctText) : h('span', { className: 'an-completeness__pct an-completeness__pct--unknown' }, 'нет данных')
        ),
        pct !== null
          ? h(P.ProgressBar, {
              value: pct,
              showValue: false,
              tone: pct < 80 ? 'warning' : 'brand',
              ariaLabel: 'Полнота поля «' + def.title + '»: ' + pctText
            })
          : null,
        h('div', { className: 'an-completeness__counts small' },
          h('div', null, 'Заполнено: ', h('span', { className: 'strong' }, Core.fmtCountOrNoData(known)), total !== null ? ' из ' + Core.fmtInt(total) : ''),
          h('div', null, 'Пропущено: ', h('span', { className: 'strong' }, Core.fmtCountOrNoData(missing)))
        )
      );
    });

    var anomalyTiles = ANOMALY_DEFS.map(function (def) {
      var value = Core.countValue(anomalies[def.key]);
      return h('div', { key: def.key, className: 'an-anomaly' },
        h('div', { className: 'an-anomaly__label small muted' }, def.label),
        h('div', { className: 'an-anomaly__value' + (value === null ? ' an-anomaly__value--unknown' : '') }, Core.fmtCountOrNoData(value))
      );
    });

    var duplicates = Core.countValue(data.potential_duplicates);
    var problemItems = [
      { label: 'Некорректные координаты', value: Core.fmtCountOrNoData(Core.countValue(data.invalid_coords)) },
      { label: 'Непозитивная цена', value: Core.fmtCountOrNoData(Core.countValue(data.nonpositive_price)) },
      { label: 'Непозитивная площадь', value: Core.fmtCountOrNoData(Core.countValue(data.nonpositive_area)) }
    ];

    var sourceRows = sources.map(function (source) {
      return {
        source_code: source && source.source_code != null ? String(source.source_code) : '',
        count: source && source.count
      };
    });
    var sourceColumns = [
      {
        key: 'source_code', header: 'Источник', defaultDir: 'asc',
        sortValue: function (row) { return row.source_code; },
        render: function (row) {
          var label = row.source_code ? Core.labelFor('source_code', row.source_code, meta) : '';
          return h('div', null,
            h('div', { className: 'strong' }, label || row.source_code || 'Без кода'),
            label && label !== row.source_code ? h('div', { className: 'small muted mono' }, row.source_code) : null
          );
        }
      },
      { key: 'count', header: 'Объявлений', align: 'right', numeric: true, render: function (row) { return Core.fmtInt(row.count); } }
    ];

    var monthsText;
    var mwd = Core.num(data.months_with_data);
    var mt = Core.num(data.months_total);
    if (mwd !== null && mt !== null) monthsText = Core.fmtInt(mwd) + ' из ' + Core.fmtInt(mt);
    else if (mwd !== null) monthsText = Core.fmtInt(mwd);
    else monthsText = 'нет данных';

    var coverageStats = [
      { label: 'Источников', value: Array.isArray(data.sources) ? Core.fmtInt(sources.length) : 'нет данных' },
      { label: 'Регионов охвачено', value: Core.fmtCountOrNoData(data.regions_covered) },
      { label: 'Городов охвачено', value: Core.fmtCountOrNoData(data.cities_covered) },
      { label: 'Месяцев с данными', value: monthsText }
    ];

    var coverageCard = h(P.Card, { title: 'Охват источников и территорий', className: 'an-card' },
      h('div', { className: 'an-stat-grid' }, coverageStats.map(function (item) {
        return h('div', { key: item.label, className: 'an-stat' },
          h('div', { className: 'an-stat__label small muted' }, item.label),
          h('div', { className: 'an-stat__value' }, item.value)
        );
      })),
      Core.num(data.months_with_data) !== null || Core.num(data.months_total) !== null
        ? h('p', { className: 'an-card-note small muted' },
            'Месяцы с данными: ' + monthsText + '. Период наблюдений: ' + Core.fmtDateNoData(data.first_observed_at) + ' — ' + Core.fmtDateNoData(data.last_observed_at) + '.'
          )
        : null,
      sources.length
        ? h(Tables.DataTable, {
            rows: sourceRows,
            columns: sourceColumns,
            getRowKey: function (row, index) { return (row.source_code || 'source') + '|' + index; },
            searchText: function (row) { return [row.source_code, Core.labelFor('source_code', row.source_code, meta)].join(' '); },
            searchPlaceholder: 'Поиск по источнику',
            searchLabel: 'Поиск по источникам',
            pageSize: 6,
            initialSort: { key: 'count', dir: 'desc' },
            caption: 'Источники данных и число объявлений',
            ariaLabel: 'Таблица источников данных',
            empty: h(P.EmptyState, { icon: 'database', title: 'Источники не вернулись', text: 'Сервер не передал sources.' })
          })
        : h(P.EmptyState, { icon: 'database', title: 'Источники не указаны', text: 'Сервер не вернул список источников для этой выборки.' })
    );

    var progress = Core.num(bf.progress_percent);
    var doneTasks = Core.num(bf.done_tasks);
    var totalTasks = Core.num(bf.total_tasks);
    var runningValue = bf.running == null ? 'нет данных' : (bf.running ? 'да' : 'нет');
    var backfillItems = [
      { label: 'Ожидается строк', value: Core.fmtCountOrNoData(bf.expected_rows) },
      { label: 'Задач выполнено', value: doneTasks !== null || totalTasks !== null ? (Core.fmtIntNoData(doneTasks) + ' из ' + Core.fmtIntNoData(totalTasks)) : 'нет данных' },
      { label: 'В работе', value: runningValue },
      { label: 'В очереди', value: Core.fmtCountOrNoData(bf.pending) },
      { label: 'Ошибок', value: Core.fmtCountOrNoData(bf.failed) },
      { label: 'Последнее наблюдение (backfill)', value: Core.fmtDateTimeNoData(bf.latest_observed_at) }
    ];
    var timeItems = [
      { label: 'latest_observed_at', value: Core.fmtDateTimeNoData(data.latest_observed_at || (data.backfill && data.backfill.latest_observed_at) || (data.coverage && data.coverage.latest_observed_at)) },
      { label: 'last_observed_at', value: Core.fmtDateTimeNoData(data.last_observed_at) },
      { label: 'latest_ingested_at', value: Core.fmtDateTimeNoData(data.latest_ingested_at) },
      { label: 'mart_rebuilt_at', value: Core.fmtDateTimeNoData(data.mart_rebuilt_at) },
      { label: 'latest_rebuilt_at', value: Core.fmtDateTimeNoData(data.latest_rebuilt_at) },
      { label: 'first_observed_at', value: Core.fmtDateTimeNoData(data.first_observed_at) }
    ];

    var backfillCard = h(P.Card, { title: 'Backfill и актуальность', className: 'an-card' },
      h('div', { className: 'an-quality-timeline' },
        h('div', { className: 'an-quality-timeline__col' },
          h('h3', { className: 'an-subtitle' }, 'Заполнение витрин'),
          progress !== null
            ? h(P.ProgressBar, {
                value: Core.clamp(progress, 0, 100),
                label: 'Прогресс backfill',
                tone: progress < 99.95 ? 'warning' : 'brand',
                ariaLabel: 'Прогресс backfill витрин'
              })
            : h('p', { className: 'small muted' }, 'Прогресс backfill: нет данных'),
          h('p', { className: 'an-card-note small muted' },
            progress !== null && progress < 99.95
              ? 'Backfill не завершён: данные могут быть неполными. Полнота выборки видна в карточках выше.'
              : progress !== null
                ? 'Backfill по данным сервера завершён на 100%.'
                : 'Сервер не передал прогресс backfill — показано «нет данных».'
          ),
          h(P.DetailList, { items: backfillItems })
        ),
        h('div', { className: 'an-quality-timeline__col' },
          h('h3', { className: 'an-subtitle' }, 'Время обновления'),
          h(P.DetailList, { items: timeItems }),
          h('p', { className: 'an-card-note small muted' },
            'Витрина: mart_rebuilt_at / latest_rebuilt_at. Если поле не пришло — показывается «нет данных», а не подставной ноль.'
          )
        )
      )
    );

    var warningsNode;
    if (warningsRaw == null) {
      warningsNode = h('p', { className: 'small muted' }, 'нет данных');
    } else if (!warnings.length) {
      warningsNode = h('p', { className: 'small muted' }, 'Предупреждений нет.');
    } else {
      warningsNode = h('ul', { className: 'an-warning-list' }, warnings.map(function (text, index) {
        return h('li', { key: index },
          h('span', { className: 'an-warning-icon', 'aria-hidden': 'true' }, h(P.Icon, { name: 'triangle-alert', size: 15 })),
          h('span', null, text)
        );
      }));
    }

    var duplicatesText = duplicates === null ? 'нет данных' : Core.fmtInt(duplicates);

    return h('div', { className: 'an-stack' },
      message ? h(P.Banner, { tone: 'info', title: 'Сообщение сервера' }, message) : null,
      h(P.Card, { title: 'Полнота полей', className: 'an-card' },
        h('p', { className: 'an-card-note small muted' },
          'Доля заполненных = число известных значений / число объявлений в выборке (listings). ',
          'Если сервер не вернул поле, показывается «нет данных», а не 0. Карточки не подменяют отсутствующие данные.'
        ),
        h('div', { className: 'an-completeness-grid' }, completenessCards)
      ),
      h('div', { className: 'an-overview-grid' },
        h(P.Card, { title: 'Аномалии и выбросы', className: 'an-card' },
          h('div', { className: 'an-anomaly-grid' }, anomalyTiles),
          h('p', { className: 'an-card-note small muted' },
            'IQR-выбросы определяются по удельной цене правилом Q1 − 1.5·IQR … Q3 + 1.5·IQR; группы меньше 8 наблюдений или с IQR = 0 не фильтруются. ',
            'Исходные наблюдения не удаляются.'
          )
        ),
        h(P.Card, { title: 'Дубли и проблемные значения', className: 'an-card' },
          h('div', { className: 'an-duplicates' },
            h('div', { className: 'an-duplicates__label small muted' }, 'Потенциальные дубли'),
            h('div', { className: 'an-duplicates__value' + (duplicates === null ? ' an-duplicates__value--unknown' : '') }, duplicatesText)
          ),
          h('p', { className: 'an-card-note small muted' },
            'Потенциальные дубли — эвристика сервера; исходные записи не удаляются. Пустое значение показывается как «нет данных».'
          ),
          h(P.DetailList, { items: problemItems }),
          h('p', { className: 'an-card-note small muted' }, 'Проблемные значения учитываются отдельно от аномалий и не удаляются из исходных данных.')
        )
      ),
      coverageCard,
      backfillCard,
      h(P.Card, { title: 'Предупреждения', className: 'an-card' }, warningsNode)
    );
  }

  window.AnalyticsSections = {
    OverviewSection: OverviewSection,
    GeoSection: GeoSection,
    TrendsSection: TrendsSection,
    CompareSection: CompareSection,
    LiquiditySection: LiquiditySection,
    QualitySection: QualitySection
  };
})();
