/* =====================================================================
   Market analytics (legacy MKT-10/MKT-11): KPI, диапазоны по районам,
   экспорт CSV. Данные — market service через BFF (/api/v1/market/...).
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var L = window.Layout;
  var Forms = window.Forms;
  var AppStore = window.AppStore;
  var U = window.U;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  function fmtMoney(value) {
    if (value === null || value === undefined || value === '') return '—';
    var text = String(value);
    var negative = text.charAt(0) === '-';
    if (negative) text = text.slice(1);
    var parts = text.split('.');
    var whole = parts[0].replace(/\B(?=(\d{3})+(?!\d))/g, ' ');
    var fraction = parts[1] ? ',' + parts[1] : '';
    return (negative ? '−' : '') + whole + fraction;
  }

  function fmtInt(value) {
    if (value === null || value === undefined) return '—';
    return String(value).replace(/\B(?=(\d{3})+(?!\d))/g, ' ');
  }

  function AnalyticsScreen() {
    var state = AppStore.useAppStore();
    var [summary, setSummary] = React.useState(null);
    var [districts, setDistricts] = React.useState([]);
    var [series, setSeries] = React.useState(null);
    var [dimension, setDimension] = React.useState('walls');
    var [dimensionData, setDimensionData] = React.useState(null);
    var [currency, setCurrency] = React.useState('');
    var [loading, setLoading] = React.useState(true);
    var [error, setError] = React.useState(null);
    var [exporting, setExporting] = React.useState(false);
    var [tick, setTick] = React.useState(0);
    var [dealType, setDealType] = React.useState('');
    var [propertyType, setPropertyType] = React.useState('');
    var [period, setPeriod] = React.useState('');
    var [currencyFilter, setCurrencyFilter] = React.useState('');

    Forms.useTitle('Аналитика рынка');

    var canRead = AppStore.can('market.read');

    React.useEffect(function () {
      if (!canRead) {
        setLoading(false);
        return undefined;
      }
      var controller = new AbortController();
      setLoading(true);
      setError(null);
      var body = { domain: 'real_estate' };
      if (dealType) body.filters = Object.assign({}, body.filters, { deal_type: dealType });
      if (propertyType) body.filters = Object.assign({}, body.filters, { property_type: propertyType });
      if (period) {
        var from = new Date();
        from.setMonth(from.getMonth() - Number(period));
        body.filters = Object.assign({}, body.filters, { observed_from: from.toISOString().slice(0, 10) });
      }
      // KPI считаем по витрине (быстро на миллионах строк); если фильтры
      // «тонкие» (цена/площадь/гео), витрина ответит 422 — тогда история.
      var summaryRequest = API.post('/market/analytics/aggregated', body, { signal: controller.signal })
        .catch(function (aggError) {
          if (aggError.status === 422) {
            return API.post('/market/analytics', body, { signal: controller.signal });
          }
          throw aggError;
        });
      Promise.all([
        summaryRequest,
        API.post('/market/analytics/districts', body, { signal: controller.signal }),
        API.post('/market/analytics/series', body, { signal: controller.signal }).catch(function () { return null; })
      ])
        .then(function (results) {
          setSummary(results[0] || null);
          setSeries(results[2] || null);
          setDistricts((results[1] && results[1].items) || []);
          setCurrency((results[1] && results[1].currency) || '');
        })
        .catch(function (loadError) {
          if (API.isAbort(loadError)) return;
          setError(loadError);
        })
        .then(function () { if (!controller.signal.aborted) setLoading(false); });
      return function () { controller.abort(); };
    }, [canRead, tick]);

    function downloadCSV() {
      setExporting(true);
      fetch('api/v1/market/analytics/export', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json', Accept: 'text/csv' },
        body: JSON.stringify({ domain: 'real_estate' })
      })
        .then(function (response) {
          if (!response.ok) throw new Error('Не удалось выгрузить CSV (' + response.status + ')');
          return response.blob();
        })
        .then(function (blob) {
          var url = URL.createObjectURL(blob);
          var link = document.createElement('a');
          link.href = url;
          link.download = 'market-analytics.csv';
          document.body.appendChild(link);
          link.click();
          document.body.removeChild(link);
          URL.revokeObjectURL(url);
        })
        .catch(function (downloadError) {
          setError(downloadError);
        })
        .then(function () { setExporting(false); });
    }

    if (!canRead) {
      return h(
        'div',
        { className: 'page' },
        h(P.EmptyState, { title: 'Нет доступа к рыночным данным', description: 'Требуется разрешение market.read.' })
      );
    }

    React.useEffect(function () {
      if (!canRead) return undefined;
      var controller = new AbortController();
      setDimensionData(null);
      var dimBody = { domain: 'real_estate', dimension: dimension };
      if (dealType) dimBody.filters = Object.assign({}, dimBody.filters, { deal_type: dealType });
      if (propertyType) dimBody.filters = Object.assign({}, dimBody.filters, { property_type: propertyType });
      if (period) {
        var dimFrom = new Date();
        dimFrom.setMonth(dimFrom.getMonth() - Number(period));
        dimBody.filters = Object.assign({}, dimBody.filters, { observed_from: dimFrom.toISOString().slice(0, 10) });
      }
      API.post('/market/analytics/dimensions', dimBody, { signal: controller.signal })
        .then(function (result) { setDimensionData(result); })
        .catch(function (error) {
          if (!API.isAbort(error)) setDimensionData({ items: [] });
        });
      return function () { controller.abort(); };
    }, [dimension, canRead, dealType, propertyType, period]);

    var header = h(L.PageHead, {
      title: 'Аналитика рынка',
      subtitle: 'Рыночные наблюдения из ClickHouse: медианы (по витрине), диапазоны по районам и экспорт CSV.',
      actions: [
        h(P.Button, {
          key: 'refresh',
          variant: 'ghost',
          iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }),
          onClick: function () { setTick(tick + 1); }
        }, 'Обновить'),
        h(P.Button, {
          key: 'csv',
          variant: 'secondary',
          iconLeft: h(P.Icon, { name: 'download', size: 16 }),
          loading: exporting,
          onClick: downloadCSV
        }, 'Скачать CSV')
      ]
    });

    if (error) {
      return h('div', { className: 'page' }, header,
        h(P.Banner, { tone: 'danger', title: 'Не удалось загрузить аналитику' },
          h('div', null, error.message || String(error)),
          h('div', { style: { marginTop: 8 } },
            h(P.Button, { variant: 'secondary', onClick: function () { setTick(tick + 1); } }, 'Повторить'))));
    }

    if (loading) {
      return h('div', { className: 'page' }, header, h('div', { className: 'card', style: { padding: 24 } }, h(P.Spinner, null)));
    }

    var s = summary || {};
    var kpis = [
      { label: 'Наблюдений', value: fmtInt(s.count), hint: 'после фильтров' },
      { label: 'Объявлений', value: fmtInt(s.unique_listings), hint: 'уникальных' },
      { label: 'Средняя цена', value: s.avg_price ? fmtMoney(s.avg_price) + (s.currency ? ' ' + s.currency : '') : '—', hint: 'по витрине' },
      { label: 'Медиана цены', value: fmtMoney(s.median_price) + (s.currency ? ' ' + s.currency : ''), hint: 'по выборке' },
      { label: 'Медиана ₽/м²', value: fmtMoney(s.median_price_per_m2), hint: 'доминирующая валюта' },
      { label: 'P25 / P75 ₽/м²', value: fmtMoney(s.p25) + ' / ' + fmtMoney(s.p75), hint: 'квартили' }
    ];

    var filterOptions = [
      { value: '', label: 'Все сделки' },
      { value: 'sale', label: 'Продажа' },
      { value: 'rent', label: 'Аренда' }
    ];
    var propertyOptions = [
      { value: '', label: 'Все типы' },
      { value: 'apartment', label: 'Квартира' },
      { value: 'house', label: 'Дом' },
      { value: 'commercial', label: 'Коммерческое' },
      { value: 'land', label: 'Земля' },
      { value: 'garage', label: 'Гараж' },
      { value: 'room', label: 'Комната' },
      { value: 'parking', label: 'Паркинг' }
    ];
    var periodOptions = [
      { value: '', label: 'Всё время' },
      { value: '12', label: '12 месяцев' },
      { value: '24', label: '24 месяца' },
      { value: '36', label: '36 месяцев' },
      { value: '60', label: '60 месяцев' }
    ];
    var filtersRow = h('div', { className: 'card', style: { padding: 12, marginBottom: 16 } },
      h('div', { className: 'row', style: { gap: 12, flexWrap: 'wrap', alignItems: 'flex-end' } },
        h(P.Select, { id: 'analytics-deal', label: 'Тип сделки', value: dealType, options: filterOptions, onChange: function (e) { setDealType(e.target.value); } }),
        h(P.Select, { id: 'analytics-property', label: 'Тип объекта', value: propertyType, options: propertyOptions, onChange: function (e) { setPropertyType(e.target.value); } }),
        h(P.Select, { id: 'analytics-period', label: 'Период', value: period, options: periodOptions, onChange: function (e) { setPeriod(e.target.value); } }),
        h(P.Select, {
          id: 'analytics-currency',
          label: 'Валюта',
          value: currencyFilter,
          options: [{ value: '', label: 'Любая' }, { value: 'RUB', label: 'RUB' }, { value: 'USD', label: 'USD' }, { value: 'EUR', label: 'EUR' }],
          onChange: function (e) { setCurrencyFilter(e.target.value); }
        }),
        h(P.Button, { variant: 'ghost', onClick: function () { setDealType(''); setPropertyType(''); setPeriod(''); setCurrencyFilter(''); } }, 'Сбросить')));

    var kpiRow = h('div', { className: 'row', style: { gap: 12, flexWrap: 'wrap', marginBottom: 16 } },
      kpis.map(function (kpi) {
        return h('div', { key: kpi.label, className: 'card', style: { padding: 14, minWidth: 180, flex: '1 1 180px' } },
          h('div', { className: 'small muted' }, kpi.label),
          h('div', { className: 'strong', style: { fontSize: 20, marginTop: 4 } }, kpi.value),
          h('div', { className: 'small muted' }, kpi.hint));
      }));

    var top = districts.slice(0, 10);
    var maxMedian = top.reduce(function (acc, item) {
      var value = parseFloat(item.median_price_per_m2 || '0');
      return value > acc ? value : acc;
    }, 0);

    var chart = top.length
      ? h('div', { className: 'card', style: { padding: 16, marginBottom: 16 } },
          h('div', { className: 'strong', style: { marginBottom: 10 } }, 'Медиана ₽/м² по районам (топ-10)'),
          h('div', { style: { display: 'grid', gap: 8 } },
            top.map(function (item) {
              var value = parseFloat(item.median_price_per_m2 || '0');
              var width = maxMedian > 0 ? Math.max(2, Math.round((value / maxMedian) * 100)) : 0;
              return h('div', { key: item.district, className: 'row', style: { gap: 10, alignItems: 'center' } },
                h('div', { className: 'small', style: { width: 170, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' } }, item.district),
                h('div', { style: { flex: 1, background: 'var(--surface-sunken, #eef2f7)', borderRadius: 6, height: 14 } },
                  h('div', { style: { width: width + '%', background: 'var(--accent, #2563eb)', height: 14, borderRadius: 6 } })),
                h('div', { className: 'small', style: { width: 110, textAlign: 'right' } }, fmtMoney(item.median_price_per_m2)));
            })))
      : h(P.EmptyState, { title: 'Нет данных по районам', description: 'Импортируйте рыночные наблюдения с указанием района.' });

    var table = h('div', { className: 'card', style: { padding: 0 } },
      h(P.Table, {
        rows: districts,
        columns: [
          { key: 'district', header: 'Район' },
          { key: 'count', header: 'Наблюдений', align: 'right', render: function (row) { return fmtInt(row.count); } },
          { key: 'min_price_per_m2', header: 'Мин. ₽/м²', align: 'right', render: function (row) { return fmtMoney(row.min_price_per_m2); } },
          { key: 'median_price_per_m2', header: 'Медиана ₽/м²', align: 'right', render: function (row) { return fmtMoney(row.median_price_per_m2); } },
          { key: 'max_price_per_m2', header: 'Макс. ₽/м²', align: 'right', render: function (row) { return fmtMoney(row.max_price_per_m2); } }
        ],
        empty: h(P.EmptyState, { title: 'Нет районов в выборке' })
      }));

    var DIMENSION_OPTIONS = [
      { value: 'walls', label: 'Стены' },
      { value: 'condition', label: 'Состояние' },
      { value: 'era', label: 'Эпоха постройки' },
      { value: 'rooms', label: 'Комнатность' },
      { value: 'price_band', label: 'Ценовой диапазон' },
      { value: 'area_band', label: 'Площадь' }
    ];
    var dimensionItems = (dimensionData && dimensionData.items) || [];
    var maxDimMedian = dimensionItems.reduce(function (acc, point) {
      var value = Number(point.median_price_per_m2 || 0);
      return value > acc ? value : acc;
    }, 0);
    var dimensionChart = h('div', { className: 'card', style: { padding: 16, marginBottom: 16 } },
      h('div', { className: 'row row--between', style: { marginBottom: 10, gap: 12 } },
        h('div', { className: 'strong' }, 'Срез по качеству предложения'),
        h(P.Select, {
          id: 'analytics-dimension',
          'aria-label': 'Измерение качества предложения',
          value: dimension,
          options: DIMENSION_OPTIONS,
          onChange: function (event) { setDimension(event.target.value); }
        })),
      dimensionItems.length
        ? h('div', { style: { display: 'grid', gap: 8 } },
            dimensionItems.map(function (point) {
              var value = Number(point.median_price_per_m2 || 0);
              var width = maxDimMedian > 0 ? Math.max(2, Math.round((value / maxDimMedian) * 100)) : 0;
              return h('div', { key: point.key, className: 'row', style: { gap: 10, alignItems: 'center' } },
                h('div', { className: 'small', style: { width: 170, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' } }, point.key),
                h('div', { style: { flex: 1, background: 'var(--surface-sunken, #eef2f7)', borderRadius: 6, height: 14 } },
                  h('div', { style: { width: width + '%', background: 'var(--accent, #2563eb)', height: 14, borderRadius: 6 } })),
                h('div', { className: 'small', style: { width: 130, textAlign: 'right' } }, fmtMoney(value) + ' · ' + fmtInt(point.count)));
            }))
        : h('div', { className: 'small muted' }, 'Нет данных по срезу'));

    var months = (series && series.months) || [];
    var maxMonthMed = months.reduce(function (acc, point) {
      var value = Number(point.median_price_per_m2 || 0);
      return value > acc ? value : acc;
    }, 0);
    var monthChart = months.length
      ? h('div', { className: 'card', style: { padding: 16, marginBottom: 16 } },
          h('div', { className: 'strong', style: { marginBottom: 10 } }, 'Динамика медианы ₽/м² по месяцам'),
          h('div', { style: { display: 'flex', gap: 4, alignItems: 'flex-end', height: 140, overflowX: 'auto' } },
            months.map(function (point) {
              var value = Number(point.median_price_per_m2 || 0);
              var height = maxMonthMed > 0 ? Math.max(4, Math.round((value / maxMonthMed) * 120)) : 4;
              return h('div', { key: point.month, style: { display: 'grid', justifyItems: 'center', gap: 4, minWidth: 26 } },
                h('div', {
                  title: point.month + ': ' + fmtMoney(value) + ' (' + fmtInt(point.count) + ' наблюдений)',
                  style: { width: 18, height: height, background: 'var(--accent, #2563eb)', borderRadius: 4 }
                }),
                h('div', { className: 'small muted', style: { fontSize: 10, writingMode: 'vertical-rl' } }, point.month.slice(0, 7)));
            })))
      : null;

    var types = (series && series.property_types) || [];
    var maxTypeMed = types.reduce(function (acc, point) {
      var value = Number(point.median_price_per_m2 || 0);
      return value > acc ? value : acc;
    }, 0);
    var typeChart = types.length
      ? h('div', { className: 'card', style: { padding: 16, marginBottom: 16 } },
          h('div', { className: 'strong', style: { marginBottom: 10 } }, 'Медиана ₽/м² по типу объекта'),
          h('div', { style: { display: 'grid', gap: 8 } },
            types.map(function (point) {
              var value = Number(point.median_price_per_m2 || 0);
              var width = maxTypeMed > 0 ? Math.max(2, Math.round((value / maxTypeMed) * 100)) : 0;
              return h('div', { key: point.key, className: 'row', style: { gap: 10, alignItems: 'center' } },
                h('div', { className: 'small', style: { width: 170, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' } }, point.key),
                h('div', { style: { flex: 1, background: 'var(--surface-sunken, #eef2f7)', borderRadius: 6, height: 14 } },
                  h('div', { style: { width: width + '%', background: 'var(--accent, #2563eb)', height: 14, borderRadius: 6 } })),
                h('div', { className: 'small', style: { width: 130, textAlign: 'right' } }, fmtMoney(value) + ' · ' + fmtInt(point.count)));
            })))
      : null;

    return h('div', { className: 'page' }, header,
      filtersRow,
      kpiRow,
      h('div', { className: 'small muted', style: { marginBottom: 12 } },
        'Валюта: ' + (currency || '—') + ' · метод квантилей: ' + (s.quantile_method || '—') +
        ' · снимок: ' + (s.snapshot_at || '—') + ' · watermark: ' + (s.watermark_at || '—')),
      dimensionChart,
      monthChart,
      typeChart,
      chart,
      h('div', { className: 'strong', style: { margin: '8px 0' } }, 'Диапазоны цен по районам'),
      table);
  }

  window.AnalyticsScreen = AnalyticsScreen;
})();
