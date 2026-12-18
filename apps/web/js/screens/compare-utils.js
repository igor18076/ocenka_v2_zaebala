/* =====================================================================
   Compare helpers — pure functions for the comparable comparison screen.
   Plain ES2019, no React, no DOM except optional localStorage access.
   Attached to window.CompareUtils. Loaded BEFORE ProjectCompare.jsx.
   Shared read-only formatting of snapshots, score explanations, the
   comparative formula and the localStorage hand-off with ObjectCard.

   IMPORTANT: the adjusted price per m² here is a *preview*:
     (price / area) × (1 + (torg + loc + rep + flr) / 100)
   It follows services/valuation compute_comparative.go 1:1 (adjustments
   are added algebraically, one factor), without weights and without
   rounding. Weights/rounding are applied by the valuation service only.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;

  /* ------------------------------------------------------------------ */
  /* Statuses                                                           */
  /* ------------------------------------------------------------------ */

  var STATUS_LIST = [
    { value: 'all', label: 'Все' },
    { value: 'proposed', label: 'Предложенные' },
    { value: 'selected', label: 'Выбранные' },
    { value: 'approved', label: 'Утверждённые' },
    { value: 'rejected', label: 'Отклонённые' },
    { value: 'not_used', label: 'Не использованы' },
    { value: 'excluded', label: 'Исключённые' }
  ];

  var STATUS_META = {
    proposed: { label: 'Предложен системой', tone: 'neutral' },
    selected: { label: 'Выбран пользователем', tone: 'brand' },
    approved: { label: 'Утверждён', tone: 'success' },
    rejected: { label: 'Отклонён', tone: 'danger' },
    not_used: { label: 'Не использован', tone: 'outline' },
    excluded: { label: 'Исключён', tone: 'warning' }
  };

  function statusMeta(status) {
    return STATUS_META[status] || { label: status ? String(status) : '—', tone: 'outline' };
  }

  function statusLabel(status) {
    return statusMeta(status).label;
  }

  /* ------------------------------------------------------------------ */
  /* localStorage bridge with ObjectCard («Добавить к сравнению»)       */
  /* ------------------------------------------------------------------ */

  var COMPARE_STORAGE_PREFIX = 'ocenka.compare.ids.';

  function compareStorageKey(projectId) {
    return COMPARE_STORAGE_PREFIX + String(projectId || '');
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
    var clean = [];
    (ids || []).forEach(function (value) {
      var text = value == null ? '' : String(value).trim();
      if (text && clean.indexOf(text) === -1) clean.push(text);
    });
    try {
      if (clean.length) window.localStorage.setItem(compareStorageKey(projectId), JSON.stringify(clean));
      else window.localStorage.removeItem(compareStorageKey(projectId));
    } catch (error) {
      /* localStorage может быть недоступен — сравнение продолжит работать */
    }
    return clean;
  }

  function rememberCompareIds(projectId, ids) {
    var merged = readCompareIds(projectId);
    (ids || []).forEach(function (value) {
      var text = value == null ? '' : String(value).trim();
      if (text && merged.indexOf(text) === -1) merged.push(text);
    });
    return writeCompareIds(projectId, merged);
  }

  function clearCompareIds(projectId) {
    return writeCompareIds(projectId, []);
  }

  function forgetCompareIds(projectId, ids) {
    var drop = [];
    (ids || []).forEach(function (value) {
      var text = value == null ? '' : String(value).trim();
      if (text) drop.push(text);
    });
    var kept = readCompareIds(projectId).filter(function (value) { return drop.indexOf(value) === -1; });
    return writeCompareIds(projectId, kept);
  }

  /* ------------------------------------------------------------------ */
  /* Primitive readers                                                  */
  /* ------------------------------------------------------------------ */

  function text(value) {
    if (value == null) return '';
    if (typeof value === 'string') return value.trim();
    if (typeof value === 'number') return isFinite(value) ? String(value) : '';
    if (typeof value === 'boolean') return value ? 'да' : 'нет';
    return '';
  }

  function num(value) {
    if (value == null || value === '' || typeof value === 'boolean') return null;
    if (typeof value === 'number') return isFinite(value) ? value : null;
    var raw = String(value).trim().replace(/\u00A0/g, '').replace(/\s+/g, '').replace(',', '.');
    if (raw === '') return null;
    var direct = Number(raw);
    if (isFinite(direct)) return direct;
    var match = /-?\d+(?:\.\d+)?/.exec(raw);
    if (!match) return null;
    var parsed = Number(match[0]);
    return isFinite(parsed) ? parsed : null;
  }

  function firstDefined() {
    for (var i = 0; i < arguments.length; i += 1) {
      if (arguments[i] != null && arguments[i] !== '') return arguments[i];
    }
    return null;
  }

  function attrsOf(value) {
    return value && typeof value.attributes === 'object' && value.attributes && !Array.isArray(value.attributes)
      ? value.attributes
      : {};
  }

  function readSnapshot(item) {
    return item && item.snapshot && typeof item.snapshot === 'object' && !Array.isArray(item.snapshot)
      ? item.snapshot
      : {};
  }

  function readAddress(item) {
    var s = readSnapshot(item);
    return text(firstDefined(s.address, attrsOf(s).address));
  }

  function readSource(item) {
    var s = readSnapshot(item);
    return text(firstDefined(item && item.source, s.source));
  }

  function readSourceUrl(item) {
    var s = readSnapshot(item);
    var raw = firstDefined(s.source_url, item && item.source_url);
    return raw ? U.safeExternalUrl(raw) : '';
  }

  function readObservedAt(item) {
    var s = readSnapshot(item);
    return firstDefined(item && item.observed_at, s.observed_at);
  }

  function readListingId(item) {
    var s = readSnapshot(item);
    return text(firstDefined(s.listing_id, s.listingId));
  }

  function readObservationId(item) {
    var s = readSnapshot(item);
    return text(firstDefined(item && item.observation_id, s.observation_id));
  }

  /* Stable identifiers a comparable can be addressed by. The first one is
     what we put into localStorage / cmp_ids: listing_id is what ObjectCard
     writes, so the two entry points resolve to the same comparable. */
  function comparableRefs(item) {
    var out = [];
    function add(value) {
      var v = text(value);
      if (v && out.indexOf(v) === -1) out.push(v);
    }
    add(readListingId(item));
    add(readObservationId(item));
    add(readSnapshot(item).observation_id);
    add(item && item.id);
    return out;
  }

  function primaryRef(item) {
    var refs = comparableRefs(item);
    return refs.length ? refs[0] : '';
  }

  function readArea(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    var value = num(firstDefined(s.area_m2, s.area, a.area_m2, a.area));
    return value != null && value > 0 ? value : null;
  }

  function readRoomsValue(value) {
    if (value == null || value === '') return null;
    if (typeof value === 'string' && /студи/i.test(value)) return 0;
    var n = num(value);
    if (n == null || n < 0) return null;
    return n;
  }

  function readRooms(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    return readRoomsValue(firstDefined(s.rooms, s.rooms_count, a.rooms, a.rooms_count, s.rooms_total));
  }

  function readFloor(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    var value = num(firstDefined(s.floor, a.floor));
    return value == null || value < 0 ? null : value;
  }

  function readFloorsTotal(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    var value = num(firstDefined(s.floors_total, s.floors, s.building_floors, a.floors_total, a.floors, a.building_floors));
    return value != null && value > 0 ? value : null;
  }

  function readYearBuilt(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    var value = num(firstDefined(s.year_built, s.year, a.year_built, a.year));
    return value != null && value > 0 ? Math.round(value) : null;
  }

  function readWalls(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    return text(firstDefined(s.wall_material, s.walls, s.house_type, a.wall_material, a.walls, a.house_type));
  }

  function readCondition(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    return text(firstDefined(s.condition, s.state, a.condition, a.state));
  }

  function readPropertyType(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    return text(firstDefined(s.property_type, s.kind, s.category, a.property_type, a.kind));
  }

  function readPrice(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    var value = num(firstDefined(s.price, a.price));
    return value != null && value > 0 ? value : null;
  }

  function readCurrency(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    return text(firstDefined(s.currency, a.currency));
  }

  /* Price per m²: prefer the server's value; otherwise derive price/area
     and flag it as computed (the UI must not present derived data as a
     server-provided fact). */
  function pricePerM2Info(snapshotOrItem) {
    var s = snapshotOrItem && snapshotOrItem.snapshot ? readSnapshot(snapshotOrItem) : (snapshotOrItem || {});
    var a = attrsOf(s);
    var direct = num(firstDefined(s.price_per_m2, a.price_per_m2));
    if (direct != null && direct > 0) return { value: direct, computed: false };
    var price = readPrice(s);
    var area = readArea(s);
    if (price != null && area != null && area > 0) return { value: price / area, computed: true };
    return null;
  }

  function readPricePerM2(snapshot) {
    var info = pricePerM2Info(snapshot);
    return info ? info.value : null;
  }

  /* ------------------------------------------------------------------ */
  /* Asset (subject)                                                   */
  /* ------------------------------------------------------------------ */

  var KIND_LABELS = {
    land: 'Земельный участок',
    plot: 'Земельный участок',
    apartment: 'Квартира',
    flat: 'Квартира',
    room: 'Комната',
    residential_house: 'Жилой дом',
    house: 'Жилой дом',
    houses: 'Жилой дом',
    townhouse: 'Таунхаус',
    commercial: 'Коммерческое помещение',
    garage: 'Гараж',
    parking: 'Машино-место',
    other: 'Прочее'
  };

  function kindKey(value) {
    return text(value).toLowerCase().replace(/[\s-]+/g, '_');
  }

  function normalizeKind(value) {
    var key = kindKey(value);
    if (key === 'plot' || key === 'land_plot' || key === 'земельный_участок') return 'land';
    if (key === 'flat' || key === 'квартира') return 'apartment';
    if (key === 'house' || key === 'houses' || key === 'residential_house' || key === 'жилой_дом') return 'residential_house';
    if (key === 'commercial' || key === 'commercial_property') return 'commercial';
    if (key === 'garage') return 'garage';
    if (key === 'parking') return 'parking';
    if (key === 'room') return 'room';
    if (key === 'other') return 'other';
    return key;
  }

  function kindLabel(value) {
    var raw = text(value);
    if (!raw) return '';
    var key = kindKey(raw);
    if (KIND_LABELS[key]) return KIND_LABELS[key];
    var normalized = normalizeKind(raw);
    if (KIND_LABELS[normalized]) return KIND_LABELS[normalized];
    return raw;
  }

  function subjectOf(asset) {
    var a = attrsOf(asset || {});
    var src = asset || {};
    var addressParts = [];
    [src.address, a.address, src.city, src.region].forEach(function (part) {
      var value = text(part);
      if (value && addressParts.indexOf(value) === -1) addressParts.push(value);
    });
    var price = num(firstDefined(src.price, src.market_price, src.market_value, a.price, a.market_price));
    var area = readArea(src);
    var directPpm2 = num(firstDefined(src.price_per_m2, a.price_per_m2));
    var ppm2 = null;
    var ppm2Computed = false;
    if (directPpm2 != null && directPpm2 > 0) ppm2 = directPpm2;
    else if (price != null && price > 0 && area != null) { ppm2 = price / area; ppm2Computed = true; }
    var floors = readFloorsTotal(src);
    return {
      id: text(src.id),
      kind: text(firstDefined(src.kind, src.type, a.kind, a.type)),
      kindLabel: kindLabel(firstDefined(src.kind, src.type, a.kind, a.type)),
      address: addressParts.join(', '),
      city: text(src.city),
      region: text(src.region),
      cadastralNo: text(firstDefined(src.cadastral_no, a.cadastral_no)),
      areaM2: area,
      rooms: readRoomsValue(firstDefined(src.rooms, a.rooms, a.rooms_count, src.rooms_total)),
      floor: (function () { var v = num(firstDefined(src.floor, a.floor)); return v == null || v < 0 ? null : v; })(),
      floorsTotal: floors,
      yearBuilt: readYearBuilt(src),
      walls: readWalls(src),
      condition: readCondition(src),
      price: price != null && price > 0 ? price : null,
      pricePerM2: ppm2,
      pricePerM2Computed: ppm2Computed,
      currency: text(firstDefined(src.currency, a.currency)),
      lat: num(firstDefined(src.lat, a.lat)),
      lon: num(firstDefined(src.lon, a.lon))
    };
  }

  /* ------------------------------------------------------------------ */
  /* Score                                                              */
  /* ------------------------------------------------------------------ */

  /* Backend returns score in 0..1 as a decimal string (e.g. "0.9907").
     The UI shows a 0..100 scale; accept an already-normalised 0..100
     value defensively (if a future API changes the scale). */
  function scorePercent(value) {
    var n = num(value);
    if (n == null || n < 0) return null;
    if (n <= 1) return n * 100;
    if (n <= 100) return n;
    return null;
  }

  function fmtScore100(value) {
    var pct = scorePercent(value);
    return pct == null ? '—' : U.fmtNumber(pct, 1);
  }

  /* ------------------------------------------------------------------ */
  /* Score explanation                                                  */
  /* ------------------------------------------------------------------ */

  var COMPONENT_LABELS = {
    area: 'Площадь',
    type: 'Тип объекта',
    recency: 'Давность наблюдения',
    distance: 'Расстояние',
    rooms: 'Комнатность',
    price: 'Цена',
    price_per_m2: 'Цена за м²',
    condition: 'Состояние',
    year: 'Год постройки',
    floor: 'Этаж',
    walls: 'Стены'
  };

  var LEGACY_LABELS = {
    area_delta: 'Отклонение площади',
    distance: 'Расстояние',
    price_per_m2: 'Цена за м²',
    score: 'Итоговая оценка'
  };

  function componentLabel(name) {
    var key = text(name);
    return COMPONENT_LABELS[key] || U.humanizeKey(key) || 'Критерий';
  }

  function fmtComponentValue(value) {
    var n = num(value);
    if (n == null) return '—';
    return U.fmtPercent(n * 100, n * 100 < 10 ? 1 : 0);
  }

  function normalizeDetail(value) {
    if (value == null) return '';
    if (typeof value === 'string') return value;
    try { return JSON.stringify(value); } catch (error) { return String(value); }
  }

  /* Translate the few deterministic baseline-v2 detail templates to
     Russian. Anything unknown is shown verbatim (never invented). */
  function fmtComponentDetail(detail) {
    var raw = normalizeDetail(detail);
    if (!raw) return '';
    var textValue = raw.trim();
    if (textValue === 'same property type') return 'тот же тип объекта';
    if (textValue === 'same property group') return 'та же группа объектов';
    if (textValue === 'different property type') return 'другой тип объекта';
    var m = /^\|Δ\|=([\d.,]+)\s*m²,\s*subject=([\d.,]+)\s*m²$/i.exec(textValue);
    if (m) return '|Δ| = ' + m[1] + ' м²; площадь объекта оценки — ' + m[2] + ' м²';
    m = /^([\d.,]+)\s+days?\s+before\s+(?:the\s+)?reference\s+date$/i.exec(textValue);
    if (m) return m[1] + ' дн. до даты оценки';
    m = /^distance\s+([\d.,]+)\s*m,\s*radius\s+([\d.,]+)\s*m$/i.exec(textValue);
    if (m) return m[1] + ' м от объекта; радиус поиска — ' + m[2] + ' м';
    m = /^subject=(\d+)\s+rooms?,\s*candidate=(\d+)\s+rooms?,\s*\|Δ\|=(\d+)$/i.exec(textValue);
    if (m) return 'комнат у объекта — ' + m[1] + ', у аналога — ' + m[2] + ', |Δ| = ' + m[3];
    return raw;
  }

  /* Normalises both the structured baseline-v2 explanation
     {algorithm_version, score, weights, components[]} and the legacy
     key/value object used by older fixtures. */
  function explanationOf(item) {
    var raw = item && item.score_explanation;
    var out = {
      present: false,
      structured: false,
      algorithm: '',
      score: scorePercent(item && item.score),
      components: [],
      weights: [],
      missing: [],
      legacy: [],
      availableWeightSum: 0,
      weightSum: 0,
      scoreFromComponents: null,
      raw: raw || null
    };
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
    out.present = true;

    if (Array.isArray(raw.components)) {
      out.structured = true;
      out.algorithm = text(raw.algorithm_version);
      if (raw.score != null) out.score = scorePercent(raw.score);
      var totalWeight = 0;
      var rawComponents = raw.components.filter(function (c) { return c && typeof c === 'object'; });
      out.components = rawComponents.map(function (c, index) {
        var name = text(firstDefined(c.name, c.key)) || 'component_' + (index + 1);
        var weight = num(c.weight);
        if (weight == null) weight = 0;
        var value = num(c.value);
        var contribution = num(c.contribution);
        if (contribution == null && value != null) contribution = weight * value;
        var distance = num(firstDefined(c.distance_m, c.distanceM));
        if (distance == null) {
          var fromDetail = /distance\s+([\d.,]+)\s*m/i.exec(normalizeDetail(c.detail));
          if (fromDetail) distance = num(fromDetail[1]);
        }
        totalWeight += weight;
        return {
          name: name,
          label: componentLabel(name),
          weight: weight,
          weightPct: null,
          value: value,
          valueText: fmtComponentValue(value),
          contribution: contribution,
          points: null,
          detail: normalizeDetail(c.detail),
          detailText: fmtComponentDetail(c.detail),
          distanceM: distance
        };
      });
      out.weightSum = totalWeight;
      out.availableWeightSum = totalWeight;
      var pointsSum = 0;
      out.components.forEach(function (c) {
        if (totalWeight > 0) {
          c.weightPct = (c.weight / totalWeight) * 100;
          if (c.contribution != null) {
            c.points = (c.contribution / totalWeight) * 100;
            pointsSum += c.points;
          }
        }
      });
      out.scoreFromComponents = totalWeight > 0 ? pointsSum : null;

      var usedNames = {};
      out.components.forEach(function (c) { usedNames[c.name] = true; });
      if (raw.weights && typeof raw.weights === 'object' && !Array.isArray(raw.weights)) {
        Object.keys(raw.weights).forEach(function (key) {
          if (usedNames[key]) return;
          var weight = num(raw.weights[key]);
          var missingCriterion = { name: key, label: componentLabel(key), weight: weight };
          out.weights.push(missingCriterion);
          out.missing.push(missingCriterion);
        });
      }
      return out;
    }

    /* Legacy: flat object of readable metrics / arbitrary explanation keys. */
    Object.keys(raw).forEach(function (key) {
      var value = raw[key];
      if (value == null || value === '') return;
      if (typeof value === 'object') return;
      out.legacy.push({
        key: key,
        label: LEGACY_LABELS[key] || COMPONENT_LABELS[key] || U.humanizeKey(key),
        value: String(value)
      });
    });
    return out;
  }

  /* ------------------------------------------------------------------ */
  /* Adjustments                                                        */
  /* ------------------------------------------------------------------ */

  var ADJUSTMENT_FIELDS = [
    { key: 'torg', label: 'Торг', rowLabel: 'Поправка на торг, %', aliases: ['torg_pct', 'adj_torg_pct', 'torg', 'adj_torg'] },
    { key: 'loc', label: 'Локация', rowLabel: 'Поправка на локацию, %', aliases: ['loc_pct', 'adj_loc_pct', 'loc', 'adj_loc'] },
    { key: 'rep', label: 'Ремонт/состояние', rowLabel: 'Поправка на ремонт/состояние, %', aliases: ['rep_pct', 'adj_rep_pct', 'rep', 'adj_rep', 'cond_pct', 'adj_cond_pct'] },
    { key: 'flr', label: 'Этаж', rowLabel: 'Поправка на этаж, %', aliases: ['flr_pct', 'adj_flr_pct', 'flr', 'adj_flr'] }
  ];

  /* Returns:
     recognized — snapshot.adjustments is an object with at least one of the
                  four percentage keys (the shape the valuation service reads);
     zeroDefault — adjustments are absent; the method treats them as 0%;
     legacy — something is present but not in the recognised shape (e.g. the
              old array from legacy import) — the formula is NOT computed;
     set — which of the four keys were explicitly provided;
     torg/loc/rep/flr — numeric values (0 for unset keys when recognised);
     sumPct — algebraic sum (or null when unrecognised). */
  function adjustmentsOf(item) {
    var snapshot = readSnapshot(item);
    var raw = snapshot.adjustments;
    var result = {
      present: raw != null,
      recognized: false,
      zeroDefault: false,
      legacy: false,
      set: { torg: false, loc: false, rep: false, flr: false },
      torg: null,
      loc: null,
      rep: null,
      flr: null,
      sumPct: null,
      count: 0,
      raw: raw == null ? null : raw
    };
    if (raw == null) {
      result.recognized = true;
      result.zeroDefault = true;
      result.torg = 0;
      result.loc = 0;
      result.rep = 0;
      result.flr = 0;
      result.sumPct = 0;
      return result;
    }
    if (typeof raw !== 'object' || Array.isArray(raw)) {
      result.legacy = true;
      return result;
    }
    ADJUSTMENT_FIELDS.forEach(function (field) {
      var found = null;
      for (var i = 0; i < field.aliases.length; i += 1) {
        var alias = field.aliases[i];
        if (Object.prototype.hasOwnProperty.call(raw, alias) && raw[alias] != null && raw[alias] !== '') {
          found = raw[alias];
          break;
        }
      }
      var value = found == null ? null : num(found);
      if (value != null) {
        result[field.key] = value;
        result.set[field.key] = true;
        result.count += 1;
      }
    });
    if (!result.count) {
      result.legacy = true;
      return result;
    }
    result.recognized = true;
    ['torg', 'loc', 'rep', 'flr'].forEach(function (key) {
      if (result[key] == null) result[key] = 0;
    });
    result.sumPct = result.torg + result.loc + result.rep + result.flr;
    return result;
  }

  function adjustedPricePerM2(item) {
    var snapshot = readSnapshot(item);
    var price = readPrice(snapshot);
    var area = readArea(snapshot);
    var adj = adjustmentsOf(item);
    if (!adj.recognized) return null;
    if (price == null || area == null || area <= 0) return null;
    var base = price / area;
    var factor = 1 + (adj.sumPct || 0) / 100;
    return {
      value: base * factor,
      base: base,
      factor: factor,
      sumPct: adj.sumPct || 0,
      adjustments: adj
    };
  }

  /* ------------------------------------------------------------------ */
  /* Distance                                                           */
  /* ------------------------------------------------------------------ */

  function haversineM(lat1, lon1, lat2, lon2) {
    var toRad = Math.PI / 180;
    var dLat = (lat2 - lat1) * toRad;
    var dLon = (lon2 - lon1) * toRad;
    var a = Math.sin(dLat / 2) * Math.sin(dLat / 2) +
      Math.cos(lat1 * toRad) * Math.cos(lat2 * toRad) * Math.sin(dLon / 2) * Math.sin(dLon / 2);
    return 2 * 6371000 * Math.asin(Math.min(1, Math.sqrt(a)));
  }

  /* Prefer the distance computed by the market scorer (distance_m in the
     explanation); fall back to coordinates of both objects. */
  function distanceFor(item, subject) {
    var ex = explanationOf(item);
    for (var i = 0; i < ex.components.length; i += 1) {
      if (ex.components[i].name === 'distance' && ex.components[i].distanceM != null) {
        return { value: ex.components[i].distanceM, source: 'score' };
      }
    }
    if (!subject || subject.lat == null || subject.lon == null) return null;
    var snapshot = readSnapshot(item);
    var a = attrsOf(snapshot);
    var lat = num(firstDefined(snapshot.lat, snapshot.latitude, a.lat, a.latitude));
    var lon = num(firstDefined(snapshot.lon, snapshot.lng, snapshot.longitude, a.lon, a.lng, a.longitude));
    if (lat == null || lon == null) return null;
    return { value: haversineM(subject.lat, subject.lon, lat, lon), source: 'coords' };
  }

  /* ------------------------------------------------------------------ */
  /* Method request / readiness / calculation staleness                 */
  /* ------------------------------------------------------------------ */

  function methodParametersOf(project) {
    var params = project && project.method_parameters;
    if (params && typeof params === 'object' && !Array.isArray(params) && Object.keys(params).length) return params;
    return null;
  }

  /* Body for POST /readiness and the method part of /finish. Uses the
     method saved on the project (if the API returns it); otherwise the
     server resolves the default method itself. For combined the saved
     method_parameters (including applied.comp) are passed through. */
  function methodRequestFromProject(project) {
    var out = {};
    if (!project) return out;
    if (project.selected_method_code) out.method_code = project.selected_method_code;
    if (project.selected_method_version) out.method_version = Number(project.selected_method_version) || project.selected_method_version;
    var params = methodParametersOf(project);
    if (params) out.parameters = params;
    return out;
  }

  function readinessComparables(readiness) {
    var c = readiness && readiness.counts && readiness.counts.comparables;
    if (!c || typeof c !== 'object') return null;
    return {
      total: num(c.total) || 0,
      proposed: num(c.proposed) || 0,
      selected: num(c.selected) || 0,
      approved: num(c.approved) || 0,
      rejected: num(c.rejected) || 0,
      notUsed: num(c.not_used) || 0,
      excluded: num(c.excluded) || 0,
      /* The core API returns "required" as an int (1/0); accept a boolean too. */
      required: c.required === true || Number(c.required) > 0,
      min: num(c.min) || 0
    };
  }

  function latestCalculation(items) {
    var list = Array.isArray(items) ? items.slice() : [];
    if (!list.length) return null;
    list.sort(function (a, b) {
      var ta = a && a.created_at ? Date.parse(a.created_at) : 0;
      var tb = b && b.created_at ? Date.parse(b.created_at) : 0;
      if (tb !== ta) return tb - ta;
      return (Number(b && b.revision) || 0) - (Number(a && a.revision) || 0);
    });
    return list[0];
  }

  function calculationStaleness(items, project) {
    var latest = latestCalculation(items);
    if (!latest) return { latest: null, stale: false, known: false };
    var projectRevision = Number(project && project.revision);
    var calcProjectRevision = latest.project_revision != null ? Number(latest.project_revision) : null;
    var calcRevision = latest.revision != null ? Number(latest.revision) : null;
    var stale = latest.is_stale === true ||
      (calcProjectRevision != null && isFinite(projectRevision) && calcProjectRevision !== projectRevision) ||
      (calcProjectRevision == null && calcRevision != null && isFinite(projectRevision) && calcRevision !== projectRevision);
    return { latest: latest, stale: !!stale, known: true };
  }

  /* ------------------------------------------------------------------ */
  /* Bulk transitions (mirror services/core valuation_selection.go)     */
  /* ------------------------------------------------------------------ */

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

  var BULK_ACTIONS = [
    {
      action: 'approve', label: 'Утвердить', confirm: true, danger: false,
      description: 'Снимок утверждённых аналогов фиксируется. Они участвуют в расчёте.',
      confirmLabel: 'Утвердить выбранные'
    },
    {
      action: 'reject', label: 'Отклонить', confirm: true, danger: true,
      description: 'Отклонённые аналоги не участвуют в расчёте и остаются в истории.',
      confirmLabel: 'Отклонить выбранные'
    },
    {
      action: 'select', label: 'Выбрать', confirm: false, danger: false,
      description: 'Аналоги получают статус «выбран пользователем» — предварительный отбор до утверждения.',
      confirmLabel: 'Выбрать выбранные'
    },
    {
      action: 'unapprove', label: 'Снять утверждение', confirm: true, danger: false,
      description: 'Утверждённые аналоги вернутся в статус «выбран пользователем» и перестанут участвовать в расчёте, пока не будут утверждены снова.',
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
      confirmLabel: 'Восстановить выбранные'
    }
  ];

  function bulkActionMeta(action) {
    for (var i = 0; i < BULK_ACTIONS.length; i += 1) {
      if (BULK_ACTIONS[i].action === action) return BULK_ACTIONS[i];
    }
    return { action: action, label: action, confirm: true, danger: true, description: '', confirmLabel: 'Подтвердить' };
  }

  /* ------------------------------------------------------------------ */
  /* Formatting helpers                                                 */
  /* ------------------------------------------------------------------ */

  function signedNumber(value, digits) {
    var n = num(value);
    if (n == null) return '—';
    var formatted = U.fmtNumber(Math.abs(n), digits == null ? 1 : digits);
    if (n > 0) return '+' + formatted;
    if (n < 0) return '−' + formatted;
    return '0';
  }

  function fmtSignedPct(value, digits) {
    var n = num(value);
    if (n == null) return '—';
    var formatted = U.fmtNumber(Math.abs(n), digits == null ? 1 : digits);
    if (n > 0) return '+' + formatted + '%';
    if (n < 0) return '−' + formatted + '%';
    return '0%';
  }

  function roomsText(value) {
    if (value === 0) return 'Студия';
    return String(value) + ' комн.';
  }

  function fmtYearDiff(delta) {
    var abs = Math.abs(delta);
    var word = U.plural(abs, 'год', 'года', 'лет');
    return (delta > 0 ? 'новее на ' : 'старше на ') + abs + ' ' + word;
  }

  function fmtFloorDiff(delta) {
    var abs = Math.abs(delta);
    var word = U.plural(abs, 'этаж', 'этажа', 'этажей');
    return (delta > 0 ? 'выше на ' : 'ниже на ') + abs + ' ' + word;
  }

  function fmtFloorsTotalDiff(delta) {
    var abs = Math.abs(delta);
    var word = U.plural(abs, 'этаж', 'этажа', 'этажей');
    return (delta > 0 ? 'больше на ' : 'меньше на ') + abs + ' ' + word;
  }

  function fmtRoomsDiff(delta) {
    var abs = Math.abs(delta);
    var word = U.plural(abs, 'комнату', 'комнаты', 'комнат');
    return 'не совпадает: на ' + abs + ' ' + word + (delta > 0 ? ' больше' : ' меньше');
  }

  function currencyOrEmpty(currency) {
    return text(currency);
  }

  function moneyText(value, currency) {
    return U.fmtMoney(value, currencyOrEmpty(currency));
  }

  function signedAbsRel(delta, rel, unit, digits, currency) {
    var sign = delta > 0 ? '+' : delta < 0 ? '−' : '';
    var abs = Math.abs(delta);
    var absText = currency
      ? sign + U.fmtMoney(abs, currency)
      : sign + U.fmtNumber(abs, digits == null ? 2 : digits) + (unit ? ' ' + unit : '');
    var relText = rel == null ? '' : ' (' + sign + U.fmtNumber(Math.abs(rel), 1) + '%)';
    return absText + relText;
  }

  function nearlyEqual(a, b) {
    if (a == null || b == null) return false;
    var diff = Math.abs(a - b);
    return diff <= 1e-9 * Math.max(1, Math.abs(a), Math.abs(b));
  }

  function missingCell(note) {
    return { main: 'нет данных', state: 'missing', missing: true, note: note || '' };
  }

  /* A missing comparable value carries no extra note: the subject cell (or
     the row hint / notes under the table) already explains why the comparison
     is unavailable. This keeps 5+ comparable columns readable. */
  function noData(note) {
    var cell = { main: 'нет данных', state: 'missing', missing: true };
    if (note) cell.note = note;
    return cell;
  }

  /* ------------------------------------------------------------------ */
  /* Comparison rows (subject column + one cell per comparable)         */
  /* ------------------------------------------------------------------ */

  /*
     Each row: { key, label, hint, subject: cell, cells: [cell] }
     cell: { main, diff, state: 'match'|'diff'|'missing'|'na'|'calc'|'plain',
             missing, calc, note, badge: { label, tone } }
     Differences are computed against the subject only when both sides have
     a value; otherwise the cell is marked 'na' (no baseline) or 'missing'
     and says «нет данных» — never 0.
  */
  function buildComparisonRows(subject, items) {
    var subj = subject || {};
    var comps = items || [];
    var rows = [];

    function push(row) { rows.push(row); }

    /* --- Площадь ---------------------------------------------------- */
    (function () {
      var sv = subj.areaM2;
      push({
        key: 'area',
        label: 'Площадь, м²',
        subject: sv == null ? missingCell('площадь объекта оценки не указана') : { main: U.fmtNumber(sv, 2) + ' м²', state: 'plain' },
        cells: comps.map(function (item) {
          var v = readArea(readSnapshot(item));
          if (v == null) return noData();
          var main = U.fmtNumber(v, 2) + ' м²';
          if (sv == null) return { main: main, state: 'na' };
          if (nearlyEqual(v, sv)) return { main: main, diff: 'совпадает', state: 'match' };
          var d = v - sv;
          return { main: main, diff: signedAbsRel(d, (d / sv) * 100, 'м²', 2), state: 'diff' };
        })
      });
    })();

    /* --- Комнаты ---------------------------------------------------- */
    (function () {
      var sv = subj.rooms;
      push({
        key: 'rooms',
        label: 'Комнаты',
        subject: sv == null ? missingCell('комнатность объекта оценки не указана') : { main: roomsText(sv), state: 'plain' },
        cells: comps.map(function (item) {
          var v = readRooms(readSnapshot(item));
          if (v == null) return noData();
          var main = roomsText(v);
          if (sv == null) return { main: main, state: 'na' };
          if (v === sv) return { main: main, diff: 'совпадает', state: 'match' };
          return { main: main, diff: fmtRoomsDiff(v - sv), state: 'diff' };
        })
      });
    })();

    /* --- Этаж ------------------------------------------------------- */
    (function () {
      var sv = subj.floor;
      push({
        key: 'floor',
        label: 'Этаж',
        subject: sv == null ? missingCell('этаж объекта оценки не указан') : { main: String(sv) + ' эт.', state: 'plain' },
        cells: comps.map(function (item) {
          var s = readSnapshot(item);
          var v = readFloor(s);
          if (v == null) return noData();
          var total = readFloorsTotal(s);
          var main = String(v) + ' эт.' + (total != null ? ' из ' + total : '');
          if (sv == null) return { main: main, state: 'na' };
          if (v === sv) return { main: main, diff: 'совпадает', state: 'match' };
          return { main: main, diff: fmtFloorDiff(v - sv), state: 'diff' };
        })
      });
    })();

    /* --- Этажность -------------------------------------------------- */
    (function () {
      var sv = subj.floorsTotal;
      push({
        key: 'floors_total',
        label: 'Этажность',
        subject: sv == null ? missingCell('этажность объекта оценки не указана') : { main: String(sv) + ' эт.', state: 'plain' },
        cells: comps.map(function (item) {
          var v = readFloorsTotal(readSnapshot(item));
          if (v == null) return noData();
          var main = String(v) + ' эт.';
          if (sv == null) return { main: main, state: 'na' };
          if (v === sv) return { main: main, diff: 'совпадает', state: 'match' };
          return { main: main, diff: fmtFloorsTotalDiff(v - sv), state: 'diff' };
        })
      });
    })();

    /* --- Тип объекта ------------------------------------------------ */
    (function () {
      var svRaw = text(subj.kind);
      var svNorm = normalizeKind(svRaw);
      push({
        key: 'property_type',
        label: 'Тип объекта',
        subject: svRaw ? { main: subj.kindLabel || kindLabel(svRaw), state: 'plain' } : missingCell('тип объекта оценки не указан'),
        cells: comps.map(function (item) {
          var v = readPropertyType(readSnapshot(item));
          if (!v) return noData();
          var main = kindLabel(v);
          if (!svRaw) return { main: main, state: 'na' };
          if (normalizeKind(v) === svNorm) return { main: main, diff: 'совпадает', state: 'match' };
          return { main: main, diff: 'отличается', state: 'diff' };
        })
      });
    })();

    /* --- Стены ------------------------------------------------------ */
    (function () {
      var sv = text(subj.walls);
      push({
        key: 'walls',
        label: 'Стены / материал',
        subject: sv ? { main: sv, state: 'plain' } : missingCell('материал стен объекта оценки не указан'),
        cells: comps.map(function (item) {
          var v = readWalls(readSnapshot(item));
          if (!v) return noData();
          if (!sv) return { main: v, state: 'na' };
          if (v.toLowerCase() === sv.toLowerCase()) return { main: v, diff: 'совпадает', state: 'match' };
          return { main: v, diff: 'отличается', state: 'diff' };
        })
      });
    })();

    /* --- Год постройки ---------------------------------------------- */
    (function () {
      var sv = subj.yearBuilt;
      push({
        key: 'year_built',
        label: 'Год постройки',
        subject: sv == null ? missingCell('год постройки объекта оценки не указан') : { main: String(sv) + ' г.', state: 'plain' },
        cells: comps.map(function (item) {
          var v = readYearBuilt(readSnapshot(item));
          if (v == null) return noData();
          var main = String(v) + ' г.';
          if (sv == null) return { main: main, state: 'na' };
          if (v === sv) return { main: main, diff: 'совпадает', state: 'match' };
          return { main: main, diff: fmtYearDiff(v - sv), state: 'diff' };
        })
      });
    })();

    /* --- Состояние -------------------------------------------------- */
    (function () {
      var sv = text(subj.condition);
      push({
        key: 'condition',
        label: 'Состояние',
        subject: sv ? { main: sv, state: 'plain' } : missingCell('состояние объекта оценки не указано'),
        cells: comps.map(function (item) {
          var v = readCondition(readSnapshot(item));
          if (!v) return noData();
          if (!sv) return { main: v, state: 'na' };
          if (v.toLowerCase() === sv.toLowerCase()) return { main: v, diff: 'совпадает', state: 'match' };
          return { main: v, diff: 'отличается', state: 'diff' };
        })
      });
    })();

    /* --- Цена ------------------------------------------------------- */
    (function () {
      var sv = subj.price;
      var subjCurrency = text(subj.currency);
      push({
        key: 'price',
        label: 'Цена, ₽',
        subject: sv == null
          ? missingCell('цена объекта оценки не задана в карточке объекта')
          : { main: moneyText(sv, subjCurrency), state: 'plain' },
        cells: comps.map(function (item) {
          var snapshot = readSnapshot(item);
          var v = readPrice(snapshot);
          if (v == null) return noData();
          var currency = text(snapshot.currency) || subjCurrency;
          var main = moneyText(v, currency);
          if (sv == null) return { main: main, state: 'na' };
          if (nearlyEqual(v, sv)) return { main: main, diff: 'совпадает', state: 'match' };
          var d = v - sv;
          var absText = (d > 0 ? '+' : '−') + moneyText(Math.abs(d), currency);
          return { main: main, diff: absText + ' (' + (d > 0 ? '+' : '−') + U.fmtNumber(Math.abs((d / sv) * 100), 1) + '%)', state: 'diff' };
        })
      });
    })();

    /* --- Цена за м² -------------------------------------------------- */
    (function () {
      var svInfo = subj.pricePerM2 != null
        ? { value: subj.pricePerM2, computed: !!subj.pricePerM2Computed }
        : null;
      push({
        key: 'price_per_m2',
        label: 'Цена за м², ₽/м²',
        hint: 'Для аналога — из снимка; если сервер не передал, расчётно: цена / площадь.',
        subject: svInfo == null
          ? missingCell('цена объекта оценки не задана в карточке')
          : {
              main: moneyText(svInfo.value, subj.currency) + ' / м²' + (svInfo.computed ? ' ≈' : ''),
              state: svInfo.computed ? 'calc' : 'plain',
              calc: svInfo.computed,
              note: svInfo.computed ? 'расчётно: цена / площадь' : ''
            },
        cells: comps.map(function (item) {
          var snapshot = readSnapshot(item);
          var info = pricePerM2Info(snapshot);
          if (!info) return noData();
          var currency = text(snapshot.currency) || subjCurrencyOf(subj);
          var main = moneyText(info.value, currency) + ' / м²' + (info.computed ? ' ≈' : '');
          var cell = { main: main, state: info.computed ? 'calc' : 'plain', calc: info.computed, note: info.computed ? 'расчётно: цена / площадь' : '' };
          if (info.computed) cell.state = 'calc';
          if (svInfo == null) {
            return cell;
          }
          var d = info.value - svInfo.value;
          if (nearlyEqual(info.value, svInfo.value)) {
            cell.diff = 'совпадает';
            cell.state = cell.calc ? 'calc' : 'match';
            return cell;
          }
          cell.diff = (d > 0 ? '+' : '−') + moneyText(Math.abs(d), currency) + '/м² (' + (d > 0 ? '+' : '−') + U.fmtNumber(Math.abs((d / svInfo.value) * 100), 1) + '%)';
          cell.state = cell.calc ? 'calc' : 'diff';
          return cell;
        })
      });
    })();

    /* --- Расстояние -------------------------------------------------- */
    (function () {
      var hasCoords = subj.lat != null && subj.lon != null;
      push({
        key: 'distance',
        label: 'Расстояние до объекта',
        hint: 'Из оценки близости (distance_m) или по координатам обоих объектов.',
        subject: hasCoords
          ? { main: '—', state: 'na', note: 'точка объекта оценки' }
          : missingCell('у объекта оценки не заданы координаты'),
        cells: comps.map(function (item) {
          var dist = distanceFor(item, subj);
          if (!dist) {
            return noData(hasCoords ? 'у аналога не заданы координаты' : '');
          }
          return {
            main: U.fmtNumber(dist.value, 0) + ' м',
            state: 'plain',
            note: dist.source === 'score' ? 'по оценке близости' : 'по координатам объектов'
          };
        })
      });
    })();

    /* --- Score ------------------------------------------------------- */
    (function () {
      push({
        key: 'score',
        label: 'Сходство (score), 0–100',
        hint: 'Оценка формальной близости характеристик; не является выводом о пригодности аналога.',
        subject: { main: '—', state: 'na', note: 'база сравнения' },
        cells: comps.map(function (item) {
          var pct = scorePercent(item.score);
          if (pct == null) return noData('score не передан сервером');
          return {
            main: fmtScore100(item.score) + ' / 100',
            state: 'plain',
            note: item.score != null ? 'score сервера: ' + String(item.score) : ''
          };
        })
      });
    })();

    /* --- Статус ------------------------------------------------------ */
    (function () {
      push({
        key: 'status',
        label: 'Статус',
        subject: { main: 'Объект оценки', state: 'plain' },
        cells: comps.map(function (item) {
          var meta = statusMeta(item.status);
          return { main: meta.label, state: 'plain', badge: { label: meta.label, tone: meta.tone } };
        })
      });
    })();

    /* --- Поправки ---------------------------------------------------- */
    function adjCell(adj, field) {
      if (!adj.recognized) return missingCell('формат поправок не распознан');
      if (!adj.set[field.key]) return { main: 'не задана', state: 'missing', missing: true };
      return { main: fmtSignedPct(adj[field.key], 1), state: 'plain' };
    }

    ADJUSTMENT_FIELDS.forEach(function (field) {
      push({
        key: 'adj_' + field.key,
        label: field.rowLabel,
        hint: 'Из snapshot.adjustments; отсутствующие поправки методика принимает за 0%.',
        subject: { main: '—', state: 'na', note: 'не применяется к объекту оценки' },
        cells: comps.map(function (item) {
          return adjCell(adjustmentsOf(item), field);
        })
      });
    });

    (function () {
      push({
        key: 'adj_sum',
        label: 'Сумма поправок (torg + loc + rep + flr), %',
        subject: { main: '—', state: 'na', note: 'не применяется к объекту оценки' },
        cells: comps.map(function (item) {
          var adj = adjustmentsOf(item);
          if (!adj.recognized) return missingCell('формат поправок не распознан');
          var missingCount = 4 - (adj.set.torg ? 1 : 0) - (adj.set.loc ? 1 : 0) - (adj.set.rep ? 1 : 0) - (adj.set.flr ? 1 : 0);
          var note;
          if (adj.zeroDefault) note = 'поправки не заданы — приняты за 0%';
          else if (missingCount > 0) note = 'незаданные поправки приняты за 0%';
          else note = 'алгебраическая сумма';
          return { main: fmtSignedPct(adj.sumPct, 1), state: 'plain', note: note };
        })
      });
    })();

    (function () {
      push({
        key: 'adj_price',
        label: 'Скорректированная цена за м², ₽/м²',
        hint: 'Расчётно, до округления: (Цена / Площадь) × (1 + Сумма поправок / 100). Без весов; веса и округление применяет valuation при расчёте.',
        subject: missingCell('не рассчитывается для объекта оценки'),
        cells: comps.map(function (item) {
          var snapshot = readSnapshot(item);
          var info = adjustedPricePerM2(item);
          if (!info) {
            var adj = adjustmentsOf(item);
            if (!adj.recognized) return missingCell('расчёт невозможен: формат поправок не распознан');
            return missingCell('расчёт невозможен: нет цены или площади аналога');
          }
          var currency = text(snapshot.currency) || subjCurrencyOf(subj);
          var adj2 = info.adjustments;
          var note = 'расчётно, до округления';
          if (adj2.zeroDefault) note += '; поправки не заданы (Σ 0%)';
          else if (adj2.count < 4) note += '; незаданные поправки = 0%';
          return {
            main: moneyText(info.value, currency) + ' / м²',
            state: 'calc',
            calc: true,
            note: note
          };
        })
      });
    })();

    return rows;
  }

  function subjCurrencyOf(subj) {
    return subj && subj.currency ? subj.currency : '';
  }

  /* ------------------------------------------------------------------ */
  /* Export                                                             */
  /* ------------------------------------------------------------------ */

  window.CompareUtils = {
    STATUS_LIST: STATUS_LIST,
    STATUS_META: STATUS_META,
    statusMeta: statusMeta,
    statusLabel: statusLabel,

    COMPARE_STORAGE_PREFIX: COMPARE_STORAGE_PREFIX,
    compareStorageKey: compareStorageKey,
    readCompareIds: readCompareIds,
    writeCompareIds: writeCompareIds,
    rememberCompareIds: rememberCompareIds,
    clearCompareIds: clearCompareIds,
    forgetCompareIds: forgetCompareIds,

    text: text,
    num: num,
    readSnapshot: readSnapshot,
    readAddress: readAddress,
    readSource: readSource,
    readSourceUrl: readSourceUrl,
    readObservedAt: readObservedAt,
    readListingId: readListingId,
    readObservationId: readObservationId,
    comparableRefs: comparableRefs,
    primaryRef: primaryRef,

    readArea: readArea,
    readRooms: readRooms,
    readFloor: readFloor,
    readFloorsTotal: readFloorsTotal,
    readYearBuilt: readYearBuilt,
    readWalls: readWalls,
    readCondition: readCondition,
    readPropertyType: readPropertyType,
    readPrice: readPrice,
    readCurrency: readCurrency,
    pricePerM2Info: pricePerM2Info,
    readPricePerM2: readPricePerM2,

    KIND_LABELS: KIND_LABELS,
    kindLabel: kindLabel,
    normalizeKind: normalizeKind,
    subjectOf: subjectOf,

    scorePercent: scorePercent,
    fmtScore100: fmtScore100,
    componentLabel: componentLabel,
    fmtComponentDetail: fmtComponentDetail,
    explanationOf: explanationOf,
    ADJUSTMENT_FIELDS: ADJUSTMENT_FIELDS,
    adjustmentsOf: adjustmentsOf,
    adjustedPricePerM2: adjustedPricePerM2,
    haversineM: haversineM,
    distanceFor: distanceFor,

    methodParametersOf: methodParametersOf,
    methodRequestFromProject: methodRequestFromProject,
    readinessComparables: readinessComparables,
    latestCalculation: latestCalculation,
    calculationStaleness: calculationStaleness,

    BULK_ACTIONS: BULK_ACTIONS,
    bulkActionMeta: bulkActionMeta,
    bulkTargetStatus: bulkTargetStatus,
    bulkEligible: bulkEligible,

    signedNumber: signedNumber,
    fmtSignedPct: fmtSignedPct,
    roomsText: roomsText,
    fmtYearDiff: fmtYearDiff,
    fmtFloorDiff: fmtFloorDiff,
    fmtRoomsDiff: fmtRoomsDiff,
    fmtFloorsTotalDiff: fmtFloorsTotalDiff,
    nearlyEqual: nearlyEqual,
    buildComparisonRows: buildComparisonRows
  };
})();
