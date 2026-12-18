/* =====================================================================
   Market analytics v2 — schematic interactive H3 map.

   No tiles / no external map library: only aggregated cells returned by
   /market/analytics/v2/geo. The SVG has a local equirectangular view,
   pan by drag/buttons, zoom controls that change server zoom/resolution,
   rectangle selection -> bbox filter, roving-tabindex cells and a detail panel.
   Attached as window.AnalyticsGeoMap.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var Core = window.AnalyticsCore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var W = 1000;
  var H = 580;
  var PAD = 36;
  var HEAT_STOPS = ['#EAF2FD', '#B9D3F2', '#7AA9DF', '#3E78C4', '#173A72'];

  function hexToRgb(hex) {
    var value = String(hex || '').replace('#', '');
    if (value.length === 3) value = value.charAt(0) + value.charAt(0) + value.charAt(1) + value.charAt(1) + value.charAt(2) + value.charAt(2);
    var n = parseInt(value, 16);
    if (!isFinite(n)) return [200, 210, 225];
    return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
  }

  function heatColor(t) {
    var clamped = Core.clamp(t, 0, 1);
    var scaled = clamped * (HEAT_STOPS.length - 1);
    var index = Math.min(HEAT_STOPS.length - 2, Math.floor(scaled));
    var local = scaled - index;
    var a = hexToRgb(HEAT_STOPS[index]);
    var b = hexToRgb(HEAT_STOPS[index + 1]);
    var out = [0, 1, 2].map(function (i) { return Math.round(a[i] + (b[i] - a[i]) * local); });
    return 'rgb(' + out[0] + ',' + out[1] + ',' + out[2] + ')';
  }

  function hexPoints(cx, cy, r) {
    var points = [];
    for (var i = 0; i < 6; i += 1) {
      var angle = (Math.PI / 180) * (60 * i + 30);
      points.push((cx + r * Math.cos(angle)).toFixed(2) + ',' + (cy + r * Math.sin(angle)).toFixed(2));
    }
    return points.join(' ');
  }

  function fitView(points, bbox) {
    if (!points.length) return null;
    var lats = points.map(function (p) { return p.lat; });
    var lons = points.map(function (p) { return p.lon; });
    if (bbox) {
      lats.push(bbox.min_lat, bbox.max_lat);
      lons.push(bbox.min_lon, bbox.max_lon);
    }
    var minLat = Math.min.apply(null, lats);
    var maxLat = Math.max.apply(null, lats);
    var minLon = Math.min.apply(null, lons);
    var maxLon = Math.max.apply(null, lons);
    var centerLat = (minLat + maxLat) / 2;
    var centerLon = (minLon + maxLon) / 2;
    var cosLat = Math.max(0.2, Math.cos(centerLat * Math.PI / 180));
    var latSpan = Math.max(maxLat - minLat, 0.25) * 1.35;
    var lonSpan = Math.max(maxLon - minLon, 0.35) * 1.35;
    var scale = Math.min((W - PAD * 2) / (lonSpan * cosLat), (H - PAD * 2) / latSpan);
    return { centerLat: centerLat, centerLon: centerLon, cosLat: cosLat, scale: scale };
  }

  function project(view, lat, lon) {
    return {
      x: W / 2 + (lon - view.centerLon) * view.cosLat * view.scale,
      y: H / 2 - (lat - view.centerLat) * view.scale
    };
  }

  function invert(view, x, y) {
    return {
      lat: view.centerLat - (y - H / 2) / view.scale,
      lon: view.centerLon + (x - W / 2) / (view.cosLat * view.scale)
    };
  }

  function GeoMap(props) {
    var data = props.data || {};
    var cells = Array.isArray(data.cells) ? data.cells : [];
    var comparable = data.comparable === true;
    var currency = data.currency || 'RUB';
    var unit = data.unit || '';
    var unitLabel = Core.responseUnitLabel(data) || '₽/м²';
    var zoom = Core.num(data.zoom);
    if (zoom === null) zoom = Core.num(props.zoom);
    if (zoom === null) zoom = Core.GEO_ZOOM_DEFAULT;
    var resolution = Core.num(data.resolution);
    var bbox = Core.cleanBbox(props.bbox);

    var validCells = [];
    cells.forEach(function (cell, index) {
      if (!cell) return;
      var lat = Core.num(cell.lat);
      var lon = Core.num(cell.lon);
      if (lat === null || lon === null || lat < -90 || lat > 90 || lon < -180 || lon > 180) return;
      var listings = Core.num(cell.listings);
      var heatValue = comparable ? Core.num(cell.median_unit_price) : listings;
      validCells.push({
        cell: cell,
        key: String(cell.key != null ? cell.key : ('cell-' + index)),
        lat: lat,
        lon: lon,
        listings: listings,
        heatValue: heatValue
      });
    });
    var invalidCount = cells.length - validCells.length;
    var points = validCells.slice().sort(function (a, b) {
      return (a.listings || 0) - (b.listings || 0) || a.key.localeCompare(b.key);
    });
    var maxListings = 0;
    var heatValues = [];
    var hasHeat = false;
    points.forEach(function (p) {
      if (p.listings !== null && p.listings > maxListings) maxListings = p.listings;
      if (p.heatValue !== null) { hasHeat = true; heatValues.push(p.heatValue); }
    });
    var heatMin = hasHeat ? Math.min.apply(null, heatValues) : null;
    var heatMax = hasHeat ? Math.max.apply(null, heatValues) : null;

    var pointsKey = points.map(function (p) { return p.key + ':' + p.lat + ':' + p.lon; }).join('|');
    var dataKey = [zoom, Core.formatBboxParam(bbox), pointsKey].join('~');
    var fitted = fitView(points, bbox);

    var viewStateResult = React.useState(null);
    var viewState = viewStateResult[0];
    var setViewState = viewStateResult[1];
    var effectiveView = viewState && viewState.key === dataKey && viewState.view ? viewState.view : fitted;
    var isCustomView = !!(viewState && viewState.key === dataKey && viewState.view);

    var toolState = React.useState('move');
    var tool = toolState[0];
    var setTool = toolState[1];
    var hoverState = React.useState(null);
    var hoverKey = hoverState[0];
    var setHoverKey = hoverState[1];
    var selectedState = React.useState(null);
    var selectedKey = selectedState[0];
    var setSelectedKey = selectedState[1];
    var focusState = React.useState(0);
    var focusIndex = focusState[0];
    var setFocusIndex = focusState[1];
    var dragRectState = React.useState(null);
    var dragRect = dragRectState[0];
    var setDragRect = dragRectState[1];
    var panningState = React.useState(false);
    var panning = panningState[0];
    var setPanning = panningState[1];

    var svgRef = React.useRef(null);
    var cellRefs = React.useRef({});
    var dragRef = React.useRef(null);
    var didDragRef = React.useRef(false);

    var selectedPoint = null;
    for (var pi = 0; pi < points.length; pi += 1) {
      if (points[pi].key === selectedKey) { selectedPoint = points[pi]; break; }
    }
    var hoveredPoint = null;
    if (hoverKey) {
      for (var hi = 0; hi < points.length; hi += 1) {
        if (points[hi].key === hoverKey) { hoveredPoint = points[hi]; break; }
      }
    }
    var effectiveFocus = points.length ? Core.clamp(focusIndex, 0, points.length - 1) : 0;

    function heatText(value) {
      if (value === null) return '—';
      if (comparable) return Core.fmtUnit(value, unit, currency, unitLabel);
      return Core.fmtInt(value) + ' ' + Core.plural(value, 'объявление', 'объявления', 'объявлений');
    }

    function cellColor(point) {
      if (point.heatValue === null || !hasHeat || heatMin === null || heatMax === null) return '#E6EBF2';
      var t = heatMax > heatMin ? (point.heatValue - heatMin) / (heatMax - heatMin) : 0.55;
      return heatColor(t);
    }

    function cellLabel(point) {
      var cell = point.cell;
      var parts = ['Ячейка H3 ' + point.key + '.', 'Объявлений: ' + Core.fmtIntNoData(cell.listings) + '.'];
      if (comparable) {
        parts.push('Медиана удельной цены: ' + Core.fmtUnit(cell.median_unit_price, unit, currency, unitLabel) + '.');
      } else {
        parts.push('Ценовые показатели не рассчитываются для смешанной выборки.');
      }
      parts.push('Выборка: ' + Core.fmtIntNoData(cell.sample_size) + '.');
      if (cell.sufficient === false) parts.push('Мало данных.');
      if (selectedKey === point.key) parts.push('Ячейка выбрана.');
      parts.push('Нажмите, чтобы открыть детализацию.');
      return parts.join(' ');
    }

    function pointerPoint(event) {
      var svg = svgRef.current;
      if (!svg || !svg.getBoundingClientRect) return [0, 0];
      var rect = svg.getBoundingClientRect();
      if (!rect.width || !rect.height) return [0, 0];
      return [
        Core.clamp(((event.clientX - rect.left) / rect.width) * W, 0, W),
        Core.clamp(((event.clientY - rect.top) / rect.height) * H, 0, H)
      ];
    }

    function selectByKey(key, shouldFocus) {
      setSelectedKey(key);
      if (shouldFocus) {
        var node = cellRefs.current[key];
        if (node && node.focus) node.focus();
      }
    }

    function triggerBbox(start, end, view) {
      var a = invert(view, start[0], start[1]);
      var b = invert(view, end[0], end[1]);
      var minLat = Core.clamp(Math.min(a.lat, b.lat), -90, 90);
      var maxLat = Core.clamp(Math.max(a.lat, b.lat), -90, 90);
      var minLon = Core.clamp(Math.min(a.lon, b.lon), -180, 180);
      var maxLon = Core.clamp(Math.max(a.lon, b.lon), -180, 180);
      var next = Core.cleanBbox({ min_lat: minLat, min_lon: minLon, max_lat: maxLat, max_lon: maxLon });
      if (!next) return;
      dragRef.current = null;
      setDragRect(null);
      setPanning(false);
      setSelectedKey(null);
      didDragRef.current = true;
      window.setTimeout(function () { didDragRef.current = false; }, 0);
      if (typeof props.onBboxChange === 'function') props.onBboxChange(next);
    }

    function onPointerDown(event) {
      if (event.button != null && event.button !== 0) return;
      if (!effectiveView) return;
      var selectMode = tool === 'select' || event.shiftKey;
      var target = event.target;
      var cellEl = target && target.closest ? target.closest('[data-cell-key]') : null;
      if (!selectMode && cellEl) return; /* click on a cell selects it, not pan */
      event.preventDefault();
      var pt = pointerPoint(event);
      try { event.currentTarget.setPointerCapture(event.pointerId); } catch (error) { /* ignore */ }
      if (selectMode) {
        dragRef.current = { kind: 'select', startX: pt[0], startY: pt[1], view: effectiveView };
        setDragRect({ x: pt[0], y: pt[1], w: 0, h: 0 });
      } else {
        dragRef.current = { kind: 'pan', startX: pt[0], startY: pt[1], view: effectiveView };
        setPanning(true);
      }
    }

    function onPointerMove(event) {
      var drag = dragRef.current;
      if (!drag) return;
      var pt = pointerPoint(event);
      if (drag.kind === 'pan') {
        var dx = pt[0] - drag.startX;
        var dy = pt[1] - drag.startY;
        if (Math.abs(dx) + Math.abs(dy) > 4) didDragRef.current = true;
        var v = drag.view;
        var nextView = {
          centerLat: v.centerLat + dy / v.scale,
          centerLon: v.centerLon - dx / (v.cosLat * v.scale),
          cosLat: v.cosLat,
          scale: v.scale
        };
        setViewState({ key: dataKey, view: nextView });
      } else {
        var x = Math.min(drag.startX, pt[0]);
        var y = Math.min(drag.startY, pt[1]);
        var w = Math.abs(pt[0] - drag.startX);
        var hh = Math.abs(pt[1] - drag.startY);
        if (w + hh > 5) didDragRef.current = true;
        setDragRect({ x: x, y: y, w: w, h: hh, endX: pt[0], endY: pt[1] });
      }
    }

    function finishPointer(event, cancelled) {
      var drag = dragRef.current;
      if (!drag) return;
      dragRef.current = null;
      setPanning(false);
      try {
        if (event && event.currentTarget && event.currentTarget.releasePointerCapture && event.pointerId != null) {
          event.currentTarget.releasePointerCapture(event.pointerId);
        }
      } catch (error) { /* ignore */ }
      if (cancelled) {
        setDragRect(null);
        didDragRef.current = false;
        return;
      }
      if (drag.kind === 'select') {
        var pt = pointerPoint(event);
        var rx = Math.abs(pt[0] - drag.startX);
        var ry = Math.abs(pt[1] - drag.startY);
        if (rx >= 8 && ry >= 8) {
          triggerBbox([drag.startX, drag.startY], pt, drag.view);
        } else {
          setDragRect(null);
          if (didDragRef.current) {
            window.setTimeout(function () { didDragRef.current = false; }, 0);
          }
        }
      } else if (didDragRef.current) {
        /* Let the browser finish its click sequence first, then allow clicks. */
        window.setTimeout(function () { didDragRef.current = false; }, 0);
      }
    }

    function onCellKeyDown(event, index, point) {
      var next = null;
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown') next = Math.min(points.length - 1, index + 1);
      else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') next = Math.max(0, index - 1);
      else if (event.key === 'Home') next = 0;
      else if (event.key === 'End') next = points.length - 1;
      if (next !== null) {
        event.preventDefault();
        setFocusIndex(next);
        var node = cellRefs.current[points[next].key];
        if (node && node.focus) node.focus();
        return;
      }
      if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        selectByKey(point.key, true);
      } else if (event.key === 'Escape') {
        setSelectedKey(null);
      }
    }

    function panBy(axis, direction) {
      if (!effectiveView) return;
      var v = effectiveView;
      var latStep = (H / v.scale) * 0.2;
      var lonStep = (W / (v.scale * v.cosLat)) * 0.2;
      var next = {
        centerLat: v.centerLat + (axis === 'lat' ? direction * latStep : 0),
        centerLon: v.centerLon + (axis === 'lon' ? direction * lonStep : 0),
        cosLat: v.cosLat,
        scale: v.scale
      };
      setViewState({ key: dataKey, view: next });
    }

    function setZoom(delta) {
      var nextZoom = Core.clamp(Math.round(Number(zoom) || Core.GEO_ZOOM_DEFAULT) + delta, Core.GEO_ZOOM_MIN, Core.GEO_ZOOM_MAX);
      if (nextZoom === zoom) return;
      if (typeof props.onZoomChange === 'function') props.onZoomChange(nextZoom);
    }

    function resetArea() {
      if (typeof props.onBboxChange === 'function') props.onBboxChange(null);
    }

    var viewBounds = null;
    if (effectiveView) {
      viewBounds = {
        latMin: effectiveView.centerLat - (H / 2) / effectiveView.scale,
        latMax: effectiveView.centerLat + (H / 2) / effectiveView.scale,
        lonMin: effectiveView.centerLon - (W / 2) / (effectiveView.cosLat * effectiveView.scale),
        lonMax: effectiveView.centerLon + (W / 2) / (effectiveView.cosLat * effectiveView.scale)
      };
    }

    /* ---- SVG ---- */
    var svgChildren = [];
    svgChildren.push(h('rect', { key: 'bg', x: 0, y: 0, width: W, height: H, className: 'an-map__bg' }));
    var gridLines = [];
    for (var gi = 1; gi < 8; gi += 1) {
      gridLines.push(h('line', { key: 'gv-' + gi, x1: (W / 8) * gi, y1: 0, x2: (W / 8) * gi, y2: H, className: 'an-map__grid-line' }));
    }
    for (var gj = 1; gj < 6; gj += 1) {
      gridLines.push(h('line', { key: 'gh-' + gj, x1: 0, y1: (H / 6) * gj, x2: W, y2: (H / 6) * gj, className: 'an-map__grid-line' }));
    }
    svgChildren.push(h('g', { key: 'grid', 'aria-hidden': 'true' }, gridLines));

    if (effectiveView && points.length) {
      var cellNodes = points.map(function (point, index) {
        var projected = project(effectiveView, point.lat, point.lon);
        var r = 5 + 18 * Math.sqrt(maxListings > 0 ? (point.listings || 0) / maxListings : 0);
        r = Core.clamp(r, 4.5, 24);
        var selected = selectedKey === point.key;
        var hovered = hoverKey === point.key;
        return h('g', {
          key: point.key,
          ref: function (node) { cellRefs.current[point.key] = node; },
          'data-cell-key': point.key,
          role: 'button',
          tabIndex: index === effectiveFocus ? 0 : -1,
          'aria-label': cellLabel(point),
          'aria-pressed': selected ? 'true' : 'false',
          className: U.cx('an-map__cell', selected ? 'an-map__cell--selected' : '', hovered ? 'an-map__cell--hover' : ''),
          onFocus: function () { setFocusIndex(index); },
          onKeyDown: function (event) { onCellKeyDown(event, index, point); },
          onClick: function (event) {
            if (didDragRef.current) return;
            event.stopPropagation();
            selectByKey(point.key, false);
            if (event.currentTarget && event.currentTarget.focus) event.currentTarget.focus();
          },
          onMouseEnter: function () { setHoverKey(point.key); },
          onMouseLeave: function () { setHoverKey(function (previous) { return previous === point.key ? null : previous; }); }
        },
          h('title', null, cellLabel(point)),
          h('polygon', {
            points: hexPoints(projected.x, projected.y, r),
            fill: cellColor(point),
            className: 'an-map__hex'
          })
        );
      });
      svgChildren.push(h('g', { key: 'cells', className: 'an-map__cells' }, cellNodes));
    }

    if (dragRect) {
      svgChildren.push(h('rect', {
        key: 'selection', x: dragRect.x, y: dragRect.y, width: dragRect.w, height: dragRect.h,
        className: 'an-map__selection', 'aria-hidden': 'true'
      }));
    }

    var svg = points.length && effectiveView ? h('svg', {
      ref: svgRef,
      viewBox: '0 0 ' + W + ' ' + H,
      width: '100%',
      role: 'group',
      'aria-label': 'Схематичная карта H3-ячеек: ' + points.length + ' ячеек. Цвет — ' +
        (comparable ? 'медиана удельной цены' : 'количество объявлений') +
        ', размер — число объявлений. Используйте Tab для перехода к ячейкам, стрелки для перемещения между ними, Enter для детализации.',
      className: U.cx('an-map__svg', tool === 'select' ? 'an-map__svg--select' : '', panning ? 'an-map__svg--panning' : ''),
      onPointerDown: onPointerDown,
      onPointerMove: onPointerMove,
      onPointerUp: function (event) { finishPointer(event, false); },
      onPointerCancel: function (event) { finishPointer(event, true); },
      onPointerLeave: function () { setHoverKey(null); }
    }, svgChildren) : null;

    /* ---- Legend / detail ---- */
    var legend;
    if (!points.length) {
      legend = null;
    } else {
      var heatTitle = comparable ? 'Цвет — медиана удельной цены' : 'Цвет — число объявлений';
      var scaleNode = null;
      if (hasHeat && heatMin !== null && heatMax !== null) {
        scaleNode = h('div', { className: 'an-map__scale' },
          h('span', { className: 'an-map__scale-end' }, comparable ? Core.fmtUnit(heatMin, unit, currency, unitLabel) : Core.fmtInt(heatMin)),
          h('span', { className: 'an-map__gradient', 'aria-hidden': 'true' }),
          h('span', { className: 'an-map__scale-end' }, comparable ? Core.fmtUnit(heatMax, unit, currency, unitLabel) : Core.fmtInt(heatMax))
        );
      } else if (comparable) {
        scaleNode = h('p', { className: 'small muted an-map__legend-note' },
          'Медианы удельной цены для ячеек не рассчитаны — они показаны нейтральным цветом; размер отражает число объявлений.');
      }
      legend = h('div', { className: 'an-map__legend' },
        h('div', { className: 'an-map__legend-title' }, 'Легенда'),
        h('div', { className: 'an-map__legend-row' },
          h('span', { className: 'an-map__legend-swatch an-map__legend-swatch--neutral', 'aria-hidden': 'true' }),
          h('span', null, heatTitle)
        ),
        scaleNode,
        h('p', { className: 'small muted an-map__legend-note' },
          'Размер шестиугольника — число объявлений (от ' + Core.fmtInt(Math.min.apply(null, points.map(function (p) { return p.listings || 0; }))) + ' до ' + Core.fmtInt(maxListings) + ').'),
        comparable && cells.some(function (c) { return c && c.median_unit_price == null; })
          ? h('p', { className: 'small muted an-map__legend-note' }, 'Ячейки без медианы выделены нейтральным цветом.')
          : null
      );
    }

    var detailNode;
    if (selectedPoint) {
      var c = selectedPoint.cell;
      var detailItems = [
        { label: 'Объявлений', value: Core.fmtIntNoData(c.listings) },
        { label: 'Выборка', value: Core.fmtIntNoData(c.sample_size) }
      ];
      if (comparable) {
        detailItems.push({ label: 'Медиана уд. цены', value: Core.fmtUnit(c.median_unit_price, unit, currency, unitLabel) });
        detailItems.push({ label: 'Медиана цены', value: Core.fmtPrice(c.median_price, currency) });
        detailItems.push({ label: 'P25 уд. цены', value: Core.fmtUnit(c.p25_unit_price, unit, currency, unitLabel) });
        detailItems.push({ label: 'P75 уд. цены', value: Core.fmtUnit(c.p75_unit_price, unit, currency, unitLabel) });
      } else {
        detailItems.push({ label: 'Ценовые показатели', value: 'не рассчитываются для смешанной выборки' });
      }
      detailItems.push({ label: 'Координаты', value: selectedPoint.lat.toFixed(5) + ', ' + selectedPoint.lon.toFixed(5), mono: true });
      var sufficient = c.sufficient === true ? h(P.Badge, { tone: 'success' }, 'Достаточная выборка')
        : c.sufficient === false ? h(P.Badge, { tone: 'warning' }, 'Мало данных')
        : h(P.Badge, { tone: 'neutral' }, 'Нет оценки достаточности');
      detailNode = h('aside', { className: 'an-map__detail', 'aria-label': 'Детализация H3-ячейки' },
        h('div', { className: 'an-map__detail-head' },
          h('div', null,
            h('h3', { className: 'an-map__detail-title' }, 'Детализация ячейки'),
            h('div', { className: 'small muted mono an-map__detail-key' }, pointKey(selectedPoint))
          ),
          h(P.IconButton, {
            bordered: true, size: 'sm', 'aria-label': 'Закрыть детализацию ячейки',
            onClick: function () { setSelectedKey(null); setFocusIndex(effectiveFocus); }
          }, h(P.Icon, { name: 'x', size: 16 }))
        ),
        h(P.DetailList, { items: detailItems }),
        h('div', { className: 'an-map__detail-status' }, sufficient)
      );
    } else {
      detailNode = h('aside', { className: 'an-map__detail an-map__detail--hint', 'aria-label': 'Подсказка по карте' },
        h('div', { className: 'an-map__hint-mark', 'aria-hidden': 'true' }, h(P.Icon, { name: 'map-pin', size: 20 })),
        h('h3', { className: 'an-map__detail-title' }, 'Детализация ячейки'),
        h('p', { className: 'small muted' }, 'Нажмите на шестиугольник, чтобы увидеть количество объявлений, медиану, P25/P75 и размер выборки.'),
        h('p', { className: 'small muted' }, 'Клавиатура: Tab — к ячейкам, стрелки — между ячейками, Enter — детали.'),
        effectiveFocus !== null && points[effectiveFocus]
          ? h('p', { className: 'small muted an-map__focus-hint' }, 'Первая ячейка для Tab: ' + points[effectiveFocus].key)
          : null
      );
    }

    var hoverNode = h('div', { className: 'an-map__hover small muted' },
      hoveredPoint
        ? h('span', null,
            h('strong', null, 'Наведение: '), hoveredPoint.key + ' · ' + Core.fmtIntNoData(hoveredPoint.cell.listings) + ' ' +
            Core.plural(hoveredPoint.cell.listings, 'объявление', 'объявления', 'объявлений') +
            (comparable ? ' · медиана ' + Core.fmtUnit(hoveredPoint.cell.median_unit_price, unit, currency, unitLabel) : '')
          )
        : h('span', null, 'Наведите на ячейку для краткой подсказки; клик откроет детализацию.')
    );

    var liveText = selectedPoint
      ? 'Выбрана ячейка ' + selectedPoint.key + ': ' + Core.fmtIntNoData(selectedPoint.cell.listings) + ' объявлений' +
        (comparable ? ', медиана удельной цены ' + Core.fmtUnit(selectedPoint.cell.median_unit_price, unit, currency, unitLabel) : '') + '.'
      : '';

    var zoomOutDisabled = zoom <= Core.GEO_ZOOM_MIN;
    var zoomInDisabled = zoom >= Core.GEO_ZOOM_MAX;
    var resetCenterDisabled = !isCustomView;

    var mapStage;
    if (!svg) {
      mapStage = h('div', { className: 'an-map__empty' },
        h(P.EmptyState, {
          icon: 'map',
          title: cells.length ? 'Нет H3-ячеек с координатами' : 'Нет H3-ячеек для карты',
          text: cells.length
            ? 'В ответе есть ячейки, но у них нет корректных координат. Сбросьте область или измените фильтры.'
            : 'Сервер не вернул агрегированные ячейки для выбранных фильтров. Измените фильтры или сбросьте область.',
          action: bbox
            ? h(P.Button, { variant: 'secondary', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 16 }), onClick: resetArea }, 'Сбросить область')
            : null
        })
      );
    } else {
      mapStage = h(React.Fragment, null,
        h('div', { className: 'an-map__canvas-wrap' }, svg,
          h('div', { className: 'an-map__north', 'aria-hidden': 'true' }, 'С ↑')
        ),
        viewBounds ? h('div', { className: 'an-map__viewinfo small muted' },
          'Вид: широта ' + viewBounds.latMin.toFixed(2) + '…' + viewBounds.latMax.toFixed(2) +
          '°, долгота ' + viewBounds.lonMin.toFixed(2) + '…' + viewBounds.lonMax.toFixed(2) + '°. ' +
          (tool === 'select'
            ? 'Рамка области: зажмите кнопку мыши и растяните прямоугольник.'
            : 'Перемещение: тяните карту мышью или используйте кнопки-стрелки. Для рамки удерживайте Shift.')
        ) : null
      );
    }

    return h('div', { className: 'an-map' },
      h('div', { className: 'an-map__note' },
        h('span', { className: 'an-map__note-icon', 'aria-hidden': 'true' }, h(P.Icon, { name: 'info', size: 17 })),
        h('div', null,
          h('strong', null, 'Схематичная карта: агрегированные H3-ячейки без подложки. '),
          'Это не географическая карта с улицами: показаны только серверные H3-агрегаты. Цвет — ',
          comparable ? 'медиана удельной цены' : 'количество объявлений',
          ', размер — число объявлений. Масштаб меняет zoom и разрешение H3 на сервере.',
          h('span', { className: 'an-map__note-extra' },
            ' Клик по ячейке открывает детализацию; рамка области задаёт bbox.')
        )
      ),
      h('div', { className: 'an-map__toolbar' },
        h('div', { className: 'an-map__group', role: 'group', 'aria-label': 'Масштаб карты' },
          h(P.IconButton, {
            id: 'analytics-geo-zoom-out', bordered: true, 'aria-label': 'Уменьшить масштаб карты', title: 'Уменьшить zoom',
            disabled: zoomOutDisabled, onClick: function () { setZoom(-1); }
          }, h(P.Icon, { name: 'zoom-out', size: 17 })),
          h('span', { className: 'an-map__zoom-status small', 'aria-live': 'polite' },
            'zoom ' + zoom + ' · H3 res ' + (resolution !== null ? resolution : '—')
          ),
          h(P.IconButton, {
            id: 'analytics-geo-zoom-in', bordered: true, 'aria-label': 'Увеличить масштаб карты', title: 'Увеличить zoom',
            disabled: zoomInDisabled, onClick: function () { setZoom(1); }
          }, h(P.Icon, { name: 'zoom-in', size: 17 }))
        ),
        h('div', { className: 'an-map__group', role: 'group', 'aria-label': 'Инструмент карты' },
          h(P.Button, {
            variant: tool === 'move' ? 'primary' : 'secondary', size: 'sm',
            'aria-pressed': tool === 'move' ? 'true' : 'false', 'data-map-tool': 'move',
            iconLeft: h(P.Icon, { name: 'move', size: 15 }),
            onClick: function () { setTool('move'); }
          }, 'Перемещение'),
          h(P.Button, {
            variant: tool === 'select' ? 'primary' : 'secondary', size: 'sm',
            'aria-pressed': tool === 'select' ? 'true' : 'false', 'data-map-tool': 'select',
            iconLeft: h(P.Icon, { name: 'square-dashed-mouse-pointer', size: 15 }),
            onClick: function () { setTool('select'); }
          }, 'Рамка области')
        ),
        h('div', { className: 'an-map__group', role: 'group', 'aria-label': 'Сдвиг карты кнопками' },
          h(P.IconButton, { id: 'analytics-geo-pan-left', bordered: true, 'aria-label': 'Сдвинуть область просмотра на запад', title: 'На запад', onClick: function () { panBy('lon', -1); } }, h(P.Icon, { name: 'arrow-left', size: 16 })),
          h(P.IconButton, { id: 'analytics-geo-pan-up', bordered: true, 'aria-label': 'Сдвинуть область просмотра на север', title: 'На север', onClick: function () { panBy('lat', 1); } }, h(P.Icon, { name: 'arrow-up', size: 16 })),
          h(P.IconButton, { id: 'analytics-geo-pan-down', bordered: true, 'aria-label': 'Сдвинуть область просмотра на юг', title: 'На юг', onClick: function () { panBy('lat', -1); } }, h(P.Icon, { name: 'arrow-down', size: 16 })),
          h(P.IconButton, { id: 'analytics-geo-pan-right', bordered: true, 'aria-label': 'Сдвинуть область просмотра на восток', title: 'На восток', onClick: function () { panBy('lon', 1); } }, h(P.Icon, { name: 'arrow-right', size: 16 })),
          h(P.IconButton, {
            id: 'analytics-geo-center', bordered: true, 'aria-label': 'Центрировать карту по ячейкам', title: 'Центрировать карту',
            disabled: resetCenterDisabled, onClick: function () { setViewState(null); }
          }, h(P.Icon, { name: 'crosshair', size: 16 }))
        ),
        h(P.Button, {
          id: 'analytics-geo-reset-bbox', variant: 'secondary', size: 'sm',
          iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }),
          disabled: !bbox, onClick: resetArea
        }, 'Сбросить область')
      ),
      bbox
        ? h('div', { className: 'an-map__bbox small' },
            h(P.Icon, { name: 'square-dashed', size: 15 }),
            h('span', null, 'Область bbox: ' + Core.formatBboxText(bbox) + '. Показаны ячейки только внутри области.')
          )
        : null,
      h('div', { className: 'an-map__layout' },
        h('div', { className: 'an-map__stage' }, mapStage),
        h('div', { className: 'an-map__side' },
          hoverNode,
          legend,
          detailNode
        )
      ),
      invalidCount > 0
        ? h('p', { className: 'small muted an-map__invalid' }, 'Ячеек без корректных координат: ' + invalidCount + ' — они не показаны на карте.')
        : null,
      h('div', { className: 'visually-hidden', role: 'status', 'aria-live': 'polite', 'aria-atomic': 'true' }, liveText)
    );
  }

  function pointKey(point) {
    return 'H3 key: ' + point.key;
  }

  window.AnalyticsGeoMap = {
    GeoMap: GeoMap,
    HEAT_STOPS: HEAT_STOPS
  };
})();
