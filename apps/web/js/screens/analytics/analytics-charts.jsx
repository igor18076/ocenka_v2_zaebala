/* =====================================================================
   Market analytics v2 — hand-built SVG charts and bar lists.

   No external chart library, no CDN. Every chart has a text/table
   alternative in its section; SVG charts expose role="img" + aria-label,
   while interactive charts are keyboard-focusable (←/→/Home/End/Enter).
   Attached as window.AnalyticsCharts.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var Core = window.AnalyticsCore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var HEAT_STOPS = ['#EAF2FD', '#B9D3F2', '#7AA9DF', '#3E78C4', '#173A72'];

  /* ------------------------------------------------------------------ */
  /* Width observer                                                     */
  /* ------------------------------------------------------------------ */

  function useChartWidth(fallback) {
    var ref = React.useRef(null);
    var state = React.useState(fallback || 760);
    var width = state[0];
    var setWidth = state[1];

    React.useEffect(function () {
      var node = ref.current;
      if (!node) return undefined;
      var alive = true;
      function read() {
        if (!alive || !node || !node.getBoundingClientRect) return;
        var measured = node.getBoundingClientRect().width;
        if (!measured || measured < 40) return;
        var rounded = Math.round(measured);
        setWidth(function (previous) { return Math.abs(previous - rounded) > 1 ? rounded : previous; });
      }
      read();
      var observer = null;
      if (typeof window.ResizeObserver === 'function') {
        observer = new window.ResizeObserver(read);
        observer.observe(node);
      } else {
        window.addEventListener('resize', read);
      }
      return function () {
        alive = false;
        if (observer) observer.disconnect();
        else window.removeEventListener('resize', read);
      };
    }, []);

    return [ref, width];
  }

  function clampTipX(x, width) {
    return Core.clamp(x, 58, Math.max(58, width - 58));
  }

  /* ------------------------------------------------------------------ */
  /* Horizontal bars (top territories / compare bars)                   */
  /* ------------------------------------------------------------------ */

  function HorizontalBars(props) {
    var items = Array.isArray(props.items) ? props.items : [];
    if (!items.length) return props.empty || null;
    var max = 0;
    items.forEach(function (item) {
      var value = Core.num(item.value);
      if (value !== null && value > max) max = value;
    });
    var label = props.ariaLabel || ('Сравнительные бары: ' + items.map(function (item) {
      return (item.label || '') + ' — ' + (item.displayValue || '—');
    }).join('; '));

    var rows = items.map(function (item, index) {
      var value = Core.num(item.value);
      var widthPct = value !== null && max > 0 ? Core.clamp((value / max) * 100, 0, 100) : 0;
      var fillWidth = value !== null && max > 0 ? Math.max(widthPct, value > 0 ? 2 : 0) : 0;
      return h('div', { key: item.key || (item.label + '-' + index), className: 'an-bars__row' },
        h('div', { className: 'an-bars__label' },
          h('span', { className: 'an-bars__name', title: item.label || '' }, item.label || 'Без названия'),
          item.meta ? h('span', { className: 'an-bars__meta small muted' }, item.meta) : null
        ),
        h('div', { className: 'an-bars__track', 'aria-hidden': 'true' },
          h('div', {
            className: 'an-bars__fill' + (item.tone ? ' an-bars__fill--' + item.tone : '') + (value === null ? ' an-bars__fill--empty' : ''),
            style: { width: fillWidth + '%' }
          })
        ),
        h('div', { className: 'an-bars__value', title: item.displayValue || '' }, item.displayValue || '—')
      );
    });

    return h('div', { className: 'an-bars' },
      h('div', { className: 'an-bars__chart', role: 'img', 'aria-label': label }, rows),
      h('ul', { className: 'visually-hidden' }, items.map(function (item, index) {
        return h('li', { key: 'sr-' + (item.key || index) },
          (item.label || 'Без названия') + ': ' + (item.displayValue || '—') + (item.meta ? ', ' + item.meta : ''));
      }))
    );
  }

  /* ------------------------------------------------------------------ */
  /* Distribution P10…P90 (box plot + quantile values)                  */
  /* ------------------------------------------------------------------ */

  var QUANTILE_KEYS = ['p10', 'p25', 'p50', 'p75', 'p90'];
  var QUANTILE_LABELS = { p10: 'P10', p25: 'P25', p50: 'Медиана', p75: 'P75', p90: 'P90' };
  var QUANTILE_TITLES = {
    p10: 'P10 — 10-й перцентиль: 10% наблюдений ниже этого значения',
    p25: 'P25 — 25-й перцентиль (нижняя граница межквартильного диапазона)',
    p50: 'P50 — медиана, 50-й перцентиль распределения',
    p75: 'P75 — 75-й перцентиль (верхняя граница межквартильного диапазона)',
    p90: 'P90 — 90-й перцентиль: 90% наблюдений ниже этого значения'
  };

  function DistributionChart(props) {
    var widthState = useChartWidth(640);
    var wrapRef = widthState[0];
    var width = widthState[1];
    var quantiles = props.quantiles || {};
    var formatValue = props.formatValue || Core.fmtNumber;
    var label = props.label || 'Распределение';
    var compact = width < 460;

    var values = QUANTILE_KEYS.map(function (key) { return Core.num(quantiles[key]); });
    var finiteValues = values.filter(function (value) { return value !== null; });
    if (!finiteValues.length) {
      return h('div', { className: 'an-dist' },
        h('div', { className: 'an-dist__head' },
          h('span', { className: 'an-dist__label' }, label),
          props.unitLabel ? h('span', { className: 'small muted' }, props.unitLabel) : null
        ),
        h('div', { className: 'an-dist__empty small muted' }, 'Нет данных для распределения')
      );
    }

    var domain = Core.niceDomain(finiteValues, compact ? 3 : 4);
    var margin = compact ? 14 : 24;
    var plotW = Math.max(80, width - margin * 2);
    var svgH = 96;
    var axisY = 62;
    function xAt(value) {
      return margin + ((value - domain.min) / (domain.max - domain.min)) * plotW;
    }
    var p10 = values[0];
    var p25 = values[1];
    var p50 = values[2];
    var p75 = values[3];
    var p90 = values[4];
    var tickTicks = domain.ticks.length > (compact ? 3 : 5)
      ? [domain.ticks[0], domain.ticks[Math.floor((domain.ticks.length - 1) / 2)], domain.ticks[domain.ticks.length - 1]]
      : domain.ticks;

    var tickNodes = tickTicks.map(function (tick, index) {
      var anchor = index === 0 ? 'start' : (index === tickTicks.length - 1 ? 'end' : 'middle');
      var x = index === 0 ? margin : (index === tickTicks.length - 1 ? margin + plotW : xAt(tick));
      return h('text', { key: 'tick-' + tick, x: x, y: 14, textAnchor: anchor, className: 'an-dist__tick' }, Core.fmtCompact(tick));
    });

    var quantileSummary = QUANTILE_KEYS.map(function (key, index) {
      return QUANTILE_LABELS[key] + ': ' + (values[index] === null ? 'нет данных' : formatValue(values[index]));
    }).join('; ');

    var svgChildren = [];
    svgChildren.push(h('line', { key: 'axis', x1: margin, y1: axisY, x2: margin + plotW, y2: axisY, className: 'an-dist__axis' }));
    svgChildren.push(h('line', {
      key: 'track', x1: p10 !== null ? xAt(p10) : margin, y1: axisY,
      x2: p90 !== null ? xAt(p90) : margin + plotW, y2: axisY, className: 'an-dist__range'
    }));
    if (p25 !== null && p75 !== null) {
      var bx = Math.min(xAt(p25), xAt(p75));
      var bw = Math.max(3, Math.abs(xAt(p75) - xAt(p25)));
      svgChildren.push(h('rect', { key: 'iqr', x: bx, y: axisY - 13, width: bw, height: 26, rx: 4, className: 'an-dist__iqr' }));
    }
    if (p50 !== null) {
      svgChildren.push(h('line', { key: 'median', x1: xAt(p50), y1: axisY - 19, x2: xAt(p50), y2: axisY + 19, className: 'an-dist__median' }));
    }
    if (p10 !== null) svgChildren.push(h('circle', { key: 'p10', cx: xAt(p10), cy: axisY, r: 3.5, className: 'an-dist__point' }));
    if (p90 !== null) svgChildren.push(h('circle', { key: 'p90', cx: xAt(p90), cy: axisY, r: 3.5, className: 'an-dist__point' }));
    tickNodes.forEach(function (node) { svgChildren.push(node); });

    var svg = h('svg', {
      viewBox: '0 0 ' + width + ' ' + svgH,
      width: '100%',
      role: 'img',
      'aria-label': (props.ariaLabel || label) + '. ' + quantileSummary
    }, svgChildren);

    var valueCells = QUANTILE_KEYS.map(function (key, index) {
      return h('div', { key: key, className: 'an-dist__value' },
        h('dt', { title: QUANTILE_TITLES[key] }, QUANTILE_LABELS[key]),
        h('dd', null, values[index] === null ? '—' : formatValue(values[index]))
      );
    });

    return h('div', { className: 'an-dist' },
      h('div', { className: 'an-dist__head' },
        h('span', { className: 'an-dist__label' }, label),
        props.unitLabel ? h('span', { className: 'small muted' }, props.unitLabel) : null
      ),
      h('div', { ref: wrapRef, className: 'an-dist__canvas' }, svg),
      h('dl', { className: 'an-dist__values' }, valueCells)
    );
  }

  /* ------------------------------------------------------------------ */
  /* Trend price chart: median line + P25–P75 band                      */
  /* ------------------------------------------------------------------ */

  function rowKey(row) {
    return String(row && (row.start || row.label) || '');
  }

  function readoutParts(parts) {
    return parts.filter(Boolean).map(function (part, index) {
      return h('span', { key: 'p' + index, className: 'an-chart__readout-item' }, part);
    });
  }

  function TrendPriceChart(props) {
    var widthState = useChartWidth(820);
    var wrapRef = widthState[0];
    var width = widthState[1];
    var series = Array.isArray(props.series) ? props.series : [];
    var metric = props.metric === 'price' ? 'price' : 'unit';
    var fields = metric === 'price'
      ? { median: 'median_price', avg: 'avg_price', lo: 'p25_price', hi: 'p75_price' }
      : { median: 'median_unit_price', avg: 'avg_unit_price', lo: 'p25_unit_price', hi: 'p75_unit_price' };
    var formatValue = props.formatValue || function (value) {
      return metric === 'price' ? Core.fmtPrice(value, props.currency) : Core.fmtUnit(value, props.unit, props.currency);
    };
    var metricLabel = metric === 'price' ? 'цены предложения' : 'удельной цены';
    var unitLabel = props.unitLabel || (metric === 'price' ? Core.currencySymbol(props.currency) : Core.unitLabelFor(props.unit, props.currency));
    var activeState = React.useState(null);
    var activeIndex = activeState[0];
    var setActiveIndex = activeState[1];

    var points = series.map(function (row, index) {
      return {
        row: row,
        index: index,
        key: rowKey(row) || String(index),
        label: row.label || Core.shortPeriod(row.start, props.granularity) || String(index),
        median: Core.num(row[fields.median]),
        lo: Core.num(row[fields.lo]),
        hi: Core.num(row[fields.hi]),
        avg: Core.num(row[fields.avg])
      };
    });
    var n = points.length;
    var selectedIndex = -1;
    for (var si = 0; si < n; si += 1) {
      if (points[si].key === String(props.selectedStart || '')) { selectedIndex = si; break; }
    }
    var safeActive = activeIndex !== null && activeIndex >= 0 && activeIndex < n ? activeIndex : (selectedIndex >= 0 ? selectedIndex : null);

    var valuesToDomain = [];
    points.forEach(function (p) {
      if (p.median !== null) valuesToDomain.push(p.median);
      if (p.lo !== null) valuesToDomain.push(p.lo);
      if (p.hi !== null) valuesToDomain.push(p.hi);
    });
    var domain = Core.niceDomain(valuesToDomain, 4);
    if (!domain || !n) {
      return h(P.EmptyState, {
        icon: 'chart-no-axes-combined',
        title: 'Нет ценовых данных за период',
        text: 'В выбранной выборке нет рассчитанных медиан. Попробуйте изменить период или фильтры.'
      });
    }

    var compact = width < 560;
    var height = compact ? 296 : 322;
    var left = compact ? 52 : 70;
    var right = 14;
    var top = 18;
    var bottom = 36;
    var plotW = Math.max(80, width - left - right);
    var plotH = Math.max(80, height - top - bottom);
    var xAt = function (index) {
      return n === 1 ? left + plotW / 2 : left + (index / (n - 1)) * plotW;
    };
    var yAt = function (value) {
      return top + ((domain.max - value) / (domain.max - domain.min)) * plotH;
    };

    function runsOf(predicate) {
      var runs = [];
      var current = [];
      points.forEach(function (p, index) {
        if (predicate(p)) current.push(index);
        else if (current.length) { runs.push(current); current = []; }
      });
      if (current.length) runs.push(current);
      return runs;
    }

    var lineRuns = runsOf(function (p) { return p.median !== null; });
    var bandRuns = runsOf(function (p) { return p.lo !== null && p.hi !== null; });

    var svgChildren = [];
    if (selectedIndex >= 0) {
      var step = n > 1 ? plotW / (n - 1) : plotW;
      var sx = n > 1 ? Math.max(left, xAt(selectedIndex) - step / 2) : left;
      var sw = n > 1 ? Math.min(plotW, step) : plotW;
      svgChildren.push(h('rect', { key: 'selected-col', x: sx, y: top, width: sw, height: plotH, className: 'an-chart__selected-col' }));
    }

    domain.ticks.forEach(function (tick) {
      var y = yAt(tick);
      svgChildren.push(h('line', { key: 'grid-' + tick, x1: left, y1: y, x2: width - right, y2: y, className: 'an-chart__grid' }));
      svgChildren.push(h('text', { key: 'ytick-' + tick, x: left - 9, y: y + 3.5, textAnchor: 'end', className: 'an-chart__tick' }, Core.fmtCompact(tick)));
    });
    svgChildren.push(h('line', { key: 'xaxis', x1: left, y1: top + plotH, x2: width - right, y2: top + plotH, className: 'an-chart__axis' }));

    bandRuns.forEach(function (run, runIndex) {
      if (run.length < 2) return;
      var topPoints = run.map(function (i) { return xAt(i).toFixed(1) + ' ' + yAt(points[i].hi).toFixed(1); });
      var bottomPoints = run.slice().reverse().map(function (i) { return xAt(i).toFixed(1) + ' ' + yAt(points[i].lo).toFixed(1); });
      svgChildren.push(h('path', {
        key: 'band-' + runIndex,
        d: 'M ' + topPoints.join(' L ') + ' L ' + bottomPoints.join(' L ') + ' Z',
        className: 'an-chart__band'
      }));
    });

    lineRuns.forEach(function (run, runIndex) {
      if (run.length < 2) return;
      var d = 'M ' + run.map(function (i) { return xAt(i).toFixed(1) + ' ' + yAt(points[i].median).toFixed(1); }).join(' L ');
      svgChildren.push(h('path', { key: 'line-' + runIndex, d: d, className: 'an-chart__line' }));
    });

    points.forEach(function (p) {
      if (p.median === null) return;
      var isSelected = p.index === selectedIndex;
      var isActive = p.index === safeActive;
      svgChildren.push(h('circle', {
        key: 'pt-' + p.index,
        cx: xAt(p.index), cy: yAt(p.median),
        r: isSelected ? 5.8 : isActive ? 4.8 : 3.6,
        className: 'an-chart__point' + (isSelected ? ' an-chart__point--selected' : '') + (isActive ? ' an-chart__point--active' : '')
      }));
    });

    var labelIndices = Core.pickLabelIndices(n, compact ? 3 : 6);
    labelIndices.forEach(function (index) {
      var isFirst = index === 0;
      var isLast = index === n - 1;
      var x = isFirst ? left : (isLast ? width - right : xAt(index));
      var anchor = isFirst ? 'start' : (isLast ? 'end' : 'middle');
      svgChildren.push(h('text', {
        key: 'xlabel-' + index, x: x, y: height - 12, textAnchor: anchor,
        className: 'an-chart__tick' + (index === selectedIndex ? ' an-chart__tick--selected' : '')
      }, Core.shortPeriod(points[index].label, props.granularity)));
    });

    var slotEdge = function (index) {
      if (n === 1) return [left, left + plotW];
      var step = plotW / (n - 1);
      var start = Math.max(left, xAt(index) - step / 2);
      var end = Math.min(width - right, xAt(index) + step / 2);
      return [start, end];
    };
    points.forEach(function (p) {
      var edges = slotEdge(p.index);
      var tipParts = [p.label];
      tipParts.push(p.median === null ? 'медиана не рассчитана' : 'медиана: ' + formatValue(p.median));
      if (p.lo !== null && p.hi !== null) tipParts.push('P25–P75: ' + formatValue(p.lo) + ' – ' + formatValue(p.hi));
      svgChildren.push(h('rect', {
        key: 'hit-' + p.index,
        x: edges[0], y: top, width: Math.max(1, edges[1] - edges[0]), height: plotH,
        className: 'an-chart__hit',
        onMouseEnter: function () { setActiveIndex(p.index); },
        onClick: function () {
          /* Clicking also focuses the SVG, which may fire onFocus first and
             initialise the active index to the previous selection. Pin the
             clicked period explicitly so the readout matches the details. */
          setActiveIndex(p.index);
          if (props.onSelect) props.onSelect(p.row);
        }
      }, h('title', null, tipParts.join(' · '))));
    });

    function moveActive(delta) {
      var start = safeActive === null ? 0 : safeActive;
      var next = Core.clamp(start + delta, 0, n - 1);
      setActiveIndex(next);
    }

    function onKeyDown(event) {
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
        event.preventDefault();
        moveActive(1);
      } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
        event.preventDefault();
        moveActive(-1);
      } else if (event.key === 'Home') {
        event.preventDefault();
        setActiveIndex(0);
      } else if (event.key === 'End') {
        event.preventDefault();
        setActiveIndex(n - 1);
      } else if (event.key === 'Enter' || event.key === ' ') {
        if (safeActive !== null && props.onSelect) {
          event.preventDefault();
          props.onSelect(points[safeActive].row);
        }
      } else if (event.key === 'Escape') {
        setActiveIndex(null);
      }
    }

    var firstLabel = points[0].label;
    var lastLabel = points[n - 1].label;
    var medianFinite = valuesToDomain.length ? true : false;
    var ariaLabel = 'Линейный график медианы ' + metricLabel + ' с полосой P25–P75 по периодам: ' +
      firstLabel + ' — ' + lastLabel + ', периодов: ' + n + '. ' +
      'Диапазон значений: ' + Core.fmtCompact(domain.min) + ' — ' + Core.fmtCompact(domain.max) + ' ' + unitLabel + '. ' +
      'Стрелки влево и вправо переключают периоды, Enter открывает детали.';

    var svg = h('svg', {
      viewBox: '0 0 ' + width + ' ' + height,
      width: '100%',
      role: 'img',
      tabIndex: 0,
      'aria-label': ariaLabel,
      'aria-roledescription': 'интерактивный линейный график',
      className: 'an-chart__svg an-chart__svg--price',
      onKeyDown: onKeyDown,
      onFocus: function () {
        if (safeActive === null) setActiveIndex(selectedIndex >= 0 ? selectedIndex : 0);
      },
      onBlur: function () { setActiveIndex(null); },
      onMouseLeave: function () { setActiveIndex(null); }
    }, svgChildren);

    var activePoint = safeActive !== null ? points[safeActive] : null;
    var readout = activePoint
      ? readoutParts([
          h('strong', null, activePoint.label),
          activePoint.median === null ? 'медиана не рассчитана' : 'медиана: ' + formatValue(activePoint.median),
          activePoint.lo !== null && activePoint.hi !== null ? 'P25–P75: ' + formatValue(activePoint.lo) + ' – ' + formatValue(activePoint.hi) : '',
          activePoint.avg !== null ? 'среднее: ' + formatValue(activePoint.avg) : '',
          'ценовая выборка: ' + Core.fmtInt(activePoint.row.price_sample)
        ])
      : h('span', { className: 'muted' }, 'Наведите на график или сфокусируйте его: ← → переключают периоды, Enter открывает детали.');

    return h('div', { className: 'an-chart an-chart--price' },
      h('div', { className: 'an-legend', 'aria-hidden': 'true' },
        h('span', { className: 'an-legend__item' }, h('span', { className: 'an-legend__line' }), 'Медиана'),
        h('span', { className: 'an-legend__item' }, h('span', { className: 'an-legend__band' }), 'P25–P75'),
        h('span', { className: 'an-legend__unit small muted' }, unitLabel)
      ),
      h('div', { ref: wrapRef, className: 'an-chart__canvas' }, svg),
      h('div', { className: 'an-chart__readout', role: 'status', 'aria-live': 'polite', 'aria-atomic': 'true' }, readout)
    );
  }

  /* ------------------------------------------------------------------ */
  /* Trend counts chart: versions / listings / new_listings              */
  /* ------------------------------------------------------------------ */

  var COUNT_DEFS = [
    { key: 'versions', label: 'Версии', cls: 'versions' },
    { key: 'listings', label: 'Объявления', cls: 'listings' },
    { key: 'new_listings', label: 'Новые объявления', cls: 'new' }
  ];

  function TrendCountChart(props) {
    var widthState = useChartWidth(820);
    var wrapRef = widthState[0];
    var width = widthState[1];
    var series = Array.isArray(props.series) ? props.series : [];
    var granularity = props.granularity;
    var activeState = React.useState(null);
    var activeIndex = activeState[0];
    var setActiveIndex = activeState[1];

    var rows = series.map(function (row, index) {
      return {
        row: row,
        index: index,
        key: rowKey(row) || String(index),
        label: row.label || Core.shortPeriod(row.start, granularity) || String(index)
      };
    });
    var n = rows.length;
    var selectedIndex = -1;
    for (var si = 0; si < n; si += 1) {
      if (rows[si].key === String(props.selectedStart || '')) { selectedIndex = si; break; }
    }
    var safeActive = activeIndex !== null && activeIndex >= 0 && activeIndex < n ? activeIndex : (selectedIndex >= 0 ? selectedIndex : null);

    var maxCount = 0;
    var anyCount = false;
    rows.forEach(function (r) {
      COUNT_DEFS.forEach(function (def) {
        var value = Core.num(r.row[def.key]);
        if (value !== null) {
          anyCount = true;
          if (value > maxCount) maxCount = value;
        }
      });
    });
    if (!n || !anyCount) {
      return h(P.EmptyState, {
        icon: 'bar-chart-3',
        title: 'Нет данных об объёме',
        text: 'За выбранный период нет значений versions/listings/new_listings.'
      });
    }

    var domain = maxCount > 0 ? Core.niceDomain([0, maxCount], 4) : { min: 0, max: 1, ticks: [0, 1] };
    var compact = width < 560;
    var height = compact ? 232 : 246;
    var left = compact ? 46 : 58;
    var right = 14;
    var top = 16;
    var bottom = 36;
    var plotW = Math.max(80, width - left - right);
    var plotH = Math.max(70, height - top - bottom);
    var groupW = plotW / n;
    var innerW = Math.max(6, groupW * 0.68);
    var gap = Math.max(1, innerW * 0.07);
    var barW = Math.max(2, Math.min(compact ? 8 : 11, (innerW - gap * 2) / 3));
    var totalBarsW = barW * 3 + gap * 2;

    var svgChildren = [];
    if (selectedIndex >= 0) {
      svgChildren.push(h('rect', { key: 'selected-col', x: left + selectedIndex * groupW, y: top, width: groupW, height: plotH, className: 'an-chart__selected-col' }));
    }
    domain.ticks.forEach(function (tick) {
      var y = top + ((domain.max - tick) / (domain.max - domain.min)) * plotH;
      svgChildren.push(h('line', { key: 'grid-' + tick, x1: left, y1: y, x2: width - right, y2: y, className: 'an-chart__grid' }));
      svgChildren.push(h('text', { key: 'ytick-' + tick, x: left - 9, y: y + 3.5, textAnchor: 'end', className: 'an-chart__tick' }, Core.fmtCompact(tick)));
    });
    svgChildren.push(h('line', { key: 'xaxis', x1: left, y1: top + plotH, x2: width - right, y2: top + plotH, className: 'an-chart__axis' }));

    rows.forEach(function (r) {
      var groupX = left + r.index * groupW + (groupW - totalBarsW) / 2;
      COUNT_DEFS.forEach(function (def, di) {
        var value = Core.num(r.row[def.key]);
        if (value === null || value < 0) return;
        var barH = domain.max > 0 ? (value / domain.max) * plotH : 0;
        if (barH < 0) barH = 0;
        svgChildren.push(h('rect', {
          key: 'bar-' + r.index + '-' + def.key,
          x: groupX + di * (barW + gap),
          y: top + plotH - barH,
          width: barW,
          height: Math.max(0, barH),
          rx: Math.min(2, barW / 2),
          className: 'an-count-bar an-count-bar--' + def.cls
        }));
      });
    });

    var labelIndices = Core.pickLabelIndices(n, compact ? 3 : 6);
    labelIndices.forEach(function (index) {
      var isFirst = index === 0;
      var isLast = index === n - 1;
      var x = isFirst ? left : (isLast ? left + plotW : left + (index + 0.5) * groupW);
      var anchor = isFirst ? 'start' : (isLast ? 'end' : 'middle');
      svgChildren.push(h('text', {
        key: 'xlabel-' + index, x: x, y: height - 12, textAnchor: anchor,
        className: 'an-chart__tick' + (index === selectedIndex ? ' an-chart__tick--selected' : '')
      }, Core.shortPeriod(rows[index].label, granularity)));
    });

    rows.forEach(function (r) {
      var parts = [r.label];
      COUNT_DEFS.forEach(function (def) { parts.push(def.label + ': ' + Core.fmtInt(r.row[def.key])); });
      svgChildren.push(h('rect', {
        key: 'hit-' + r.index,
        x: left + r.index * groupW, y: top, width: groupW, height: plotH,
        className: 'an-chart__hit',
        onMouseEnter: function () { setActiveIndex(r.index); },
        onClick: function () {
          setActiveIndex(r.index);
          if (props.onSelect) props.onSelect(r.row);
        }
      }, h('title', null, parts.join(' · '))));
    });

    function moveActive(delta) {
      var start = safeActive === null ? 0 : safeActive;
      setActiveIndex(Core.clamp(start + delta, 0, n - 1));
    }
    function onKeyDown(event) {
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
        event.preventDefault();
        moveActive(1);
      } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
        event.preventDefault();
        moveActive(-1);
      } else if (event.key === 'Home') {
        event.preventDefault();
        setActiveIndex(0);
      } else if (event.key === 'End') {
        event.preventDefault();
        setActiveIndex(n - 1);
      } else if (event.key === 'Enter' || event.key === ' ') {
        if (safeActive !== null && props.onSelect) {
          event.preventDefault();
          props.onSelect(rows[safeActive].row);
        }
      } else if (event.key === 'Escape') {
        setActiveIndex(null);
      }
    }

    var ariaLabel = 'Столбчатая диаграмма объёма данных по периодам: ' +
      rows[0].label + ' — ' + rows[n - 1].label + ', периодов: ' + n +
      '. Серии: версии, объявления, новые объявления. Стрелки переключают периоды, Enter открывает детали.';
    var svg = h('svg', {
      viewBox: '0 0 ' + width + ' ' + height,
      width: '100%',
      role: 'img',
      tabIndex: 0,
      'aria-label': ariaLabel,
      'aria-roledescription': 'интерактивная столбчатая диаграмма',
      className: 'an-chart__svg an-chart__svg--counts',
      onKeyDown: onKeyDown,
      onFocus: function () { if (safeActive === null) setActiveIndex(selectedIndex >= 0 ? selectedIndex : 0); },
      onBlur: function () { setActiveIndex(null); },
      onMouseLeave: function () { setActiveIndex(null); }
    }, svgChildren);

    var activeRow = safeActive !== null ? rows[safeActive] : null;
    var readout = activeRow
      ? readoutParts([
          h('strong', null, activeRow.label),
          'версий: ' + Core.fmtInt(activeRow.row.versions),
          'объявлений: ' + Core.fmtInt(activeRow.row.listings),
          'новых: ' + Core.fmtInt(activeRow.row.new_listings)
        ])
      : h('span', { className: 'muted' }, 'Наведите на столбцы или сфокусируйте график: ← → переключают периоды, Enter открывает детали.');

    return h('div', { className: 'an-chart an-chart--counts' },
      h('div', { className: 'an-legend', 'aria-hidden': 'true' },
        COUNT_DEFS.map(function (def) {
          return h('span', { key: def.key, className: 'an-legend__item' },
            h('span', { className: 'an-legend__swatch an-legend__swatch--' + def.cls }),
            def.label
          );
        })
      ),
      h('div', { ref: wrapRef, className: 'an-chart__canvas' }, svg),
      h('div', { className: 'an-chart__readout', role: 'status', 'aria-live': 'polite', 'aria-atomic': 'true' }, readout)
    );
  }

  /* ------------------------------------------------------------------ */
  /* Liquidity duration histogram                                       */
  /* ------------------------------------------------------------------ */

  function shortenLabel(text, maxChars) {
    var value = String(text || '');
    if (value.length <= maxChars) return value;
    return value.slice(0, Math.max(2, maxChars - 1)) + '…';
  }

  function DurationHistogram(props) {
    var widthState = useChartWidth(720);
    var wrapRef = widthState[0];
    var width = widthState[1];
    var buckets = (Array.isArray(props.buckets) ? props.buckets : []).map(function (bucket, index) {
      return {
        key: String(bucket && bucket.key != null ? bucket.key : index),
        index: index,
        count: Core.num(bucket && bucket.count)
      };
    });
    var activeState = React.useState(null);
    var activeIndex = activeState[0];
    var setActiveIndex = activeState[1];
    if (!buckets.length || !buckets.some(function (b) { return b.count !== null; })) {
      return h(P.EmptyState, {
        icon: 'bar-chart-3',
        title: 'Нет данных о длительности',
        text: 'Сервер не вернул корзины duration_buckets для выбранной когорты.'
      });
    }
    var maxCount = 0;
    var total = 0;
    var anyTotal = false;
    buckets.forEach(function (b) {
      if (b.count !== null) {
        anyTotal = true;
        total += b.count;
        if (b.count > maxCount) maxCount = b.count;
      }
    });
    var domain = maxCount > 0 ? Core.niceDomain([0, maxCount], 4) : { min: 0, max: 1, ticks: [0, 1] };
    var compact = width < 560;
    var height = compact ? 246 : 260;
    var left = compact ? 46 : 58;
    var right = 14;
    var top = 16;
    var bottom = 46;
    var plotW = Math.max(80, width - left - right);
    var plotH = Math.max(70, height - top - bottom);
    var n = buckets.length;
    var groupW = plotW / n;
    var barW = Math.max(8, Math.min(compact ? 30 : 44, groupW * 0.62));
    var maxLabels = compact ? 5 : 10;
    var labelIndices = Core.pickLabelIndices(n, maxLabels);
    var safeActive = activeIndex !== null && activeIndex >= 0 && activeIndex < n ? activeIndex : null;

    var svgChildren = [];
    if (safeActive !== null) {
      svgChildren.push(h('rect', { key: 'selected-col', x: left + safeActive * groupW, y: top, width: groupW, height: plotH, className: 'an-chart__selected-col' }));
    }
    domain.ticks.forEach(function (tick) {
      var y = top + ((domain.max - tick) / (domain.max - domain.min)) * plotH;
      svgChildren.push(h('line', { key: 'grid-' + tick, x1: left, y1: y, x2: width - right, y2: y, className: 'an-chart__grid' }));
      svgChildren.push(h('text', { key: 'ytick-' + tick, x: left - 9, y: y + 3.5, textAnchor: 'end', className: 'an-chart__tick' }, Core.fmtCompact(tick)));
    });
    svgChildren.push(h('line', { key: 'xaxis', x1: left, y1: top + plotH, x2: width - right, y2: top + plotH, className: 'an-chart__axis' }));

    buckets.forEach(function (bucket) {
      if (bucket.count === null || bucket.count < 0) return;
      var barH = domain.max > 0 ? (bucket.count / domain.max) * plotH : 0;
      var x = left + bucket.index * groupW + (groupW - barW) / 2;
      svgChildren.push(h('rect', {
        key: 'bar-' + bucket.index, x: x, y: top + plotH - barH, width: barW, height: Math.max(0, barH), rx: 3,
        className: 'an-hist-bar' + (safeActive === bucket.index ? ' an-hist-bar--active' : '')
      }));
      if (bucket.count > 0 && barH >= 16) {
        svgChildren.push(h('text', {
          key: 'val-' + bucket.index, x: x + barW / 2, y: top + plotH - barH - 5,
          textAnchor: 'middle', className: 'an-hist-value'
        }, Core.fmtCompact(bucket.count)));
      }
    });

    labelIndices.forEach(function (index) {
      var bucket = buckets[index];
      var maxChars = compact ? Math.max(4, Math.floor(maxLabels <= 3 ? groupW / 6 : (groupW * (n / Math.max(1, labelIndices.length))) / 6.4)) : Math.max(6, Math.floor(groupW / 6.5));
      var text = shortenLabel(bucket.key, Core.clamp(maxChars, 4, 18));
      var x = left + index * groupW + groupW / 2;
      var anchor = 'middle';
      if (index === 0 && n > 1) { x = left; anchor = 'start'; }
      if (index === n - 1 && n > 1) { x = left + plotW; anchor = 'end'; }
      svgChildren.push(h('text', {
        key: 'xlabel-' + index, x: x, y: height - 15, textAnchor: anchor, className: 'an-chart__tick'
      }, text));
    });

    buckets.forEach(function (bucket) {
      var share = anyTotal && total > 0 && bucket.count !== null ? (bucket.count / total) * 100 : null;
      var tip = bucket.key + ': ' + Core.fmtInt(bucket.count) + ' ' + Core.plural(bucket.count, 'объявление', 'объявления', 'объявлений') +
        (share !== null ? ' · ' + Core.fmtPercent(share, 1) : '');
      svgChildren.push(h('rect', {
        key: 'hit-' + bucket.index, x: left + bucket.index * groupW, y: top, width: groupW, height: plotH,
        className: 'an-chart__hit',
        onMouseEnter: function () { setActiveIndex(bucket.index); },
        onMouseLeave: function () { setActiveIndex(null); }
      }, h('title', null, tip)));
    });

    function onKeyDown(event) {
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
        event.preventDefault();
        setActiveIndex(Core.clamp((safeActive === null ? -1 : safeActive) + 1, 0, n - 1));
      } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
        event.preventDefault();
        setActiveIndex(Core.clamp((safeActive === null ? n : safeActive) - 1, 0, n - 1));
      } else if (event.key === 'Home') {
        event.preventDefault();
        setActiveIndex(0);
      } else if (event.key === 'End') {
        event.preventDefault();
        setActiveIndex(n - 1);
      } else if (event.key === 'Escape') {
        setActiveIndex(null);
      }
    }

    var summary = buckets.map(function (b) {
      return b.key + ' — ' + (b.count === null ? 'нет данных' : Core.fmtInt(b.count));
    }).join('; ');
    var ariaLabel = (props.ariaLabel || 'Гистограмма длительности наблюдения по корзинам') + ': ' + summary +
      '. Стрелки влево и вправо переключают корзины.';
    var svg = h('svg', {
      viewBox: '0 0 ' + width + ' ' + height,
      width: '100%',
      role: 'img',
      tabIndex: 0,
      'aria-label': ariaLabel,
      'aria-roledescription': 'интерактивная гистограмма',
      className: 'an-chart__svg an-chart__svg--hist',
      onKeyDown: onKeyDown,
      onFocus: function () { if (safeActive === null) setActiveIndex(0); },
      onBlur: function () { setActiveIndex(null); }
    }, svgChildren);

    var activeBucket = safeActive !== null ? buckets[safeActive] : null;
    if (activeBucket && activeBucket.count !== null && anyTotal && total > 0) {
      var sharePct = (activeBucket.count / total) * 100;
      var activeText = [
        h('strong', { key: 'label' }, activeBucket.key),
        Core.fmtInt(activeBucket.count) + ' ' + Core.plural(activeBucket.count, 'объявление', 'объявления', 'объявлений'),
        Core.fmtPercent(sharePct, 1) + ' от суммы по корзинам'
      ];
      var readout = readoutParts(activeText);
    } else if (activeBucket) {
      var readout2 = readoutParts([h('strong', { key: 'label' }, activeBucket.key), 'количество: нет данных']);
      var readout = readout2;
    } else {
      var readout = h('span', { className: 'muted' }, 'Наведите на столбец или сфокусируйте график: ← → переключают корзины длительности.');
    }

    return h('div', { className: 'an-chart an-chart--hist' },
      h('div', { ref: wrapRef, className: 'an-chart__canvas' }, svg),
      h('div', { className: 'an-chart__readout', role: 'status', 'aria-live': 'polite', 'aria-atomic': 'true' }, readout)
    );
  }

  window.AnalyticsCharts = {
    useChartWidth: useChartWidth,
    HorizontalBars: HorizontalBars,
    DistributionChart: DistributionChart,
    TrendPriceChart: TrendPriceChart,
    TrendCountChart: TrendCountChart,
    DurationHistogram: DurationHistogram,
    QUANTILE_KEYS: QUANTILE_KEYS,
    HEAT_STOPS: HEAT_STOPS
  };
})();
