/* =====================================================================
   «Поиск аналогов» — подбор объектов-аналогов по локальной базе рынка.

   Three views over one selection: cards, server-paginated table and a
   schematic SVG map (H3 aggregates + markers). Filters are shared, stored
   in the URL hash (reload / back) plus sessionStorage (selection, columns,
   cursor stack), and comparable statuses come from the project itself.

   APIs (all through window.API / core proxy):
     POST /market/search                 — read-only search
     POST /market/search/map             — read-only map aggregates
     GET  /projects/{id}/assets          — valuation object
     GET  /projects/{id}/comparables     — statuses + approved analog coords
     POST /projects/{id}/objects/batch   — short object cards (title, photo)
     POST /projects/{id}/comparables/from-object — add to comparables
     PATCH /projects/{id}/comparables/{id}, POST .../comparables/bulk — approve
   Optional window.ObjectCard.open({projectId, listingId, observationId,
   onChanged, onClosed}) is used when present; otherwise a compact fallback
   card modal is shown.

   Pure helpers live in window.SearchUtils (search-utils.js).
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var AppStore = window.AppStore;
  var SU = window.SearchUtils;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Constants                                                          */
  /* ------------------------------------------------------------------ */

  var MAP_W = 960;
  var MAP_H = 540;
  var MAP_CELL_LIMIT = 600;
  var MAP_PALETTE = ['#dbeafe', '#bfdbfe', '#93c5fd', '#60a5fa', '#3b82f6', '#1d4ed8'];
  var DRAFT_DEBOUNCE_MS = 500;

  var MODES = [
    { value: 'cards', label: 'Карточки', icon: 'layout-grid' },
    { value: 'table', label: 'Таблица', icon: 'table-2' },
    { value: 'map', label: 'Карта', icon: 'map' }
  ];

  var SORT_COLUMN_KEYS = { price: 1, price_per_m2: 1, area_m2: 1, observed_at: 1, distance_m: 1, score: 1 };

  var EMPTY_SEARCH = { status: 'idle', data: null, items: [], error: null, localSort: false, note: '', requestedSort: '', effectiveSort: '' };
  var EMPTY_MAP = { status: 'idle', data: null, error: null, fallback: false, fallbackItems: [], hint: '', fallbackError: null };

  /* ------------------------------------------------------------------ */
  /* Tiny helpers                                                       */
  /* ------------------------------------------------------------------ */

  function cx() {
    return U.cx.apply(null, arguments);
  }

  function fmtCount(value) {
    var num = SU.toNumber(value);
    if (num == null) return '—';
    return U.fmtNumber(Math.round(num), 0);
  }

  function plural(count, one, few, many) {
    return U.plural(count, one, few, many);
  }

  function cloneValues(values) {
    return Object.assign({}, values || {});
  }

  function emptyQuery() {
    return {
      values: {},
      sort: SU.DEFAULT_SORT,
      mode: 'cards',
      limit: 20,
      page: 0,
      cursors: [null],
      advOpen: false,
      mapView: { zoom: 10, bbox: null }
    };
  }

  function pushToast(message, tone) {
    try {
      if (window.Toast && typeof window.Toast.push === 'function') window.Toast.push(message, { tone: tone || 'success' });
    } catch (error) {
      /* toasts are auxiliary */
    }
  }

  function pushErrorToast(error, fallback) {
    try {
      if (window.Toast && typeof window.Toast.error === 'function') window.Toast.error(error, fallback);
      else if (window.Toast && typeof window.Toast.push === 'function') window.Toast.push(API.errorText(error) || fallback || 'Не удалось выполнить действие.', { tone: 'danger' });
    } catch (err) {
      /* toasts are auxiliary */
    }
  }

  function focusFirstInvalid() {
    window.setTimeout(function () {
      var node = document.querySelector('.ws [aria-invalid="true"]');
      if (node && node.focus) node.focus();
    }, 30);
  }

  function focusFilter(field) {
    window.setTimeout(function () {
      var node = document.getElementById('ws-f-' + field);
      if (node && node.focus) node.focus();
    }, 30);
  }

  function validColumns(input) {
    if (!Array.isArray(input)) return SU.DEFAULT_COLUMNS.slice();
    var allowed = {};
    SU.COLUMN_DEFS.forEach(function (c) { allowed[c.key] = true; });
    var seen = {};
    var out = [];
    input.forEach(function (key) {
      if (allowed[key] && !seen[key]) { seen[key] = true; out.push(key); }
    });
    return out.length ? out : SU.DEFAULT_COLUMNS.slice();
  }

  function sanitizeSelected(raw) {
    var out = {};
    if (!raw || typeof raw !== 'object') return out;
    Object.keys(raw).forEach(function (key) {
      var entry = raw[key];
      if (!entry || typeof entry !== 'object') return;
      var id = String(entry.id || entry.observation_id || entry.listing_id || '');
      if (!id) return;
      out[id] = {
        id: id,
        observation_id: entry.observation_id ? String(entry.observation_id) : '',
        listing_id: entry.listing_id ? String(entry.listing_id) : '',
        address: entry.address ? String(entry.address) : '',
        city: entry.city ? String(entry.city) : '',
        district: entry.district ? String(entry.district) : '',
        price: entry.price == null ? null : String(entry.price),
        currency: entry.currency ? String(entry.currency) : '',
        price_per_m2: entry.price_per_m2 == null ? null : String(entry.price_per_m2),
        area_m2: entry.area_m2 == null ? null : String(entry.area_m2),
        rooms: entry.rooms == null ? null : entry.rooms,
        floor: entry.floor == null ? null : entry.floor,
        lat: SU.toNumber(entry.lat),
        lon: SU.toNumber(entry.lon),
        score: entry.score == null ? null : entry.score,
        property_type: entry.property_type ? String(entry.property_type) : '',
        deal_type: entry.deal_type ? String(entry.deal_type) : '',
        source: entry.source ? String(entry.source) : '',
        source_url: entry.source_url ? String(entry.source_url) : '',
        observed_at: entry.observed_at ? String(entry.observed_at) : ''
      };
    });
    return out;
  }

  function isRevisionConflict(error) {
    if (!error) return false;
    if (error.status !== 409 && error.status !== 412) return false;
    if (error.code === 'revision_conflict' || error.code === 'conflict' || error.code === 'precondition_failed') return true;
    var text = [error.detail, error.message, error.title].filter(Boolean).join(' ');
    return /revision|ревизи|expected_revision|устарел/i.test(text);
  }

  function isDuplicateError(error) {
    if (!error || error.status !== 409) return false;
    if (error.code === 'comparable_duplicate' || error.code === 'duplicate') return true;
    var text = [error.detail, error.message, error.title].filter(Boolean).join(' ');
    return /уже добавлен|уже есть|duplicate/i.test(text);
  }

  /* ------------------------------------------------------------------ */
  /* Small presentational components                                    */
  /* ------------------------------------------------------------------ */

  /* Tri-state checkbox (supports indeterminate without a wrapper lib). */
  function TriCheckbox(props) {
    var ref = React.useRef(null);
    var rest = Object.assign({}, props);
    delete rest.indeterminate;
    delete rest.label;
    React.useEffect(function () {
      if (ref.current) ref.current.indeterminate = !!props.indeterminate;
    }, [props.indeterminate, props.checked]);
    return h('input', Object.assign({ ref: ref, type: 'checkbox', checked: !!props.checked, onChange: props.onChange, 'aria-label': props.label }, rest));
  }

  function Miss() {
    return h('span', { className: 'ws-miss', title: 'Нет данных' }, '—');
  }

  function ScoreBar(props) {
    var score = SU.scoreNumber(props.score);
    if (score == null) return h(Miss);
    var pct = Math.round(Math.max(0, Math.min(1, score)) * 100);
    return h('span', { className: 'ws-score' },
      h('span', { className: 'ws-score__num' }, pct + '%'),
      h('span', { className: 'ws-scorebar', 'aria-hidden': 'true' }, h('span', { className: 'ws-scorebar__fill', style: { width: pct + '%' } }))
    );
  }

  function FlagChips(props) {
    var flags = SU.flagsOf(props.hit);
    if (!flags.length) return null;
    return h('span', { className: 'ws-flags' },
      flags.map(function (flag, index) {
        var anomaly = SU.isAnomalyFlag(flag);
        return h('span', {
          key: flag + '-' + index,
          className: cx('ws-flag', anomaly ? 'ws-flag--warn' : 'ws-flag--info'),
          title: 'Флаг качества: ' + flag
        }, anomaly ? h(P.Icon, { name: 'triangle-alert', size: 12 }) : null, SU.flagLabel(flag));
      })
    );
  }

  function CardPhoto(props) {
    var failedState = React.useState(false);
    var failed = failedState[0];
    var setFailed = failedState[1];
    var url = props.url;
    if (!url || failed) {
      return h('div', { className: 'ws-card__ph', 'aria-hidden': 'true' }, h(P.Icon, { name: 'building-2', size: 30 }));
    }
    return h('img', {
      className: 'ws-card__img',
      src: url,
      alt: props.alt || 'Фото объекта',
      loading: 'lazy',
      referrerPolicy: 'no-referrer',
      onError: function () { setFailed(true); }
    });
  }

  /* Card of one search hit. `hit` is already decorated via SU.decorateHit. */
  function ResultCard(props) {
    var hit = props.hit;
    var comp = props.comp;
    var status = comp ? SU.statusMeta(comp.status) : null;
    var warnings = props.warnings || [];
    var flags = SU.flagsOf(hit);
    var anomalies = flags.filter(SU.isAnomalyFlag);
    var top = SU.explanationTop(hit.explanation, 3);
    var title = hit._title || hit._address || 'Объект без названия';
    var place = SU.placeLabel(hit);
    var active = hit.is_active;
    var pending = props.pending;
    var isSelected = !!props.selected;
    var href = hit._sourceUrl;

    var badges = [
      h(P.Badge, { key: 'status', tone: status ? status.tone : 'outline', pill: true, dot: !!status }, status ? status.label : 'Не в аналогах'),
      h(P.Badge, { key: 'active', tone: active === false ? 'neutral' : active === true ? 'success' : 'outline', pill: true, dot: active === true },
        active === true ? 'Активно' : active === false ? 'Неактивно' : 'Актуальность не указана')
    ];
    if (warnings.length) badges.push(h(P.Badge, { key: 'warn', tone: 'warning', pill: true }, 'Требует внимания'));

    return h('article', {
      className: cx('ws-card', isSelected && 'ws-card--selected', warnings.length ? 'ws-card--warn' : ''),
      'data-ws-card': 'true',
      'data-ws-hit': hit._id,
      'aria-label': 'Карточка аналога: ' + title
    },
      h('div', { className: 'ws-card__media' },
        h(CardPhoto, { url: hit._photo, alt: title }),
        h('div', { className: 'ws-card__badges' }, badges),
        hit._photoCount > 1 ? h('span', { className: 'ws-card__photocount' }, hit._photoCount + ' фото') : null
      ),
      h('div', { className: 'ws-card__body' },
        h('div', { className: 'ws-card__selectrow' },
          h('label', { className: 'ws-check ws-check--card' },
            h('input', {
              type: 'checkbox',
              checked: isSelected,
              onChange: function (event) { props.onToggleSelect(event.target.checked); },
              'aria-label': 'Выбрать объект: ' + title,
              'data-ws-select': hit._id
            }),
            h('span', { className: 'ws-check__label' }, isSelected ? 'Выбран' : 'Выбрать')
          ),
          h(ScoreBar, { score: hit.score })
        ),
        h('h3', { className: 'ws-card__title' }, title),
        (hit._address || place)
          ? h('p', { className: 'ws-card__address small muted' },
              h(P.Icon, { name: 'map-pin', size: 13 }),
              h('span', null, [hit._address, place].filter(Boolean).join(' · ') || 'Адрес не указан'))
          : h('p', { className: 'ws-card__address small muted' }, h(Miss)),
        h('div', { className: 'ws-card__pricing' },
          h('div', { className: 'ws-card__price' }, hit._price != null ? SU.fmtMoney(hit._price, hit.currency) : h(Miss)),
          h('div', { className: 'ws-card__ppm2 small muted' },
            'за м²: ',
            hit._pricePerM2 != null ? SU.fmtMoney(hit._pricePerM2, hit.currency) : h(Miss)
          )
        ),
        h('dl', { className: 'ws-card__specs' },
          h('div', null, h('dt', null, 'Площадь'), h('dd', null, hit._area != null ? SU.fmtArea(hit._area) : h(Miss))),
          h('div', null, h('dt', null, 'Комнаты'), h('dd', null, hit.rooms != null ? SU.fmtRooms(hit.rooms) : h(Miss))),
          h('div', null, h('dt', null, 'Этаж'), h('dd', null, hit.floor != null || hit.floors_total != null ? SU.fmtFloor(hit.floor, hit.floors_total) : h(Miss))),
          h('div', null, h('dt', null, 'Тип'), h('dd', null, hit.property_type ? SU.propertyTypeLabel(hit.property_type) : h(Miss)))
        ),
        h('div', { className: 'ws-card__why' },
          h('div', { className: 'ws-card__whyhead' },
            h('span', { className: 'ws-why__title' }, 'Почему в выдаче'),
            top.length
              ? h('span', { className: 'ws-why__list' },
                  top.map(function (item, index) {
                    return h('span', { key: item.name + '-' + index, className: 'ws-why__item', title: item.detail || item.label },
                      h('span', null, item.label),
                      item.pct != null ? h('span', { className: 'ws-why__pct' }, item.pct + '%') : null
                    );
                  })
                )
              : h('span', { className: 'small muted' }, 'Объяснение не передано сервером')
          )
        ),
        (warnings.length || flags.length)
          ? h('div', { className: 'ws-card__notices' },
              warnings.map(function (w) {
                return h('div', { key: w.code, className: 'ws-warn', role: 'note' }, h(P.Icon, { name: 'triangle-alert', size: 14 }), h('span', null, w.text));
              }),
              flags.length ? h('div', { className: 'ws-card__flags' }, h(FlagChips, { hit: hit })) : null
            )
          : null,
        h('div', { className: 'ws-card__meta small muted' },
          h('span', { className: 'ws-card__source' }, h(P.Icon, { name: 'globe-2', size: 13 }), ' ', hit.source ? SU.sourceLabel(hit.source) : 'Источник не указан'),
          h('span', null, '·', ' ', hit.observed_at ? SU.fmtDate(hit.observed_at) : 'дата не указана'),
          hit._distance != null
            ? h('span', { className: 'ws-card__distance', title: 'Расстояние до объекта оценки' }, '·', ' ', h(P.Icon, { name: 'ruler', size: 13 }), ' ', SU.fmtDistance(hit._distance))
            : null
        ),
        h('div', { className: 'ws-card__actions' },
          h(P.Button, {
            variant: 'secondary', size: 'sm',
            iconLeft: h(P.Icon, { name: 'file-text', size: 15 }),
            onClick: props.onOpenCard,
            'data-ws-open-card': hit._id
          }, 'Карточка'),
          !comp
            ? h(P.Button, {
                variant: 'primary', size: 'sm',
                iconLeft: h(P.Icon, { name: 'plus', size: 15 }),
                onClick: props.onAdd,
                loading: pending === 'add',
                disabled: !props.canWrite || !!pending || props.busy,
                title: !props.canWrite ? 'Нет права comparable.write' : 'Добавить объект в аналоги проекта',
                'data-ws-add': hit._id
              }, 'Добавить в аналоги')
            : null,
          comp && comp.status === 'proposed'
            ? h(P.Button, {
                variant: 'secondary', size: 'sm',
                iconLeft: h(P.Icon, { name: 'check', size: 15 }),
                onClick: props.onApprove,
                disabled: !props.canApprove || !!pending || props.busy,
                title: !props.canApprove ? 'Нет права comparable.approve' : 'Утвердить аналог (снимок фиксируется)',
                'data-ws-approve': hit._id
              }, 'Утвердить')
            : null,
          href
            ? h('a', {
                className: 'ock-btn ock-btn--ghost ock-btn--sm ws-card__sourcelink',
                href: href, target: '_blank', rel: 'noopener noreferrer',
                'data-ws-source': hit._id
              }, h(P.Icon, { name: 'external-link', size: 14 }), 'Открыть источник')
            : h('span', { className: 'ws-card__nolink small muted' }, 'Ссылка не указана')
        )
      )
    );
  }

  /* Compact fallback card shown when window.ObjectCard is not registered. */
  function FallbackCardModal(props) {
    var hit = props.hit;
    var top = SU.explanationAll(hit.explanation);
    var flags = SU.flagsOf(hit);
    var title = hit._title || hit._address || 'Объект без названия';
    var href = hit._sourceUrl;
    var specs = [
      ['Адрес', hit._address || '—'],
      ['Город / район', [hit._city, hit._district].filter(Boolean).join(', ') || '—'],
      ['Регион', hit._region || '—'],
      ['Категория', hit.property_type ? SU.propertyTypeLabel(hit.property_type) : '—'],
      ['Сделка', hit.deal_type ? SU.dealTypeLabel(hit.deal_type) : '—'],
      ['Площадь', hit._area != null ? SU.fmtArea(hit._area) : '—'],
      ['Комнаты', hit.rooms != null ? SU.fmtRooms(hit.rooms) : '—'],
      ['Этаж', hit.floor != null || hit.floors_total != null ? SU.fmtFloor(hit.floor, hit.floors_total) : '—'],
      ['Год постройки', hit.year_built != null ? String(hit.year_built) : '—'],
      ['Стены', hit.wall_material || '—'],
      ['Состояние', hit.condition || '—'],
      ['Источник', hit.source ? SU.sourceLabel(hit.source) : '—'],
      ['Наблюдение', hit.observed_at ? SU.fmtDateTime(hit.observed_at) : '—'],
      ['Расстояние', hit._distance != null ? SU.fmtDistance(hit._distance) : '—'],
      ['Качество', hit.quality_score != null ? String(hit.quality_score) : '—'],
      ['Актуальность', hit.is_active === true ? 'Активно' : hit.is_active === false ? 'Неактивно' : 'Не указана']
    ];
    return h(P.Modal, {
      open: true,
      title: 'Карточка объекта',
      subtitle: title,
      size: 'lg',
      onClose: props.onClose,
      footer: [
        h(P.Button, { key: 'close', variant: 'secondary', onClick: props.onClose }, 'Закрыть'),
        href
          ? h('a', { key: 'src', className: 'ock-btn ock-btn--primary', href: href, target: '_blank', rel: 'noopener noreferrer', 'data-ws-fallback-source': 'true' },
              h(P.Icon, { name: 'external-link', size: 15 }), 'Открыть источник')
          : h('span', { key: 'nosrc', className: 'small muted' }, 'Ссылка на источник не указана')
      ]
    },
      h('div', { className: 'ws-fallback', 'data-ws-fallback': 'true' },
        h(P.Banner, { tone: 'info' }, 'Краткая карточка по данным поиска. Полная карточка (фото, история цены, дубли) откроется после подключения модуля карточки объекта.'),
        h('div', { className: 'ws-fallback__price' },
          h('span', { className: 'ws-fallback__priceval' }, hit._price != null ? SU.fmtMoney(hit._price, hit.currency) : 'Цена не указана'),
          hit._pricePerM2 != null ? h('span', { className: 'small muted' }, ' · ' + SU.fmtMoney(hit._pricePerM2, hit.currency) + ' за м²') : null,
          h(ScoreBar, { score: hit.score })
        ),
        flags.length ? h('div', { className: 'ws-fallback__flags' }, h(FlagChips, { hit: hit })) : null,
        h('dl', { className: 'ws-fallback__specs' },
          specs.map(function (pair) {
            return h('div', { key: pair[0] }, h('dt', null, pair[0]), h('dd', null, pair[1]));
          })
        ),
        top.length
          ? h('div', { className: 'ws-fallback__why' },
              h('h3', { className: 'ws-subtitle' }, 'Из чего складывается сходство'),
              h('ul', { className: 'ws-fallback__why-list' },
                top.map(function (item, index) {
                  return h('li', { key: item.name + '-' + index, className: item.available ? '' : 'is-muted' },
                    h('span', { className: 'strong' }, item.label),
                    item.pct != null ? h('span', { className: 'mono' }, ' ' + item.pct + '%') : null,
                    item.available ? null : h('span', { className: 'small muted' }, ' (не учтено: нет данных)'),
                    item.detail ? h('span', { className: 'small muted' }, ' — ' + item.detail) : null
                  );
                })
              )
            )
          : h('p', { className: 'small muted' }, 'Сервер не передал объяснение сходства.')
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Screen                                                             */
  /* ------------------------------------------------------------------ */

  function ProjectSearch(props) {
    var projectId = props.projectId || '';
    var route = props.route || { query: {}, raw: '' };
    var routeRaw = route.raw || '';
    var canApprove = !AppStore || typeof AppStore.can !== 'function' || AppStore.can('comparable.approve');
    var canWrite = !AppStore || typeof AppStore.can !== 'function' || AppStore.can('comparable.write');

    /* ---------------- state ---------------- */
    var bootState = React.useState('loading');
    var boot = bootState[0];
    var setBoot = bootState[1];
    var assetStatePair = React.useState({ status: 'loading', item: null, error: null });
    var assetState = assetStatePair[0];
    var setAssetState = assetStatePair[1];
    var compsStatePair = React.useState({ status: 'loading', items: [], error: null });
    var compsState = compsStatePair[0];
    var setCompsState = compsStatePair[1];
    var qPair = React.useState(emptyQuery);
    var q = qPair[0];
    var setQState = qPair[1];
    var draftPair = React.useState({});
    var draft = draftPair[0];
    var setDraft = draftPair[1];
    var columnsPair = React.useState(function () { return SU.DEFAULT_COLUMNS.slice(); });
    var columns = columnsPair[0];
    var setColumns = columnsPair[1];
    var selectedPair = React.useState({});
    var selected = selectedPair[0];
    var setSelected = selectedPair[1];
    var savedSetsPair = React.useState(function () { return SU.readSavedSets(projectId); });
    var savedSets = savedSetsPair[0];
    var setSavedSets = savedSetsPair[1];
    var savedNamePair = React.useState('');
    var savedName = savedNamePair[0];
    var setSavedName = savedNamePair[1];
    var savedMsgPair = React.useState('');
    var savedMsg = savedMsgPair[0];
    var setSavedMsg = savedMsgPair[1];
    var searchPair = React.useState(EMPTY_SEARCH);
    var search = searchPair[0];
    var setSearch = searchPair[1];
    var mapPair = React.useState(EMPTY_MAP);
    var map = mapPair[0];
    var setMap = mapPair[1];
    var enrichPair = React.useState({});
    var enrich = enrichPair[0];
    var setEnrich = enrichPair[1];
    var pendingPair = React.useState({});
    var pending = pendingPair[0];
    var setPending = pendingPair[1];
    var bulkPair = React.useState({ busy: null, text: '' });
    var bulk = bulkPair[0];
    var setBulk = bulkPair[1];
    var noticePair = React.useState(null);
    var notice = noticePair[0];
    var setNotice = noticePair[1];
    var actionErrorPair = React.useState(null);
    var actionError = actionErrorPair[0];
    var setActionError = actionErrorPair[1];
    var approvePair = React.useState(null);
    var approveState = approvePair[0];
    var setApproveState = approvePair[1];
    var fallbackPair = React.useState(null);
    var fallbackCard = fallbackPair[0];
    var setFallbackCard = fallbackPair[1];
    var mapSelectionPair = React.useState(null);
    var mapSelection = mapSelectionPair[0];
    var setMapSelection = mapSelectionPair[1];
    var mapDragPair = React.useState(null);
    var mapDrag = mapDragPair[0];
    var setMapDrag = mapDragPair[1];

    /* ---------------- refs ---------------- */
    var mountedRef = React.useRef(true);
    var projectIdRef = React.useRef(projectId);
    projectIdRef.current = projectId;
    var qRef = React.useRef(q);
    qRef.current = q;
    var draftRef = React.useRef(draft);
    draftRef.current = draft;
    var columnsRef = React.useRef(columns);
    columnsRef.current = columns;
    var selectedRef = React.useRef(selected);
    selectedRef.current = selected;
    var bootRef = React.useRef(boot);
    bootRef.current = boot;
    var assetRef = React.useRef(assetState.item);
    var compsRef = React.useRef(compsState.items);
    var enrichRef = React.useRef(enrich);
    enrichRef.current = enrich;
    var searchAbortRef = React.useRef(null);
    var mapAbortRef = React.useRef(null);
    var batchAbortRef = React.useRef(null);
    var compsAbortRef = React.useRef(null);
    var assetAbortRef = React.useRef(null);
    var searchSeqRef = React.useRef(0);
    var mapSeqRef = React.useRef(0);
    var capsRef = React.useRef({ count: true, sort: true });
    var batchStateRef = React.useRef('idle'); /* idle | ok | unavailable */
    var batchQueueRef = React.useRef([]);
    var batchRequestedRef = React.useRef({});
    var batchRunningRef = React.useRef(false);
    var mapDragRef = React.useRef(null);
    var lastWrittenRef = React.useRef(typeof window !== 'undefined' && window.location ? window.location.hash || '' : '');
    var saveTimerRef = React.useRef(null);
    var autoTimerRef = React.useRef(null);

    /* ---------------- derived values ---------------- */
    var assetInfo = SU.assetInfo(assetState.item);
    var assetHasCoords = !!(assetInfo && assetInfo.hasCoords);
    var centerLat = assetHasCoords ? assetInfo.lat : null;
    var centerLon = assetHasCoords ? assetInfo.lon : null;
    var compIndex = SU.indexComparables(compsState.items);
    var warnCtx = {
      centerLat: centerLat,
      centerLon: centerLon,
      propertyType: q.values.property_type || (assetInfo && assetInfo.propertyType) || ''
    };
    var rawItems = search.items || [];
    var sortedRaw = search.localSort ? SU.localSort(rawItems, q.sort) : rawItems;
    var displayItems = sortedRaw.map(function (hit) { return SU.decorateHit(hit, enrich, warnCtx); });
    var selectedIds = Object.keys(selected);
    var selectedEntries = selectedIds.map(function (id) { return selected[id]; });
    var selectedCount = selectedIds.length;
    var pageAllSelected = displayItems.length > 0 && displayItems.every(function (hit) { return !!selected[hit._id]; });
    var pageSomeSelected = displayItems.some(function (hit) { return !!selected[hit._id]; });
    var errors = SU.validateValues(draft, { assetCoords: assetHasCoords });
    var errorsCount = Object.keys(errors).length;
    var activeFiltersCount = SU.formatFilterCount(q.values);
    var subject = SU.buildSubject(q.values, assetState.item);
    var subjectActive = SU.hasSubjectInfo(subject);
    var bboxActive = SU.filterBBox(q.values);
    var hiddenDraft = SU.hiddenFieldsFor(draft);
    /* distance_asc needs subject.lat/lon or filters.lat/lon (market contract) */
    var hasSubjectCoords = assetHasCoords || (SU.isNonEmpty(q.values.lat) && SU.isNonEmpty(q.values.lon));

    function comparableForEntry(entry) {
      if (!entry) return null;
      if (entry.observation_id && compIndex.byObs[String(entry.observation_id)]) return compIndex.byObs[String(entry.observation_id)];
      if (entry.listing_id && compIndex.byListing[String(entry.listing_id)]) return compIndex.byListing[String(entry.listing_id)];
      return null;
    }

    var addTargets = selectedEntries.filter(function (entry) { return !comparableForEntry(entry); });
    var approveTargets = selectedEntries.filter(function (entry) {
      var c = comparableForEntry(entry);
      return !!(c && c.status === 'proposed');
    });

    /* search totals */
    var data = search.data || {};
    var totalExact = typeof data.total === 'number' && isFinite(data.total) ? data.total : null;
    var totalLB = !!data.total_is_lower_bound;
    var candidatesCount = typeof data.candidates === 'number' && isFinite(data.candidates) ? data.candidates : null;
    var totalDisplay = totalExact != null ? totalExact : (candidatesCount != null ? candidatesCount : displayItems.length);
    var totalKind = totalExact != null ? (totalLB ? 'lower_bound' : 'exact') : (candidatesCount != null ? 'candidates' : 'page');
    var countText = '';
    if (search.status === 'ready') {
      if (totalExact != null) {
        countText = (totalLB ? 'Найдено не менее ' : 'Найдено ') + fmtCount(totalExact) + ' ' + plural(totalExact, 'аналог', 'аналога', 'аналогов');
      } else if (candidatesCount != null) {
        countText = 'Кандидатов: ' + fmtCount(candidatesCount);
      } else {
        countText = 'Показано: ' + displayItems.length;
      }
      if (displayItems.length) countText += ' · показано ' + displayItems.length + ' на странице';
    }
    var hasNext = !!(data && data.next_cursor);
    var shownFrom = displayItems.length ? q.page * q.limit + 1 : 0;
    var shownTo = q.page * q.limit + displayItems.length;
    var rangeText = 'Показано ' + shownFrom + '–' + shownTo;
    if (totalExact != null) rangeText += ' из ' + (totalLB ? 'не менее ' : '') + fmtCount(totalExact);
    else if (candidatesCount != null) rangeText += ' · кандидатов ' + fmtCount(candidatesCount);

    /* map derived */
    var mapData = map.data;
    var mapCells = mapData && Array.isArray(mapData.cells) ? mapData.cells : [];
    var mapFallbackItems = map.fallback ? (map.fallbackItems || []) : [];
    var mapFallbackPoints = mapFallbackItems.map(function (item) { return SU.decorateHit(item, enrich, warnCtx); })
      .filter(function (item) { return item._lat != null && item._lon != null; });
    var mapBounds = SU.normalizeBBox(q.mapView.bbox) || (mapData && SU.normalizeBBox(mapData.bounds)) || null;
    if (!mapBounds && mapFallbackPoints.length) {
      var fitFallback = SU.fitPointsBBox(mapFallbackPoints.map(function (p) { return { lat: p._lat, lon: p._lon }; }));
      if (fitFallback) mapBounds = SU.padBBox(fitFallback, 0.15);
    }
    if (!mapBounds && mapCells.length) {
      /* defensive fallback: server may omit bounds — fit to cell centres */
      var fitCells = SU.fitPointsBBox(mapCells.map(function (c) { return { lat: SU.toNumber(c.lat), lon: SU.toNumber(c.lon) }; }));
      if (fitCells) mapBounds = SU.padBBox(fitCells, 0.12);
    }
    var mapProj = mapBounds ? SU.projectionFor(mapBounds, MAP_W, MAP_H, 0.06) : null;
    var searchIndex = SU.indexComparables([]);
    displayItems.forEach(function (hit) {
      if (hit.observation_id) searchIndex.byObs[String(hit.observation_id)] = hit;
      if (hit.listing_id) searchIndex.byListing[String(hit.listing_id)] = hit;
    });
    var approvedAll = compsState.items.filter(function (c) { return c && c.status === 'approved'; });
    var approvedMarkers = [];
    var approvedWithoutCoords = 0;
    approvedAll.forEach(function (comp) {
      var snap = SU.compSnapshot(comp);
      var lat = SU.toNumber(snap.lat);
      var lon = SU.toNumber(snap.lon);
      if (lat == null || lon == null) {
        var e = enrich[String(snap.listing_id || '')];
        if (e) { lat = SU.toNumber(e.lat); lon = SU.toNumber(e.lon); }
      }
      if ((lat == null || lon == null) && (comp.observation_id || snap.listing_id)) {
        var fromSearch = (comp.observation_id && searchIndex.byObs[String(comp.observation_id)]) ||
          (snap.listing_id && searchIndex.byListing[String(snap.listing_id)]);
        if (fromSearch) { lat = fromSearch._lat; lon = fromSearch._lon; }
      }
      if (lat != null && lon != null) approvedMarkers.push({ lat: lat, lon: lon, comp: comp, label: String(snap.address || 'Утверждённый аналог') });
      else approvedWithoutCoords += 1;
    });
    var selectedMarkers = [];
    selectedEntries.forEach(function (entry) {
      var lat = SU.toNumber(entry.lat);
      var lon = SU.toNumber(entry.lon);
      if (lat != null && lon != null) selectedMarkers.push({ lat: lat, lon: lon, entry: entry });
    });
    var mapZoom = SU.clampZoom(q.mapView.zoom);
    var mapHasGeo = SU.hasGeoScope(q.values) || !!q.mapView.bbox;

    /* ---------------- controllers / loaders ---------------- */

    function abortAll() {
      [searchAbortRef, mapAbortRef, batchAbortRef, compsAbortRef, assetAbortRef].forEach(function (ref) {
        if (ref.current) {
          try { ref.current.abort(); } catch (error) { /* ignore */ }
          ref.current = null;
        }
      });
    }

    /* Read-only POST helper with short retries for transient 502/503/504/429
       (deploy/restart/throttling). 500 and 4xx are returned immediately. */
    function postReadOnlyRetry(path, body, signal) {
      var attempt = 0;
      function run() {
        return API.post(path, body, { signal: signal, timeoutMs: 30000 }).catch(function (error) {
          if (API.isAbort(error) || !error) throw error;
          var transient = error.status === 502 || error.status === 503 || error.status === 504 || error.status === 429;
          if (transient && attempt < 2) {
            attempt += 1;
            return new Promise(function (resolve) { window.setTimeout(resolve, 450 * attempt); }).then(run);
          }
          throw error;
        });
      }
      return run();
    }

    function mergeEnrichment(items) {
      var list = Array.isArray(items) ? items : [];
      if (!list.length) return;
      var next = Object.assign({}, enrichRef.current);
      var changed = false;
      list.forEach(function (item) {
        if (!item || !item.listing_id) return;
        next[String(item.listing_id)] = item;
        changed = true;
      });
      if (changed) {
        enrichRef.current = next;
        setEnrich(next);
      }
    }

    /*
       Batch enrichment is best-effort and queue-based: a search page and the
       approved comparables may ask for different listing ids at nearly the
       same time, so requests must not abort each other. Every id is asked at
       most once per screen session and at most 50 ids go into one request.
    */
    function loadEnrichmentIds(ids) {
      if (!ids || !ids.length) return Promise.resolve();
      if (batchStateRef.current === 'unavailable') return Promise.resolve();
      var queue = batchQueueRef.current;
      ids.forEach(function (id) {
        var text = id == null ? '' : String(id);
        if (!text || batchRequestedRef.current[text]) return;
        batchRequestedRef.current[text] = true;
        queue.push(text);
      });
      drainBatchQueue();
      return Promise.resolve();
    }

    function drainBatchQueue() {
      if (batchRunningRef.current) return;
      if (batchStateRef.current === 'unavailable') { batchQueueRef.current.length = 0; return; }
      var queue = batchQueueRef.current;
      if (!queue.length) return;
      var batchIds = queue.splice(0, 50);
      if (!batchIds.length) return;
      batchRunningRef.current = true;
      if (batchAbortRef.current) { try { batchAbortRef.current.abort(); } catch (error) { /* ignore */ } }
      var controller = new AbortController();
      batchAbortRef.current = controller;
      postReadOnlyRetry('/projects/' + projectId + '/objects/batch', { ids: batchIds, limit: batchIds.length }, controller.signal)
        .then(function (result) {
          if (!mountedRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return;
          batchStateRef.current = 'ok';
          mergeEnrichment(result && Array.isArray(result.items) ? result.items : []);
        })
        .catch(function (error) {
          if (API.isAbort(error)) return;
          if (error && (error.status === 404 || error.status === 405 || error.status === 501)) {
            batchStateRef.current = 'unavailable';
            batchQueueRef.current.length = 0;
          }
          /* 4xx/5xx enrichment is best-effort: cards simply stay without photo/title */
        })
        .then(function () {
          batchRunningRef.current = false;
          if (!mountedRef.current || projectIdRef.current !== projectId) return;
          if (batchStateRef.current !== 'unavailable' && batchQueueRef.current.length) drainBatchQueue();
        });
    }

    function loadEnrichmentForItems(items) {
      return loadEnrichmentIds(SU.listingIdsFor(items || [], 50));
    }

    function loadEnrichmentForApproved(comps) {
      var ids = [];
      (comps || []).forEach(function (comp) {
        if (!comp || comp.status !== 'approved') return;
        var snap = SU.compSnapshot(comp);
        if (snap.listing_id && SU.toNumber(snap.lat) == null) ids.push(String(snap.listing_id));
        else if (snap.listing_id && SU.toNumber(snap.lon) == null) ids.push(String(snap.listing_id));
      });
      return loadEnrichmentIds(ids);
    }

    function loadComps(silent) {
      if (compsAbortRef.current) { try { compsAbortRef.current.abort(); } catch (error) { /* ignore */ } }
      var controller = new AbortController();
      compsAbortRef.current = controller;
      if (!silent) {
        setCompsState(function (prev) { return { status: prev.items.length ? 'refreshing' : 'loading', items: prev.items, error: null }; });
      }
      return API.get('/projects/' + projectId + '/comparables', { signal: controller.signal })
        .then(function (result) {
          if (!mountedRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return null;
          var items = result && Array.isArray(result.items) ? result.items : [];
          compsRef.current = items;
          setCompsState({ status: 'ready', items: items, error: null });
          loadEnrichmentForApproved(items);
          return items;
        })
        .catch(function (error) {
          if (API.isAbort(error)) return null;
          if (!mountedRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return null;
          setCompsState(function (prev) { return { status: 'error', items: prev.items || [], error: error }; });
          return null;
        });
    }

    function loadAsset() {
      if (assetAbortRef.current) { try { assetAbortRef.current.abort(); } catch (error) { /* ignore */ } }
      var controller = new AbortController();
      assetAbortRef.current = controller;
      setAssetState(function (prev) { return { status: prev.item ? 'refreshing' : 'loading', item: prev.item, error: null }; });
      return API.get('/projects/' + projectId + '/assets', { signal: controller.signal })
        .then(function (result) {
          if (!mountedRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return null;
          var items = result && Array.isArray(result.items) ? result.items : [];
          var item = items[0] || null;
          assetRef.current = item;
          setAssetState({ status: 'ready', item: item, error: null });
          return item;
        })
        .catch(function (error) {
          if (API.isAbort(error)) return null;
          if (!mountedRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return null;
          setAssetState({ status: 'error', item: assetRef.current || null, error: error });
          return null;
        });
    }

    function commitQuery(next) {
      qRef.current = next;
      setQState(next);
    }

    function loadSearch(expected, opts) {
      opts = opts || {};
      var target = expected || qRef.current;
      var seq = ++searchSeqRef.current;
      if (searchAbortRef.current) { try { searchAbortRef.current.abort(); } catch (error) { /* ignore */ } }
      var controller = new AbortController();
      searchAbortRef.current = controller;
      setSearch(function (prev) { return Object.assign({}, prev, { status: 'loading', error: null, note: '' }); });
      var cursor = target.cursors && target.cursors[target.page] ? target.cursors[target.page] : null;
      var subjectForSearch = SU.buildSubject(target.values, assetRef.current);
      return SU.fetchSearch(API, {
        values: target.values,
        subject: subjectForSearch,
        sort: target.sort,
        limit: target.limit,
        cursor: cursor,
        signal: controller.signal,
        caps: capsRef.current
      }).then(function (result) {
        if (!mountedRef.current || seq !== searchSeqRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return;
        var payload = result.data || {};
        var items = Array.isArray(payload.items) ? payload.items : [];
        setSearch({
          status: 'ready',
          data: payload,
          items: items,
          error: null,
          localSort: !!result.localSort,
          note: result.localSort
            ? 'Сервер не поддерживает сортировку «' + SU.sortLabel(target.sort) + '» — текущая страница отсортирована локально.'
            : '',
          requestedSort: target.sort,
          effectiveSort: result.effectiveSort || target.sort
        });
        setNotice(null);
        loadEnrichmentForItems(items);
      }).catch(function (error) {
        if (!mountedRef.current || seq !== searchSeqRef.current || controller.signal.aborted || API.isAbort(error)) return;
        setSearch({
          status: 'error', data: null, items: [], error: error, localSort: false, note: '',
          requestedSort: target.sort, effectiveSort: target.sort
        });
      });
    }

    function loadMap(expected) {
      var target = expected || qRef.current;
      var seq = ++mapSeqRef.current;
      if (mapAbortRef.current) { try { mapAbortRef.current.abort(); } catch (error) { /* ignore */ } }
      var controller = new AbortController();
      mapAbortRef.current = controller;
      var filterBox = SU.filterBBox(target.values);
      var viewBox = SU.normalizeBBox(target.mapView && target.mapView.bbox) || filterBox || null;
      var geoScope = SU.hasGeoScope(target.values) || !!viewBox;
      if (!geoScope) {
        setMap({
          status: 'hint', data: null, error: null, fallback: false, fallbackItems: [], fallbackError: null,
          hint: 'Для карты задайте регион, город, район, радиус или область (bbox) в фильтрах — либо выберите географию, и карта построится по ней.'
        });
        return Promise.resolve();
      }
      setMap(function (prev) { return Object.assign({}, prev, { status: 'loading', error: null, fallbackError: null }); });
      var payload = SU.buildMapPayload(target.values, target.mapView ? target.mapView.zoom : 10, viewBox, MAP_CELL_LIMIT);
      return postReadOnlyRetry('/market/search/map', payload, controller.signal).then(function (result) {
        if (!mountedRef.current || seq !== mapSeqRef.current || controller.signal.aborted || projectIdRef.current !== projectId) return;
        var payloadData = result && typeof result === 'object' ? result : {};
        var bounds = SU.normalizeBBox(payloadData.bounds);
        if (bounds) {
          var nextView = { zoom: SU.clampZoom(target.mapView ? target.mapView.zoom : 10), bbox: bounds };
          if (!SU.bboxEquals(qRef.current.mapView && qRef.current.mapView.bbox, bounds)) {
            var nextQ = Object.assign({}, qRef.current, { mapView: nextView });
            commitQuery(nextQ);
          }
        }
        setMap({ status: 'ready', data: payloadData, error: null, fallback: false, fallbackItems: [], hint: '', fallbackError: null });
      }).catch(function (error) {
        if (!mountedRef.current || seq !== mapSeqRef.current || controller.signal.aborted || API.isAbort(error)) return;
        if (error && (error.status === 400 || error.status === 422)) {
          setMap({ status: 'error', data: null, error: error, fallback: false, fallbackItems: [], hint: '', fallbackError: null });
          return;
        }
        fallbackMapSearch(target, error, seq, controller.signal);
      });
    }

    /* If /market/search/map is unavailable (404/5xx/network), draw points
       from the ordinary search: the screen stays usable and honest about it. */
    function fallbackMapSearch(target, mapError, seq, signal) {
      var subjectForSearch = SU.buildSubject(target.values, assetRef.current);
      SU.fetchSearch(API, {
        values: target.values,
        subject: subjectForSearch,
        sort: 'observed_at_desc',
        limit: 200,
        cursor: null,
        signal: signal,
        caps: { count: false, sort: false }
      }).then(function (result) {
        if (!mountedRef.current || seq !== mapSeqRef.current || signal.aborted) return;
        var payload = result.data || {};
        var items = Array.isArray(payload.items) ? payload.items : [];
        var withCoords = items.filter(function (item) {
          return SU.toNumber(item && item.lat) != null && SU.toNumber(item && item.lon) != null;
        });
        if (!qRef.current.mapView.bbox && withCoords.length) {
          var fit = SU.fitPointsBBox(withCoords.map(function (item) { return { lat: SU.toNumber(item.lat), lon: SU.toNumber(item.lon) }; }));
          if (fit) {
            var nextQ = Object.assign({}, qRef.current, { mapView: { zoom: SU.clampZoom(qRef.current.mapView.zoom), bbox: SU.padBBox(fit, 0.15) } });
            commitQuery(nextQ);
          }
        }
        setMap({ status: 'ready', data: null, error: null, fallback: true, fallbackItems: items, hint: '', fallbackError: mapError });
      }).catch(function (fallbackError) {
        if (!mountedRef.current || seq !== mapSeqRef.current || signal.aborted || API.isAbort(fallbackError)) return;
        setMap({ status: 'error', data: null, error: mapError, fallback: false, fallbackItems: [], hint: '', fallbackError: fallbackError });
      });
    }

    function loadFor(next) {
      if (!next) return;
      if (next.mode === 'map') loadMap(next);
      else loadSearch(next);
    }

    /* ---------------- actions ---------------- */

    function setDraftField(key, value) {
      setDraft(function (prev) {
        var next = Object.assign({}, prev);
        if (value === '' || value == null) delete next[key];
        else next[key] = value;
        return next;
      });
    }

    function applyDraftValues(raw, opts) {
      opts = opts || {};
      var valueCtx = { assetCoords: !!(assetRef.current && SU.toNumber(assetRef.current.lat) != null && SU.toNumber(assetRef.current.lon) != null) };
      var errs = SU.validateValues(raw, valueCtx);
      if (Object.keys(errs).length) {
        if (opts.focus) focusFirstInvalid();
        return false;
      }
      var cleaned = SU.pruneValues(SU.normalizeValues(raw));
      if (!SU.hasAnyFilter(cleaned)) {
        setNotice({ tone: 'warning', text: 'Выберите хотя бы один фильтр (например, категорию и регион): пустой запрос по всей базе не выполняется.' });
        return false;
      }
      var prev = qRef.current;
      if (SU.valuesEqual(cleaned, prev.values) && !opts.force) {
        if (!opts.auto) { setDraft(cloneValues(cleaned)); draftRef.current = cloneValues(cleaned); }
        return true;
      }
      var next = Object.assign({}, prev, { values: cleaned, page: 0, cursors: [null] });
      if (SU.geoChanged(prev.values, cleaned)) {
        next.mapView = { zoom: (prev.mapView && prev.mapView.zoom) || 10, bbox: SU.filterBBox(cleaned) };
      }
      setNotice(null);
      setActionError(null);
      if (bootRef.current !== 'ready') {
        /* manual mode (asset has no usable data): the first applied filter
           turns the screen into a normal working search */
        setBoot('ready');
        bootRef.current = 'ready';
      }
      if (opts.auto) {
        var hidden = SU.hiddenFieldsFor(cleaned);
        var hasHidden = Object.keys(raw || {}).some(function (key) { return hidden[key]; });
        if (hasHidden) {
          var prunedDraft = {};
          Object.keys(raw).forEach(function (key) { if (!hidden[key]) prunedDraft[key] = raw[key]; });
          setDraft(prunedDraft);
          draftRef.current = prunedDraft;
        }
      } else {
        setDraft(cloneValues(cleaned));
        draftRef.current = cloneValues(cleaned);
      }
      commitQuery(next);
      loadFor(next);
      return true;
    }

    function handleApply() {
      var ok = applyDraftValues(draftRef.current, { focus: true, force: true });
      if (ok) setActionError(null);
    }

    function resetToDefaults() {
      var defaults = SU.assetDefaults(assetRef.current || {});
      if (!defaults.hasDefaults) {
        setNotice({ tone: 'warning', text: 'У объекта оценки не заполнены параметры — выберите фильтры вручную.' });
        return;
      }
      var next = Object.assign({}, qRef.current, {
        values: defaults.values, sort: SU.DEFAULT_SORT, page: 0, cursors: [null],
        mapView: { zoom: (qRef.current.mapView && qRef.current.mapView.zoom) || 10, bbox: null }
      });
      var copied = cloneValues(defaults.values);
      setDraft(copied); draftRef.current = copied;
      setNotice(null); setActionError(null); setMapSelection(null);
      commitQuery(next);
      loadFor(next);
    }

    function relaxFilters() {
      var v = draftRef.current || {};
      var keep = {};
      if (SU.isNonEmpty(v.property_type)) keep.property_type = v.property_type;
      if (SU.isNonEmpty(v.deal_type)) keep.deal_type = v.deal_type;
      if (SU.isNonEmpty(v.region_code)) keep.region_code = v.region_code;
      if (SU.isNonEmpty(v.city)) keep.city = v.city;
      if (!SU.isNonEmpty(v.region_code) && !SU.isNonEmpty(v.city) && SU.isNonEmpty(v.district)) keep.district = v.district;
      if (SU.isNonEmpty(v.lat) && SU.isNonEmpty(v.lon) && SU.isNonEmpty(v.radius_km)) {
        keep.lat = v.lat; keep.lon = v.lon; keep.radius_km = v.radius_km;
      }
      if (!SU.hasAnyFilter(keep)) {
        var defaults = SU.assetDefaults(assetRef.current || {});
        if (defaults.hasDefaults) keep = cloneValues(defaults.values);
      }
      if (!SU.hasAnyFilter(keep)) {
        setNotice({ tone: 'warning', text: 'Не осталось ни одного фильтра — выберите категорию и регион вручную.' });
        return;
      }
      var cleaned = SU.pruneValues(SU.normalizeValues(keep));
      var next = Object.assign({}, qRef.current, { values: cleaned, page: 0, cursors: [null] });
      if (SU.geoChanged(qRef.current.values, cleaned)) {
        next.mapView = { zoom: (qRef.current.mapView && qRef.current.mapView.zoom) || 10, bbox: SU.filterBBox(cleaned) };
      }
      setDraft(cloneValues(cleaned)); draftRef.current = cloneValues(cleaned);
      setNotice(null); setActionError(null); setMapSelection(null);
      if (bootRef.current !== 'ready') { setBoot('ready'); bootRef.current = 'ready'; }
      commitQuery(next);
      loadFor(next);
    }

    function handleRefresh() {
      capsRef.current = { count: true, sort: true };
      /* allow the batch endpoint to be retried after a deployment/refresh */
      batchStateRef.current = 'idle';
      batchQueueRef.current = [];
      batchRequestedRef.current = {};
      setActionError(null);
      setNotice(null);
      loadComps(true);
      loadAsset();
      var next = qRef.current;
      if (next.mode === 'map') loadMap(next); else loadSearch(next);
    }

    function changeSort(nextSort) {
      var sort = SU.normalizeSort(nextSort);
      if (sort === qRef.current.sort) return;
      if (sort === 'distance_asc' && !hasSubjectCoords) {
        setNotice({ tone: 'info', text: 'Сортировка по расстоянию доступна, когда у объекта оценки заданы координаты.' });
        return;
      }
      var next = Object.assign({}, qRef.current, { sort: sort, page: 0, cursors: [null] });
      commitQuery(next);
      if (next.mode !== 'map') loadSearch(next);
    }

    function changeMode(nextMode) {
      if (nextMode === qRef.current.mode) return;
      var prev = qRef.current;
      var next = Object.assign({}, prev, { mode: nextMode });
      if (nextMode === 'map') {
        var fb = SU.filterBBox(prev.values);
        if (fb) next.mapView = { zoom: (prev.mapView && prev.mapView.zoom) || 10, bbox: fb };
      }
      commitQuery(next);
      if (nextMode === 'map') loadMap(next); else loadSearch(next);
    }

    function changeLimit(nextLimit) {
      var limit = Number(nextLimit) === 50 ? 50 : 20;
      if (limit === qRef.current.limit) return;
      var next = Object.assign({}, qRef.current, { limit: limit, page: 0, cursors: [null] });
      commitQuery(next);
      loadSearch(next);
    }

    function loadPage(nextPage) {
      var prev = qRef.current;
      if (nextPage < 0) return;
      var next = Object.assign({}, prev, { page: nextPage });
      commitQuery(next);
      loadSearch(next);
    }

    function handleNext() {
      var prev = qRef.current;
      var nextCursor = search.data && search.data.next_cursor;
      if (!nextCursor) return;
      var cursors = (prev.cursors || [null]).slice(0, prev.page + 1);
      cursors[prev.page + 1] = nextCursor;
      var next = Object.assign({}, prev, { page: prev.page + 1, cursors: cursors });
      commitQuery(next);
      loadSearch(next);
    }

    function handlePrev() {
      var prev = qRef.current;
      if (prev.page <= 0) return;
      loadPage(prev.page - 1);
    }

    function toggleSelectHit(hit, checked) {
      var id = hit && hit._id;
      if (!id) return;
      setSelected(function (prev) {
        var next = Object.assign({}, prev);
        if (checked) next[id] = SU.selectionEntry(hit);
        else delete next[id];
        return next;
      });
    }

    function clearSelection() {
      setSelected({});
    }

    function togglePageSelection() {
      var pageIds = displayItems.map(function (hit) { return hit._id; }).filter(Boolean);
      if (!pageIds.length) return;
      setSelected(function (prev) {
        var next = Object.assign({}, prev);
        if (pageAllSelected) {
          pageIds.forEach(function (id) { delete next[id]; });
        } else {
          displayItems.forEach(function (hit) { if (hit._id) next[hit._id] = SU.selectionEntry(hit); });
        }
        return next;
      });
    }

    function selectionReasonForAdd() {
      return '';
    }

    /* Build a snapshot for the manual /comparables fallback (when
       /comparables/from-object is not deployed yet). */
    function buildSnapshotFromHit(entry, hit) {
      var src = hit || {};
      var snapshot = {};
      function copy(key, value) {
        if (value == null || value === '') return;
        snapshot[key] = value;
      }
      copy('listing_id', entry.listing_id || src.listing_id);
      copy('observation_id', entry.observation_id || src.observation_id);
      copy('address', src._address || entry.address || src.address);
      copy('price', entry.price != null ? entry.price : src.price);
      copy('currency', entry.currency || src.currency);
      copy('price_per_m2', entry.price_per_m2 != null ? entry.price_per_m2 : src.price_per_m2);
      copy('area_m2', entry.area_m2 != null ? entry.area_m2 : src.area_m2);
      copy('rooms', entry.rooms != null ? entry.rooms : src.rooms);
      copy('floor', entry.floor != null ? entry.floor : src.floor);
      copy('floors_total', src.floors_total);
      copy('year_built', src.year_built);
      copy('wall_material', src.wall_material);
      copy('condition', src.condition);
      copy('property_type', entry.property_type || src.property_type);
      copy('deal_type', entry.deal_type || src.deal_type);
      copy('source', entry.source || src.source);
      copy('source_url', entry.source_url || src.source_url);
      copy('observed_at', entry.observed_at || src.observed_at);
      copy('lat', entry.lat != null ? entry.lat : src._lat != null ? src._lat : src.lat);
      copy('lon', entry.lon != null ? entry.lon : src._lon != null ? src._lon : src.lon);
      if (src.quality_flags) snapshot.quality_flags = src.quality_flags;
      if (src.quality_score != null) snapshot.quality_score = src.quality_score;
      if (src.explanation) snapshot.explanation = src.explanation;
      if (src.score != null) snapshot.score = src.score;
      return snapshot;
    }

    async function addComparableForEntry(entry, hit) {
      var body = {};
      if (entry.listing_id) body.listing_id = entry.listing_id;
      if (entry.observation_id) body.observation_id = entry.observation_id;
      if (!body.listing_id && !body.observation_id) throw new API.ApiError({ code: 'object_required', title: 'Нет идентификатора объекта', message: 'У объекта нет listing_id/observation_id.' }, { status: 422 });
      try {
        var created = await API.post('/projects/' + projectId + '/comparables/from-object', body);
        return { comparable: created, fallback: false };
      } catch (error) {
        if (error && (error.status === 404 || error.status === 405 || error.status === 501)) {
          var manualBody = { snapshot: buildSnapshotFromHit(entry, hit), selection_reason: 'Выбран оценщиком из локальной базы объявлений' };
          if (entry.observation_id) manualBody.observation_id = entry.observation_id;
          var manual = await API.post('/projects/' + projectId + '/comparables', manualBody);
          return { comparable: manual, fallback: true };
        }
        throw error;
      }
    }

    async function addHit(hit) {
      if (!hit || !hit._id || pending[hit._id]) return false;
      if (!canWrite) { pushToast('Недостаточно прав: нужно право comparable.write.', 'danger'); return false; }
      setActionError(null);
      setPending(function (prev) { var n = Object.assign({}, prev); n[hit._id] = 'add'; return n; });
      try {
        var result = await addComparableForEntry(SU.selectionEntry(hit), hit);
        pushToast('Аналог добавлен в проект — статус «предложен». Утвердите его, чтобы зафиксировать снимок.', 'success');
        if (result && result.fallback) setNotice({ tone: 'info', text: 'Endpoint /comparables/from-object недоступен — аналог добавлен через ручной снимок (fallback).' });
        await loadComps(true);
        if (typeof props.onProjectChange === 'function') props.onProjectChange();
        return true;
      } catch (error) {
        if (isDuplicateError(error)) {
          pushToast('Этот объект уже есть в аналогах проекта.', 'info');
          await loadComps(true);
          return false;
        }
        setActionError({ error: error, title: 'Не удалось добавить аналог', retry: function () { addHit(hit); } });
        pushErrorToast(error, 'Не удалось добавить аналог.');
        return false;
      } finally {
        setPending(function (prev) { var n = Object.assign({}, prev); delete n[hit._id]; return n; });
      }
    }

    async function bulkAdd() {
      if (bulk.busy) return;
      if (!canWrite) { pushToast('Недостаточно прав: нужно право comparable.write.', 'danger'); return; }
      var targets = addTargets.slice();
      if (!targets.length) return;
      setActionError(null);
      setBulk({ busy: 'add', text: 'Добавляем 0 из ' + targets.length + '…' });
      var added = 0, duplicates = 0, failed = 0, firstError = null, usedFallback = false;
      for (var i = 0; i < targets.length; i += 1) {
        setBulk({ busy: 'add', text: 'Добавляем ' + (i + 1) + ' из ' + targets.length + '…' });
        var entry = targets[i];
        try {
          var result = await addComparableForEntry(entry, null);
          if (result && result.fallback) usedFallback = true;
          added += 1;
        } catch (error) {
          if (isDuplicateError(error)) duplicates += 1;
          else { failed += 1; if (!firstError) firstError = error; }
        }
      }
      setBulk({ busy: null, text: '' });
      await loadComps(true);
      if (typeof props.onProjectChange === 'function') props.onProjectChange();
      var summary = 'Добавлено в аналоги: ' + added;
      if (duplicates) summary += ' · уже были в проекте: ' + duplicates;
      if (failed) summary += ' · ошибок: ' + failed;
      pushToast(summary + '.', failed ? 'warning' : 'success');
      if (usedFallback) setNotice({ tone: 'info', text: 'Часть аналогов добавлена через fallback-снимок: endpoint /comparables/from-object недоступен.' });
      if (failed && firstError) {
        setActionError({ error: firstError, title: 'Часть аналогов не добавлена', retry: bulkAdd });
      }
    }

    function approveLabelFor(comp) {
      var snap = SU.compSnapshot(comp || {});
      return String(snap.address || snap.title || '').trim() || 'Объект-аналог';
    }

    function openApproveSingle(hit) {
      if (!canApprove) { pushToast('Недостаточно прав: нужно право comparable.approve.', 'danger'); return; }
      var comp = SU.comparableForHit(hit, compIndex);
      if (!comp || comp.status !== 'proposed') return;
      setActionError(null);
      setApproveState({
        targets: [{ compId: comp.id, hitId: hit._id || '', label: approveLabelFor(comp), price: hit._price != null ? SU.fmtMoney(hit._price, hit.currency) : '' }],
        reason: '', busy: false, error: null
      });
    }

    function openApproveBulk() {
      if (!canApprove) { pushToast('Недостаточно прав: нужно право comparable.approve.', 'danger'); return; }
      var targets = [];
      approveTargets.forEach(function (entry) {
        var comp = comparableForEntry(entry);
        if (!comp) return;
        targets.push({
          compId: comp.id,
          hitId: entry.id || '',
          label: approveLabelFor(comp) || entry.address || 'Объект-аналог',
          price: entry.price != null ? SU.fmtMoney(entry.price, entry.currency) : ''
        });
      });
      if (!targets.length) return;
      setActionError(null);
      setApproveState({ targets: targets, reason: '', busy: false, error: null });
    }

    function closeApprove() {
      if (approveState && approveState.busy) return;
      setApproveState(null);
    }

    function currentProjectRevision() {
      return API.get('/projects/' + projectId, { timeoutMs: 15000 })
        .then(function (project) {
          var rev = project && project.revision != null ? Number(project.revision) : NaN;
          return isFinite(rev) ? rev : null;
        })
        .catch(function () {
          var fallbackRev = props.project && props.project.revision != null ? Number(props.project.revision) : NaN;
          return isFinite(fallbackRev) ? fallbackRev : null;
        });
    }

    async function approveCall(targets, reason, expectedRevision) {
      var trimmed = String(reason || '').trim();
      if (targets.length === 1) {
        var payload = { status: 'approved' };
        if (expectedRevision != null) payload.expected_revision = expectedRevision;
        if (trimmed) payload.selection_reason = trimmed;
        return API.patch('/projects/' + projectId + '/comparables/' + targets[0].compId, payload);
      }
      var body = { action: 'approve', ids: targets.map(function (t) { return t.compId; }) };
      if (expectedRevision != null) body.expected_revision = expectedRevision;
      if (trimmed) body.reason = trimmed;
      return API.post('/projects/' + projectId + '/comparables/bulk', body);
    }

    async function confirmApprove() {
      var current = approveState;
      if (!current || current.busy || !current.targets.length) return;
      if (!canApprove) { pushToast('Недостаточно прав: нужно право comparable.approve.', 'danger'); return; }
      setApproveState(function (prev) { return prev ? Object.assign({}, prev, { busy: true, error: null }) : prev; });
      var targets = current.targets;
      var reason = current.reason || '';
      try {
        var rev = await currentProjectRevision();
        var result;
        try {
          result = await approveCall(targets, reason, rev);
        } catch (error) {
          if (!isRevisionConflict(error)) throw error;
          /* Data moved on: re-read revision and retry once. */
          var freshRev = await currentProjectRevision();
          result = await approveCall(targets, reason, freshRev);
        }
        var updatedCount = targets.length;
        if (targets.length > 1 && result && typeof result.updated === 'number') updatedCount = result.updated;
        var skipped = targets.length > 1 && result && typeof result.skipped === 'number' ? result.skipped : 0;
        setApproveState(null);
        pushToast('Аналогов утверждено: ' + updatedCount + (skipped ? ' · пропущено: ' + skipped : '') + '. Снимок зафиксирован.', 'success');
        await loadComps(true);
        if (typeof props.onProjectChange === 'function') props.onProjectChange();
      } catch (error) {
        if (API.isAbort(error)) {
          setApproveState(function (prev) { return prev ? Object.assign({}, prev, { busy: false }) : prev; });
          return;
        }
        setApproveState(function (prev) { return prev ? Object.assign({}, prev, { busy: false, error: error }) : prev; });
      }
    }

    /* ---------------- saved filter sets ---------------- */

    function saveCurrentSet() {
      var name = String(savedName || '').trim();
      if (!name) { setSavedMsg('Введите название набора.'); focusFilter('ws-set-name'); return; }
      if (name.length > 80) { setSavedMsg('Название — не длиннее 80 символов.'); return; }
      if (!SU.hasAnyFilter(qRef.current.values)) { setSavedMsg('Нечего сохранять: нет активных фильтров.'); return; }
      var existing = null;
      savedSets.forEach(function (set) { if (set && set.name === name) existing = set; });
      var item = {
        id: existing ? existing.id : SU.newId('set'),
        name: name,
        createdAt: new Date().toISOString(),
        state: {
          values: cloneValues(qRef.current.values),
          sort: qRef.current.sort,
          mode: qRef.current.mode,
          limit: qRef.current.limit
        }
      };
      var nextSets = savedSets.filter(function (set) { return set && set.name !== name; }).concat([item]);
      if (!SU.writeSavedSets(projectId, nextSets)) {
        setSavedMsg('Не удалось сохранить набор: localStorage недоступен.');
        return;
      }
      setSavedSets(nextSets);
      setSavedName('');
      setSavedMsg('');
      pushToast(existing ? 'Набор «' + name + '» обновлён.' : 'Набор «' + name + '» сохранён.', 'success');
    }

    function deleteSavedSet(id) {
      var nextSets = savedSets.filter(function (set) { return set && set.id !== id; });
      if (!SU.writeSavedSets(projectId, nextSets)) { pushToast('Не удалось удалить набор: localStorage недоступен.', 'danger'); return; }
      setSavedSets(nextSets);
      pushToast('Набор удалён.', 'info');
    }

    function applySavedSet(set) {
      if (!set || !set.state) return;
      var values = SU.pruneValues(SU.normalizeValues(set.state.values || {}));
      var errs = SU.validateValues(values, { assetCoords: assetHasCoords });
      if (Object.keys(errs).length) { setSavedMsg('Сохранённый набор содержит некорректные значения — проверьте фильтры.'); return; }
      if (!SU.hasAnyFilter(values)) { setSavedMsg('Сохранённый набор пуст.'); return; }
      var savedMode = ['cards', 'table', 'map'].indexOf(set.state.mode) !== -1 ? set.state.mode : qRef.current.mode;
      var next = Object.assign({}, qRef.current, {
        values: values,
        sort: SU.normalizeSort(set.state.sort),
        mode: savedMode,
        limit: Number(set.state.limit) === 50 ? 50 : 20,
        page: 0,
        cursors: [null],
        mapView: { zoom: 10, bbox: SU.filterBBox(values) }
      });
      var copied = cloneValues(values);
      setDraft(copied); draftRef.current = copied;
      setSavedMsg(''); setActionError(null); setNotice(null); setMapSelection(null);
      if (bootRef.current !== 'ready') { setBoot('ready'); bootRef.current = 'ready'; }
      commitQuery(next);
      loadFor(next);
      pushToast('Набор «' + set.name + '» применён.', 'success');
    }

    /* ---------------- object card ---------------- */

    function cardChanged() {
      loadComps(true);
      if (typeof props.onProjectChange === 'function') props.onProjectChange();
    }

    function openObjectCard(hit) {
      if (!hit) return;
      var listingId = hit.listing_id ? String(hit.listing_id) : '';
      var observationId = hit.observation_id ? String(hit.observation_id) : '';
      if (window.ObjectCard && typeof window.ObjectCard.open === 'function') {
        try {
          var opened = window.ObjectCard.open({
            projectId: projectId,
            listingId: listingId,
            observationId: observationId,
            onChanged: cardChanged,
            onClosed: cardChanged
          });
          if (opened !== false) return;
        } catch (error) {
          /* fall through to the built-in fallback modal */
        }
      }
      setFallbackCard(hit);
    }

    /* ---------------- CSV ---------------- */

    function downloadCsv() {
      if (!displayItems.length) return;
      try {
        var csv = SU.buildCsv(displayItems, { enrich: enrich, compIndex: compIndex, centerLat: centerLat, centerLon: centerLon });
        var stamp = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 12);
        var fileName = 'ocenka-search-' + String(projectId).slice(0, 8) + '-' + stamp + '.csv';
        U.downloadBlob(new Blob([csv], { type: 'text/csv;charset=utf-8' }), fileName);
        pushToast('CSV сформирован: ' + displayItems.length + ' строк текущей страницы.', 'success');
      } catch (error) {
        pushToast('Не удалось сформировать CSV: ' + (error && error.message ? error.message : 'ошибка'), 'danger');
      }
    }

    /* ---------------- map actions ---------------- */

    function changeZoom(delta) {
      var prev = qRef.current;
      var z = SU.clampZoom((prev.mapView && prev.mapView.zoom ? prev.mapView.zoom : 10) + delta);
      if (z === (prev.mapView && prev.mapView.zoom)) return;
      var viewBox = (prev.mapView && prev.mapView.bbox) || SU.filterBBox(prev.values) || (mapData && SU.normalizeBBox(mapData.bounds)) || null;
      /* Pad the viewport bbox by 2% for the zoom request: the server returns
         cells whose centres fall inside the bbox, and without padding the
         edge cells (and their listings) would drop out on the first zoom
         (211 → 209 in the Irkutsk sample). The response bounds snap the view
         back to the real cell-centre extent. */
      if (viewBox) viewBox = SU.padBBox(viewBox, 0.02);
      var next = Object.assign({}, prev, { mapView: { zoom: z, bbox: viewBox } });
      commitQuery(next);
      loadMap(next);
    }

    function panMap(dx, dy) {
      var prev = qRef.current;
      var viewBox = (prev.mapView && prev.mapView.bbox) || SU.filterBBox(prev.values) || (mapData && SU.normalizeBBox(mapData.bounds)) || null;
      if (!viewBox) return;
      var shifted = SU.shiftBBox(viewBox, dx * 0.3, dy * 0.3);
      if (!shifted) return;
      shifted.min_lat = Math.max(-85, Math.min(85, shifted.min_lat));
      shifted.max_lat = Math.max(-85, Math.min(85, shifted.max_lat));
      if (!(shifted.max_lat > shifted.min_lat)) return;
      var next = Object.assign({}, prev, { mapView: { zoom: prev.mapView.zoom, bbox: shifted } });
      commitQuery(next);
      loadMap(next);
    }

    function applyBBoxFilter(bbox) {
      var box = SU.normalizeBBox(bbox);
      if (!box) return;
      var values = SU.bboxWithValues(draftRef.current, box);
      var errs = SU.validateValues(values, { assetCoords: assetHasCoords });
      if (Object.keys(errs).length) { setNotice({ tone: 'warning', text: 'Не удалось применить область: проверьте остальные фильтры.' }); return; }
      var cleaned = SU.pruneValues(SU.normalizeValues(values));
      var prev = qRef.current;
      var next = Object.assign({}, prev, {
        values: cleaned, page: 0, cursors: [null],
        mapView: { zoom: (prev.mapView && prev.mapView.zoom) || 10, bbox: box }
      });
      var copied = cloneValues(cleaned);
      setDraft(copied); draftRef.current = copied;
      setNotice(null); setActionError(null); setMapSelection(null);
      if (bootRef.current !== 'ready') { setBoot('ready'); bootRef.current = 'ready'; }
      commitQuery(next);
      loadFor(next);
    }

    function resetBBox() {
      var values = SU.bboxWithValues(draftRef.current, null);
      var cleaned = SU.pruneValues(SU.normalizeValues(values));
      var prev = qRef.current;
      var next = Object.assign({}, prev, {
        values: cleaned, page: 0, cursors: [null],
        mapView: { zoom: (prev.mapView && prev.mapView.zoom) || 10, bbox: null }
      });
      var copied = cloneValues(cleaned);
      setDraft(copied); draftRef.current = copied;
      setMapSelection(null); setNotice(null);
      commitQuery(next);
      loadFor(next);
    }

    function searchInArea() {
      var bbox = (mapSelection && mapSelection.bbox) || SU.filterBBox(qRef.current.values) || SU.normalizeBBox(qRef.current.mapView && qRef.current.mapView.bbox);
      if (!bbox) { setNotice({ tone: 'info', text: 'Выделите область на карте (протяните мышью) или задайте bbox в фильтрах.' }); return; }
      var values = SU.bboxWithValues(draftRef.current, bbox);
      var errs = SU.validateValues(values, { assetCoords: assetHasCoords });
      if (Object.keys(errs).length) { setNotice({ tone: 'warning', text: 'Проверьте корректность остальных фильтров перед поиском по области.' }); return; }
      var cleaned = SU.pruneValues(SU.normalizeValues(values));
      var prev = qRef.current;
      var next = Object.assign({}, prev, {
        values: cleaned, mode: 'table', page: 0, cursors: [null],
        mapView: { zoom: (prev.mapView && prev.mapView.zoom) || 10, bbox: bbox }
      });
      var copied = cloneValues(cleaned);
      setDraft(copied); draftRef.current = copied;
      setMapSelection(null); setNotice(null);
      commitQuery(next);
      loadSearch(next);
    }

    function selectCell(cell) {
      if (!cell) return;
      var bbox = SU.cellBBox(cell.lat, cell.lon, mapData ? mapData.resolution : undefined);
      if (!bbox) return;
      var parts = [];
      if (cell.count != null) parts.push(String(cell.count) + ' ' + plural(cell.count, 'объявление', 'объявления', 'объявлений'));
      if (SU.toNumber(cell.median_unit_price) != null) parts.push('медиана ' + SU.fmtMoney(cell.median_unit_price) + '/м²');
      else if (SU.toNumber(cell.median_price) != null) parts.push('медиана ' + SU.fmtMoney(cell.median_price));
      setMapSelection({ bbox: SU.normalizeBBox(bbox), cellKey: cell.key || '', count: cell.count, label: parts.join(' · ') || 'Ячейка H3' });
    }

    function svgPointFromEvent(event) {
      var svg = event.currentTarget;
      var rect = svg && svg.getBoundingClientRect ? svg.getBoundingClientRect() : null;
      if (!rect || !rect.width || !rect.height) return [MAP_W / 2, MAP_H / 2];
      var x = ((event.clientX - rect.left) / rect.width) * MAP_W;
      var y = ((event.clientY - rect.top) / rect.height) * MAP_H;
      return [Math.max(0, Math.min(MAP_W, x)), Math.max(0, Math.min(MAP_H, y))];
    }

    function handleMapDown(event) {
      if (event.button != null && event.button !== 0) return;
      var pt = svgPointFromEvent(event);
      mapDragRef.current = { x0: pt[0], y0: pt[1], x1: pt[0], y1: pt[1], moved: false };
      setMapDrag({ x0: pt[0], y0: pt[1], x1: pt[0], y1: pt[1] });
    }

    function handleMapMove(event) {
      var drag = mapDragRef.current;
      if (!drag) return;
      var pt = svgPointFromEvent(event);
      drag.x1 = pt[0];
      drag.y1 = pt[1];
      if (Math.abs(drag.x1 - drag.x0) > 6 || Math.abs(drag.y1 - drag.y0) > 6) drag.moved = true;
      setMapDrag({ x0: drag.x0, y0: drag.y0, x1: drag.x1, y1: drag.y1 });
    }

    function finishMapDrag() {
      var drag = mapDragRef.current;
      if (!drag) return;
      mapDragRef.current = null;
      setMapDrag(null);
      if (!drag.moved) {
        setMapSelection(null);
        return;
      }
      var x1 = Math.min(drag.x0, drag.x1);
      var x2 = Math.max(drag.x0, drag.x1);
      var y1 = Math.min(drag.y0, drag.y1);
      var y2 = Math.max(drag.y0, drag.y1);
      if (x2 - x1 < 10 || y2 - y1 < 10) return;
      var projection = mapProj;
      if (!projection) return;
      var a = projection.unproject(x1, y1);
      var b = projection.unproject(x2, y2);
      var bbox = SU.normalizeBBox({
        min_lat: Math.min(a.lat, b.lat), max_lat: Math.max(a.lat, b.lat),
        min_lon: Math.min(a.lon, b.lon), max_lon: Math.max(a.lon, b.lon)
      });
      if (bbox) {
        setMapSelection(null);
        applyBBoxFilter(bbox);
      }
    }

    /* ---------------- effects ---------------- */

    /* Boot: load asset + comparables, restore state from URL hash or session
       (or derive auto filters from the valuation object), then run search/map. */
    React.useEffect(function () {
      mountedRef.current = true;
      assetRef.current = null;
      compsRef.current = [];
      enrichRef.current = {};
      qRef.current = emptyQuery();
      draftRef.current = {};
      columnsRef.current = SU.DEFAULT_COLUMNS.slice();
      selectedRef.current = {};
      capsRef.current = { count: true, sort: true };
      batchStateRef.current = 'idle';
      batchQueueRef.current = [];
      batchRequestedRef.current = {};
      batchRunningRef.current = false;
      mapDragRef.current = null;
      setEnrich({});
      setPending({});
      setBulk({ busy: null, text: '' });
      setNotice(null);
      setActionError(null);
      setApproveState(null);
      setFallbackCard(null);
      setMapSelection(null);
      setMapDrag(null);
      setSavedMsg('');
      setSavedName('');
      setSearch(EMPTY_SEARCH);
      setMap(EMPTY_MAP);
      setQState(emptyQuery());
      setDraft({});
      setColumns(SU.DEFAULT_COLUMNS.slice());
      setSelected({});
      setSavedSets(SU.readSavedSets(projectId));
      setBoot('loading'); bootRef.current = 'loading';

      if (!projectId) return function () { mountedRef.current = false; abortAll(); };

      var initialHash = SU.parseHashQuery(route.query || {});
      var initialSession = SU.readSession(projectId);
      if (initialSession && initialSession.v !== 1) initialSession = null;

      loadComps(true);
      loadAsset().then(function (assetItem) {
        if (!mountedRef.current || projectIdRef.current !== projectId) return;
        var nextQ = null;
        var nextDraft = null;
        var nextColumns = null;
        var nextSelected = null;
        if (initialHash) {
          nextQ = {
            values: initialHash.values,
            sort: initialHash.sort,
            mode: initialHash.mode,
            limit: initialHash.limit,
            page: initialHash.page,
            cursors: [null],
            advOpen: initialHash.advOpen,
            mapView: initialHash.mapView
          };
          if (initialSession && initialSession.signature === SU.signature(initialHash.values, initialHash.sort, initialHash.limit) && Array.isArray(initialSession.cursors) && initialSession.cursors.length) {
            nextQ.cursors = initialSession.cursors.slice();
            if (nextQ.page >= nextQ.cursors.length || nextQ.cursors[nextQ.page] == null) { nextQ.page = 0; nextQ.cursors = [null]; }
          } else {
            nextQ.page = 0;
          }
          nextDraft = cloneValues(nextQ.values);
          if (initialSession) {
            nextColumns = validColumns(initialSession.columns);
            nextSelected = sanitizeSelected(initialSession.selected);
          }
        } else if (initialSession && initialSession.values && typeof initialSession.values === 'object') {
          var sessionCursors = Array.isArray(initialSession.cursors) && initialSession.cursors.length ? initialSession.cursors.slice() : [null];
          nextQ = {
            values: SU.pruneValues(SU.normalizeValues(initialSession.values)),
            sort: SU.normalizeSort(initialSession.sort),
            mode: ['cards', 'table', 'map'].indexOf(initialSession.mode) !== -1 ? initialSession.mode : 'cards',
            limit: Number(initialSession.limit) === 50 ? 50 : 20,
            page: Math.max(0, Math.floor(Number(initialSession.page) || 0)),
            cursors: sessionCursors,
            advOpen: !!initialSession.advOpen,
            mapView: {
              zoom: SU.clampZoom(initialSession.mapView && initialSession.mapView.zoom),
              bbox: SU.normalizeBBox(initialSession.mapView && initialSession.mapView.bbox)
            }
          };
          if (nextQ.page >= nextQ.cursors.length || nextQ.cursors[nextQ.page] == null) { nextQ.page = 0; nextQ.cursors = [null]; }
          nextDraft = cloneValues(nextQ.values);
          nextColumns = validColumns(initialSession.columns);
          nextSelected = sanitizeSelected(initialSession.selected);
        } else {
          var defaults = SU.assetDefaults(assetItem);
          if (defaults.hasDefaults) {
            nextQ = emptyQuery();
            nextQ.values = defaults.values;
            nextDraft = cloneValues(defaults.values);
            nextColumns = SU.DEFAULT_COLUMNS.slice();
            nextSelected = {};
          }
        }

        if (nextQ) {
          if (nextColumns) { setColumns(nextColumns); columnsRef.current = nextColumns; }
          if (nextSelected) { setSelected(nextSelected); selectedRef.current = nextSelected; }
          setDraft(nextDraft); draftRef.current = nextDraft;
          commitQuery(nextQ);
          setBoot('ready'); bootRef.current = 'ready';
          loadFor(nextQ);
        } else {
          var empty = emptyQuery();
          setDraft({}); draftRef.current = {};
          setColumns(SU.DEFAULT_COLUMNS.slice()); columnsRef.current = SU.DEFAULT_COLUMNS.slice();
          setSelected({}); selectedRef.current = {};
          commitQuery(empty);
          setBoot('manual'); bootRef.current = 'manual';
        }
      });

      return function () {
        mountedRef.current = false;
        abortAll();
        if (saveTimerRef.current) window.clearTimeout(saveTimerRef.current);
        if (autoTimerRef.current) window.clearTimeout(autoTimerRef.current);
      };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [projectId]);

    /* Persist applied state into the URL hash (replaceState: no history
       spam and no router scroll jump; reload restores the exact screen). */
    React.useEffect(function () {
      if (boot !== 'ready' || !projectId) return undefined;
      if (saveTimerRef.current) window.clearTimeout(saveTimerRef.current);
      saveTimerRef.current = window.setTimeout(function () {
        if (!mountedRef.current) return;
        try {
          var nextRaw = '#/projects/' + projectId + '/search?' + SU.buildHashQuery(qRef.current);
          if (window.location.hash !== nextRaw) {
            lastWrittenRef.current = nextRaw;
            window.history.replaceState(window.history.state, '', nextRaw);
          } else {
            lastWrittenRef.current = nextRaw;
          }
        } catch (error) {
          /* replaceState may be unavailable in a sandbox; state still lives in memory */
        }
      }, 160);
      return function () { if (saveTimerRef.current) window.clearTimeout(saveTimerRef.current); };
    }, [q, boot, projectId]);

    /* Persist session snapshot: selection, columns, cursor stack. */
    React.useEffect(function () {
      if (boot !== 'ready' || !projectId) return undefined;
      var timer = window.setTimeout(function () {
        if (!mountedRef.current) return;
        SU.writeSession(projectId, {
          v: 1,
          signature: SU.signature(qRef.current.values, qRef.current.sort, qRef.current.limit),
          values: qRef.current.values,
          sort: qRef.current.sort,
          mode: qRef.current.mode,
          limit: qRef.current.limit,
          page: qRef.current.page,
          cursors: qRef.current.cursors,
          advOpen: qRef.current.advOpen,
          mapView: qRef.current.mapView,
          columns: columnsRef.current,
          selected: selectedRef.current
        });
      }, 140);
      return function () { window.clearTimeout(timer); };
    }, [q, columns, selected, boot, projectId]);

    /* Auto-apply with a short debounce (explicit «Применить» still works). */
    React.useEffect(function () {
      if (boot !== 'ready' && boot !== 'manual') return undefined;
      if (Object.keys(SU.validateValues(draft, { assetCoords: assetHasCoords })).length) return undefined;
      if (!SU.hasAnyFilter(draft) && !SU.hasAnyFilter(qRef.current.values)) return undefined;
      var normalized = SU.pruneValues(SU.normalizeValues(draft));
      if (SU.valuesEqual(normalized, qRef.current.values)) return undefined;
      if (!SU.hasAnyFilter(normalized)) return undefined;
      if (autoTimerRef.current) window.clearTimeout(autoTimerRef.current);
      autoTimerRef.current = window.setTimeout(function () {
        if (!mountedRef.current || bootRef.current !== 'ready') return;
        applyDraftValues(draftRef.current, { auto: true });
      }, DRAFT_DEBOUNCE_MS);
      return function () { if (autoTimerRef.current) window.clearTimeout(autoTimerRef.current); };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [draft, boot, assetState.item]);

    /* Adopt an external hash change while staying on the search route. */
    React.useEffect(function () {
      if (bootRef.current !== 'ready') return;
      var rawNow = window.location.hash || '';
      if (rawNow && rawNow === lastWrittenRef.current) return;
      var parsed = SU.parseHashQuery(route.query || {});
      if (!parsed) return;
      if (SU.buildHashQuery(qRef.current) === SU.buildHashQuery(parsed)) return;
      var next = {
        values: parsed.values, sort: parsed.sort, mode: parsed.mode, limit: parsed.limit,
        page: parsed.page, cursors: [null], advOpen: parsed.advOpen, mapView: parsed.mapView
      };
      var copied = cloneValues(parsed.values);
      setDraft(copied); draftRef.current = copied;
      setColumns(function (prev) { return prev; });
      commitQuery(next);
      loadFor(next);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [routeRaw]);

    /* ---------------- derived eligibility helpers ---------------- */

    function compOfHit(hit) {
      return SU.comparableForHit(hit, compIndex);
    }

    function hitStatus(hit) {
      var comp = compOfHit(hit);
      return comp ? SU.statusMeta(comp.status) : { key: '', label: 'Не в аналогах', tone: 'outline' };
    }

    function warningsOf(hit) {
      return SU.warningsForHit(hit, warnCtx);
    }

    function fieldId(key) { return 'ws-f-' + key; }

    /* ---------------- render helpers: filters ---------------- */

    function inp(key, opts) {
      opts = opts || {};
      return h(P.Input, Object.assign({
        key: key,
        id: fieldId(key),
        label: SU.FIELD_LABELS[key] || key,
        value: draft[key] == null ? '' : draft[key],
        onChange: function (event) { setDraftField(key, event.target.value); },
        error: errors[key],
        autoComplete: 'off',
        'data-ws-filter': key
      }, opts));
    }

    function sel(key, options, opts) {
      opts = opts || {};
      return h(P.Select, Object.assign({
        key: key,
        id: fieldId(key),
        label: SU.FIELD_LABELS[key] || key,
        value: draft[key] || '',
        options: options,
        onChange: function (event) { setDraftField(key, event.target.value); },
        error: errors[key],
        'data-ws-filter': key
      }, opts));
    }

    function chk(key, label, hint) {
      return h('label', { key: key, className: 'ws-checkfield', 'data-ws-checkfield': key },
        h('input', {
          type: 'checkbox',
          id: fieldId(key),
          checked: draft[key] === true,
          onChange: function (event) { setDraftField(key, event.target.checked); },
          'data-ws-filter': key
        }),
        h('span', { className: 'ws-checkfield__label' }, label),
        hint ? h('span', { className: 'ws-checkfield__hint small muted' }, hint) : null
      );
    }

    function range(prefix, minLabel, maxLabel) {
      return h('div', { className: 'ws-range', key: prefix },
        inp(prefix + '_min', { label: minLabel }),
        inp(prefix + '_max', { label: maxLabel })
      );
    }

    function sortSelect() {
      return h(P.Select, {
        key: 'sort', id: 'ws-sort', label: 'Сортировка', value: q.sort,
        options: SU.SORT_OPTIONS.map(function (opt) {
          return { value: opt.value, label: opt.label, disabled: opt.value === 'distance_asc' && !hasSubjectCoords };
        }),
        onChange: function (event) { changeSort(event.target.value); },
        hint: q.mode === 'map' ? 'Сортировка применяется в режимах «Карточки» и «Таблица».' : undefined,
        'data-ws-sort': 'main'
      });
    }

    function renderAdvanced() {
      if (!q.advOpen) return null;
      var geoFields = [
        inp('address', { placeholder: 'улица, дом', hint: 'Подстрока адреса, без учёта регистра' }),
        inp('metro', { placeholder: 'например, Кирова', hint: 'Подстрока по станции метро' }),
        h('div', { className: 'ws-range', key: 'center' },
          inp('lat', { label: 'Широта центра', inputMode: 'decimal', placeholder: '52.286' }),
          inp('lon', { label: 'Долгота центра', inputMode: 'decimal', placeholder: '104.280' })
        ),
        h('div', { className: 'ws-grid ws-grid--4', key: 'bbox' },
          inp('lat_min', { label: 'Широта мин.', inputMode: 'decimal', placeholder: '52.20' }),
          inp('lat_max', { label: 'Широта макс.', inputMode: 'decimal', placeholder: '52.40' }),
          inp('lon_min', { label: 'Долгота мин.', inputMode: 'decimal', placeholder: '104.10' }),
          inp('lon_max', { label: 'Долгота макс.', inputMode: 'decimal', placeholder: '104.40' })
        ),
        h('p', { className: 'ws-hint small muted', key: 'bboxhint' }, 'Область (bbox) можно выделить мышью на карте; после заполнения всех четырёх границ фильтр применяется автоматически. Радиус и расстояние считаются от координат объекта оценки, а если их нет — от центра, указанного выше.')
      ];

      var priceFields = [
        range('price_per_m2', 'Цена за м² от, ₽', 'Цена за м² до, ₽'),
        inp('price_deviation_pct', { label: 'Отклонение цены от объекта, %', inputMode: 'decimal', hint: '0–100: ограничить объекты ценой в пределах ±N% от объекта/середины диапазона', placeholder: 'например, 25' })
      ];
      if (!hiddenDraft.area_living_min) {
        priceFields.push(range('area_living', 'Жилая площадь от, м²', 'Жилая площадь до, м²'));
      }
      if (!hiddenDraft.area_kitchen_min) {
        priceFields.push(range('area_kitchen', 'Площадь кухни от, м²', 'Площадь кухни до, м²'));
      }
      priceFields.push(h('div', { className: 'ws-checkrow', key: 'pricecut' },
        chk('has_price_cut', 'Только со снижением цены', 'Объявления, где цена снижалась за время наблюдений')
      ));

      var houseFields = [];
      if (!hiddenDraft.floor_min) {
        houseFields.push(range('floor', 'Этаж от', 'Этаж до'));
        houseFields.push(range('floors_total', 'Этажность от', 'Этажность до'));
        houseFields.push(inp('wall_material', { label: 'Тип дома / стены', list: 'ws-walls', placeholder: 'например, Кирпичный', hint: 'Точное совпадение материала стен (без учёта регистра)' }));
      }
      if (!hiddenDraft.market_segment) {
        houseFields.push(sel('market_segment', SU.MARKET_SEGMENTS, { label: 'Сегмент рынка' }));
      }

      var dateFields = [
        h('div', { className: 'ws-range', key: 'published' },
          inp('published_from', { label: 'Публикация с', type: 'date' }),
          inp('published_to', { label: 'Публикация по', type: 'date' })
        ),
        h('div', { className: 'ws-range', key: 'observed' },
          inp('observed_from', { label: 'Наблюдение с', type: 'date' }),
          inp('observed_to', { label: 'Наблюдение по', type: 'date' })
        ),
        h('div', { className: 'ws-range', key: 'source' },
          sel('source_code', SU.SOURCE_OPTIONS, { label: 'Источник' }),
          sel('currency', SU.CURRENCY_OPTIONS, { label: 'Валюта' })
        )
      ];

      var qualityFields = [
        inp('quality_min', { label: 'Качество не ниже (0–100)', inputMode: 'numeric', placeholder: 'например, 70' }),
        inp('min_score', { label: 'Минимальное сходство (0–1)', inputMode: 'decimal', placeholder: 'например, 0.5', hint: 'Пост-фильтр по оценке сходства; 0,5 = 50%' }),
        h('div', { className: 'ws-checkrow', key: 'qualitychecks' },
          chk('has_coords', 'Только с координатами'),
          chk('has_anomalies', 'Только с аномалиями', 'Аномальная цена, площадь или комнатность'),
          chk('area_valid', 'Только с корректной площадью'),
          chk('only_active', 'Только активные объявления')
        )
      ];

      return h('div', { id: 'ws-advanced', className: 'ws-adv', 'data-ws-advanced': 'true' },
        h('fieldset', { className: 'ws-adv__group' },
          h('legend', null, 'География и область'),
          h('div', { className: 'ws-grid ws-grid--2' }, geoFields[0], geoFields[1]),
          geoFields[2],
          geoFields[3],
          geoFields[4]
        ),
        h('fieldset', { className: 'ws-adv__group' },
          h('legend', null, 'Цена и площадь'),
          h('div', { className: 'ws-grid ws-grid--2' }, priceFields)
        ),
        houseFields.length
          ? h('fieldset', { className: 'ws-adv__group' },
              h('legend', null, 'Дом и характеристики'),
              h('div', { className: 'ws-grid ws-grid--2' }, houseFields)
            )
          : null,
        h('fieldset', { className: 'ws-adv__group' },
          h('legend', null, 'Даты, источник и валюта'),
          h('div', { className: 'ws-grid ws-grid--2' }, dateFields)
        ),
        h('fieldset', { className: 'ws-adv__group' },
          h('legend', null, 'Качество, полнота и сходство'),
          h('div', { className: 'ws-grid ws-grid--2' }, qualityFields)
        ),
        h('p', { className: 'ws-hint small muted' }, 'Показаны только фильтры, которые поддерживает market-service. Поля, неприменимые к выбранной категории (комнаты и этаж — для участка, жилая площадь и кухня — не для квартир/домов), скрываются и не отправляются на сервер.')
      );
    }

    function renderColumnsMenu() {
      return h('details', { className: 'ws-colmenu', 'data-ws-colmenu': 'true' },
        h('summary', { className: 'ws-colmenu__toggle' }, h(P.Icon, { name: 'columns-3', size: 15 }), 'Столбцы'),
        h('div', { className: 'ws-colmenu__panel', role: 'group', 'aria-label': 'Видимые столбцы таблицы' },
          SU.COLUMN_DEFS.map(function (def) {
            var checked = columns.indexOf(def.key) !== -1;
            return h('label', { key: def.key, className: 'ws-colmenu__item' },
              h('input', {
                type: 'checkbox', checked: checked,
                onChange: function (event) {
                  setColumns(function (prev) {
                    var next = prev.slice();
                    var idx = next.indexOf(def.key);
                    if (event.target.checked && idx === -1) next.push(def.key);
                    if (!event.target.checked && idx !== -1) next.splice(idx, 1);
                    return next.length ? next : prev;
                  });
                },
                'data-ws-col': def.key
              }),
              h('span', null, def.label)
            );
          }),
          h('div', { className: 'ws-colmenu__foot' },
            h('button', {
              type: 'button', className: 'ock-btn ock-btn--link',
              onClick: function () { setColumns(SU.DEFAULT_COLUMNS.slice()); }
            }, 'По умолчанию')
          )
        )
      );
    }

    function renderSavedSets() {
      return h('div', { className: 'ws-saved', 'data-ws-saved-block': 'true' },
        h('div', { className: 'ws-saved__title' },
          h(P.Icon, { name: 'folder-open', size: 15 }),
          h('span', { className: 'strong' }, 'Сохранённые наборы'),
          savedSets.length ? h(P.Badge, { tone: 'neutral' }, String(savedSets.length)) : null
        ),
        savedSets.length
          ? h('ul', { className: 'ws-saved__list' }, savedSets.map(function (set) {
              return h('li', { key: set.id, className: 'ws-saved__item', 'data-ws-saved': set.name },
                h('div', { className: 'ws-saved__name' },
                  h('span', { className: 'strong' }, set.name),
                  h('span', { className: 'small muted' }, ' · ' + SU.formatFilterCount(set.state.values) + ' ' + plural(SU.formatFilterCount(set.state.values), 'фильтр', 'фильтра', 'фильтров'))
                ),
                h('div', { className: 'ws-saved__actions' },
                  h(P.Button, { size: 'sm', variant: 'secondary', onClick: function () { applySavedSet(set); }, 'data-ws-saved-apply': set.id }, 'Применить'),
                  h(P.IconButton, {
                    size: 'sm', 'aria-label': 'Удалить набор «' + set.name + '»', title: 'Удалить набор',
                    onClick: function () { deleteSavedSet(set.id); },
                    'data-ws-saved-delete': set.id
                  }, h(P.Icon, { name: 'trash-2', size: 15 }))
                )
              );
            }))
          : h('p', { className: 'ws-saved__empty small muted' }, 'Сохраните удачное сочетание фильтров, чтобы вернуться к нему в один клик. Наборы хранятся в этом браузере (localStorage).')
      );
    }

    function renderAssetContext() {
      if (assetState.status === 'loading' && !assetInfo) {
        return h('div', { className: 'ws-asset ws-asset--loading', 'data-ws-asset': 'loading' },
          h(P.Spinner, null), h('span', { className: 'small muted' }, 'Загружаем параметры объекта оценки…'));
      }
      if (!assetInfo) {
        return h('div', { className: 'ws-asset ws-asset--warn', 'data-ws-asset': 'empty' },
          h('span', { className: 'ws-asset__icon' }, h(P.Icon, { name: 'circle-alert', size: 18 })),
          h('div', { className: 'ws-asset__body' },
            h('div', { className: 'ws-asset__title' }, 'Параметры объекта оценки не загружены'),
            h('div', { className: 'small muted' }, assetState.error
              ? 'Не удалось получить объект оценки: ' + API.errorText(assetState.error) + '. Выберите категорию, регион и площадь вручную — поиск запустится сам.'
              : 'В проекте не заполнен объект оценки. Выберите категорию, регион и площадь вручную — поиск запустится сам.'),
            h(P.Button, { size: 'sm', variant: 'secondary', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 14 }), onClick: function () { loadAsset(); } }, 'Повторить загрузку объекта')
          )
        );
      }
      var bits = [];
      if (assetInfo.propertyType) bits.push(SU.propertyTypeLabel(assetInfo.propertyType));
      if (assetInfo.areaM2 != null) bits.push(SU.fmtArea(assetInfo.areaM2));
      if (assetInfo.rooms != null) bits.push(SU.fmtRooms(assetInfo.rooms));
      if (assetInfo.address) bits.push(assetInfo.address);
      if (assetInfo.city) bits.push(assetInfo.city);
      if (assetInfo.regionCode) bits.push(assetInfo.regionCode);
      return h('div', { className: 'ws-asset', 'data-ws-asset': 'ready' },
        h('span', { className: 'ws-asset__icon' }, h(P.Icon, { name: 'land-plot', size: 20 })),
        h('div', { className: 'ws-asset__body' },
          h('div', { className: 'ws-asset__title' }, 'Объект оценки: ' + (bits.slice(0, 3).join(' · ') || 'параметры не заполнены')),
          h('div', { className: 'ws-asset__meta small muted' },
            [assetInfo.address, assetInfo.city, assetInfo.regionCode].filter(Boolean).join(' · ') || 'Адрес не заполнен',
            ' · ',
            assetInfo.hasCoords
              ? 'координаты: ' + SU.fmtNum(assetInfo.lat, 5) + ', ' + SU.fmtNum(assetInfo.lon, 5)
              : 'координаты не заданы'
          ),
          h('div', { className: 'ws-asset__note small' },
            'Фильтры подставлены автоматически: категория, продажа, регион и город, площадь ±20%',
            assetInfo.rooms != null ? ', комнаты' : '',
            '. Автоподбор ранжирует выдачу по сходству с объектом оценки (subject); объяснение — в каждой карточке.'
          )
        ),
        subjectActive
          ? h(P.Badge, { tone: 'info', pill: true, title: 'Ранжирование по сходству с объектом оценки' }, 'Автоподбор по объекту')
          : h(P.Badge, { tone: 'outline', pill: true, title: 'Для объекта оценки не хватает данных (площади/координат) — сходство считается по доступным признакам' }, 'Сходство по доступным данным')
      );
    }

    function renderFilterCard() {
      var roomsOn = !hiddenDraft.rooms_min;
      var basic = [
        sel('property_type', [{ value: '', label: 'Любая категория' }].concat(SU.PROPERTY_TYPES)),
        sel('deal_type', [{ value: '', label: 'Любая сделка' }].concat(SU.DEAL_TYPES)),
        inp('region_code', { list: 'ws-regions', placeholder: 'Например, ИРКУТСКАЯ ОБЛАСТЬ' }),
        inp('city', { placeholder: 'Например, Иркутск' }),
        inp('district', { placeholder: 'Например, Правобережный' }),
        range('price', 'Цена от, ₽', 'Цена до, ₽'),
        range('area', 'Площадь от, м²', 'Площадь до, м²'),
        roomsOn ? range('rooms', 'Комнат от', 'Комнат до') : null,
        inp('radius_km', { label: 'Радиус, км', inputMode: 'decimal', placeholder: 'например, 3', hint: 'Вокруг координат объекта оценки; если их нет — укажите центр в расширенных фильтрах' }),
        sortSelect()
      ].filter(Boolean);

      return h(P.Card, {
        className: 'ws-filters',
        title: h('span', { className: 'ws-filters__title' }, h(P.Icon, { name: 'sliders-horizontal', size: 18 }), 'Фильтры подбора'),
        actions: [
          h(P.Badge, { key: 'active', tone: activeFiltersCount ? 'info' : 'neutral', className: 'ws-filters__count', title: 'Число заполненных фильтров' }, 'Активных: ' + activeFiltersCount),
          h(P.Button, {
            key: 'adv', size: 'sm', variant: q.advOpen ? 'primary' : 'secondary',
            iconLeft: h(P.Icon, { name: 'filter', size: 15 }),
            iconRight: h(P.Icon, { name: q.advOpen ? 'chevron-up' : 'chevron-down', size: 15 }),
            'aria-expanded': q.advOpen ? 'true' : 'false', 'aria-controls': 'ws-advanced',
            onClick: function () {
              var next = Object.assign({}, qRef.current, { advOpen: !qRef.current.advOpen });
              commitQuery(next);
            },
            'data-ws-action': 'toggle-adv'
          }, 'Расширенные фильтры'),
          h(P.Button, {
            key: 'refresh', size: 'sm', variant: 'ghost',
            iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }),
            onClick: handleRefresh,
            loading: search.status === 'loading' || map.status === 'loading',
            'data-ws-action': 'refresh'
          }, 'Обновить')
        ]
      },
        h('datalist', { id: 'ws-regions' }, SU.REGION_SUGGESTIONS.map(function (region) { return h('option', { key: region, value: region }); })),
        h('datalist', { id: 'ws-walls' }, SU.WALL_OPTIONS.map(function (wall) { return h('option', { key: wall, value: wall }); })),
        h('div', { className: 'ws-filters__basic' }, basic),
        q.advOpen ? renderAdvanced() : null,
        h('div', { className: 'ws-filters__actions' },
          h(P.Button, {
            variant: 'primary', size: 'md', iconLeft: h(P.Icon, { name: 'search', size: 16 }),
            onClick: handleApply, 'data-ws-action': 'apply', title: 'Применить фильтры сейчас (изменения и так применяются автоматически)'
          }, 'Применить'),
          h(P.Button, {
            variant: 'secondary', size: 'md', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }),
            onClick: resetToDefaults, 'data-ws-action': 'reset', title: 'Вернуть фильтры, построенные по объекту оценки'
          }, 'Сбросить'),
          h('span', { className: 'ws-filters__autohint small muted' }, errorsCount ? 'Исправьте ошибки в фильтрах — поиск применится автоматически.' : 'Изменения применяются автоматически через ~0,5 с; «Применить» — сразу.')
        ),
        h('div', { className: 'ws-saveform' },
          h('label', { className: 'ws-saveform__label small', htmlFor: 'ws-set-name' }, 'Название набора'),
          h('div', { className: 'ws-saveform__row' },
            h('input', {
              id: 'ws-set-name', className: 'ws-saveform__input',
              value: savedName, maxLength: 80, placeholder: 'Например, «Иркутск, участки 2–4 сотки»',
              onChange: function (event) { setSavedName(event.target.value); if (savedMsg) setSavedMsg(''); },
              onKeyDown: function (event) { if (event.key === 'Enter') { event.preventDefault(); saveCurrentSet(); } },
              'aria-describedby': savedMsg ? 'ws-set-msg' : undefined,
              'data-ws-set-name': 'true'
            }),
            h(P.Button, {
              variant: 'secondary', size: 'md', iconLeft: h(P.Icon, { name: 'save', size: 15 }),
              onClick: saveCurrentSet, 'data-ws-action': 'save-set'
            }, 'Сохранить набор')
          ),
          savedMsg ? h('div', { id: 'ws-set-msg', className: 'ws-fieldmsg', role: 'alert', 'data-ws-set-msg': 'true' }, savedMsg) : null
        ),
        renderSavedSets()
      );
    }

    /* ---------------- render helpers: results bar / pager ---------------- */

    function renderResultBar() {
      return h('div', { className: 'ws-resultbar' },
        h('div', { className: 'ws-modes', role: 'group', 'aria-label': 'Режим отображения результатов' },
          MODES.map(function (mode) {
            var active = q.mode === mode.value;
            return h('button', {
              key: mode.value, type: 'button',
              className: cx('ws-mode', active && 'ws-mode--active'),
              'aria-pressed': active ? 'true' : 'false',
              'data-ws-mode': mode.value,
              onClick: function () { changeMode(mode.value); }
            }, h(P.Icon, { name: mode.icon, size: 16 }), h('span', null, mode.label));
          })
        ),
        h('div', { className: 'ws-resultbar__right' },
          q.mode === 'table' ? renderColumnsMenu() : null,
          q.mode === 'table' ? h('label', { className: 'ws-inlinefield' },
            h('span', { className: 'small muted' }, 'На странице'),
            h('select', {
              id: 'ws-limit', className: 'ws-inlinefield__select', value: String(q.limit),
              onChange: function (event) { changeLimit(event.target.value); },
              'aria-label': 'Строк на странице', 'data-ws-limit': 'true'
            },
              h('option', { value: '20' }, '20'),
              h('option', { value: '50' }, '50')
            )
          ) : null,
          (q.mode === 'table' || q.mode === 'cards')
            ? h(P.Button, {
                variant: 'secondary', size: 'sm',
                iconLeft: h(P.Icon, { name: 'download', size: 15 }),
                onClick: downloadCsv,
                disabled: !displayItems.length,
                title: 'Скачать CSV текущей загруженной страницы (BOM, разделитель «;»)',
                'data-ws-action': 'csv'
              }, 'Скачать CSV')
            : null
        )
      );
    }

    function renderSelectionBar() {
      var addCount = addTargets.length;
      var approveCount = approveTargets.length;
      return h('div', { className: 'ws-bulkbar', 'data-ws-bulkbar': 'true' },
        h('div', { className: 'ws-bulkbar__info' },
          h('span', { className: 'ws-bulkbar__counter' }, 'Выбрано: ', h('strong', { 'data-ws-selected-count': 'true' }, String(selectedCount))),
          h('button', {
            type: 'button', className: 'ock-btn ock-btn--link ws-linkbtn',
            onClick: clearSelection, disabled: selectedCount === 0, 'data-ws-action': 'clear-selection'
          }, 'Очистить выбор'),
          (q.mode !== 'map' && displayItems.length)
            ? h('button', {
                type: 'button', className: 'ock-btn ock-btn--link ws-linkbtn',
                onClick: togglePageSelection, 'data-ws-action': 'select-page'
              }, pageAllSelected ? 'Снять выбор на странице' : 'Выбрать все на странице')
            : null
        ),
        selectedCount
          ? h('div', { className: 'ws-bulkbar__actions' },
              h(P.Button, {
                variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'plus', size: 14 }),
                onClick: bulkAdd, loading: bulk.busy === 'add', disabled: !canWrite || !!bulk.busy || !addCount,
                title: !canWrite ? 'Нет права comparable.write' : !addCount ? 'Все выбранные объекты уже есть в аналогах' : 'Добавить выбранные в аналоги проекта',
                'data-ws-action': 'bulk-add'
              }, 'Добавить в аналоги' + (addCount ? ' (' + addCount + ')' : '')),
              h(P.Button, {
                variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'check', size: 14 }),
                onClick: openApproveBulk, disabled: !canApprove || !!bulk.busy || !approveCount,
                title: !canApprove ? 'Нет права comparable.approve' : !approveCount ? 'Среди выбранных нет предложенных аналогов для утверждения' : 'Утвердить выбранные предложенные аналоги',
                'data-ws-action': 'bulk-approve'
              }, 'Утвердить' + (approveCount ? ' (' + approveCount + ')' : ''))
            )
          : null,
        bulk.busy ? h('span', { className: 'ws-bulkbar__progress small', role: 'status', 'aria-live': 'polite' }, bulk.text || 'Выполняем…') : null
      );
    }

    function renderPager() {
      return h('div', { className: 'ws-pager', 'data-ws-pager': 'true' },
        h('div', { className: 'ws-pager__info small muted' }, rangeText),
        h('div', { className: 'ws-pager__actions' },
          h(P.Button, {
            variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'chevron-left', size: 15 }),
            disabled: q.page <= 0 || search.status === 'loading', onClick: handlePrev, 'data-ws-page': 'prev'
          }, 'Назад'),
          h('span', { className: 'ws-pager__page small' }, 'Страница ' + (q.page + 1)),
          h(P.Button, {
            variant: 'secondary', size: 'sm', iconRight: h(P.Icon, { name: 'chevron-right', size: 15 }),
            disabled: !hasNext || search.status === 'loading', onClick: handleNext, 'data-ws-page': 'next'
          }, 'Далее')
        )
      );
    }

    /* ---------------- render helpers: table ---------------- */

    function renderTh(def) {
      var sortable = !!SORT_COLUMN_KEYS[def.key];
      if (!sortable) {
        return h('th', { key: def.key, scope: 'col', className: 'ws-th', 'data-ws-th': def.key }, def.label);
      }
      var dir = SU.sortDirectionFor(def.key, q.sort);
      var disabled = def.key === 'distance_m' && !hasSubjectCoords;
      var nextSort = SU.nextSortForColumn(def.key, q.sort);
      var ariaSort = dir === 'asc' ? 'ascending' : dir === 'desc' ? 'descending' : 'none';
      return h('th', {
        key: def.key, scope: 'col',
        className: cx('ws-th', 'ws-th--sortable', dir && 'ws-th--sorted'),
        'aria-sort': ariaSort, 'data-ws-th': def.key
      },
        h('button', {
          type: 'button', className: 'ws-thsort', disabled: disabled,
          onClick: function () { if (nextSort) changeSort(nextSort); },
          title: disabled ? 'Нужны координаты объекта оценки' : 'Сортировать: ' + SU.sortLabel(nextSort),
          'aria-label': disabled ? def.label + ' — сортировка недоступна без координат объекта' : 'Сортировать по столбцу «' + def.label + '»'
        },
          h('span', null, def.label),
          h('span', { className: cx('ws-thsort__arrow', dir && 'is-active'), 'aria-hidden': 'true' }, dir === 'asc' ? '▲' : dir === 'desc' ? '▼' : '↕')
        )
      );
    }

    function cellAnomaly(def, hit) {
      var flags = SU.flagsOf(hit);
      if (!flags.length) return '';
      if (def.key === 'price' && flags.indexOf('price_anomaly') !== -1) return 'ws-td--anomaly';
      if (def.key === 'price_per_m2' && flags.indexOf('price_per_m2_anomaly') !== -1) return 'ws-td--anomaly';
      if (def.key === 'area_m2' && (flags.indexOf('area_anomaly') !== -1 || flags.indexOf('area_out_of_range') !== -1 || flags.indexOf('invalid_area') !== -1)) return 'ws-td--anomaly';
      if (def.key === 'rooms' && (flags.indexOf('rooms_anomaly') !== -1 || flags.indexOf('invalid_rooms') !== -1)) return 'ws-td--anomaly';
      return '';
    }

    function renderCell(def, hit, comp) {
      var key = def.key;
      if (key === 'address') return hit._address ? hit._address : h(Miss);
      if (key === 'price') return hit._price != null ? SU.fmtMoney(hit._price, hit.currency) : h(Miss);
      if (key === 'price_per_m2') return hit._pricePerM2 != null ? SU.fmtMoney(hit._pricePerM2, hit.currency) : h(Miss);
      if (key === 'area_m2') return hit._area != null ? SU.fmtNum(hit._area, 2) : h(Miss);
      if (key === 'rooms') return hit.rooms != null ? h('span', { title: SU.fmtRooms(hit.rooms) }, hit.rooms === 0 ? 'Студия' : String(hit.rooms)) : h(Miss);
      if (key === 'floor') return hit.floor != null ? (hit.floors_total != null ? hit.floor + ' / ' + hit.floors_total : String(hit.floor)) : h(Miss);
      if (key === 'floors_total') return hit.floors_total != null ? String(hit.floors_total) : h(Miss);
      if (key === 'year_built') return hit.year_built != null ? String(hit.year_built) : h(Miss);
      if (key === 'wall_material') return hit.wall_material ? String(hit.wall_material) : h(Miss);
      if (key === 'condition') return hit.condition ? String(hit.condition) : h(Miss);
      if (key === 'district') return hit._district || hit.district ? String(hit._district || hit.district) : h(Miss);
      if (key === 'source') return hit.source ? SU.sourceLabel(hit.source) : h(Miss);
      if (key === 'observed_at') return hit.observed_at ? h('span', { title: SU.fmtDateTime(hit.observed_at) }, SU.fmtDate(hit.observed_at)) : h(Miss);
      if (key === 'distance_m') return hit._distance != null ? SU.fmtDistance(hit._distance) : h(Miss);
      if (key === 'score') return h(ScoreBar, { score: hit.score });
      if (key === 'status') {
        var st = comp ? SU.statusMeta(comp.status) : null;
        return st ? h(P.Badge, { tone: st.tone, pill: true, dot: true }, st.label) : h('span', { className: 'small muted' }, 'Не в аналогах');
      }
      if (key === 'quality') {
        var flags = SU.flagsOf(hit);
        return h('span', { className: 'ws-quality' },
          hit.quality_score != null ? h('span', { className: 'mono' }, String(hit.quality_score)) : h(Miss),
          flags.length ? h('span', { className: 'small muted', title: flags.map(SU.flagLabel).join(', ') }, ' · ' + flags.length + ' ' + plural(flags.length, 'флаг', 'флага', 'флагов')) : null
        );
      }
      return h(Miss);
    }

    function renderRowActions(hit, comp) {
      var id = hit._id;
      var href = hit._sourceUrl;
      var isPending = !!(pending[id]);
      var actions = [];
      /* Compact icon actions keep the table readable; labels are available
         to screen readers and as tooltips. */
      actions.push(h(P.Button, {
        key: 'card', variant: 'ghost', size: 'sm',
        iconLeft: h(P.Icon, { name: 'file-text', size: 15 }),
        onClick: function () { openObjectCard(hit); },
        'data-ws-open-row': id, 'aria-label': 'Открыть карточку: ' + (hit._title || hit._address || 'объект'),
        title: 'Открыть карточку объекта'
      }));
      if (!comp) {
        actions.push(h(P.Button, {
          key: 'add', variant: 'secondary', size: 'sm',
          iconLeft: h(P.Icon, { name: 'plus', size: 15 }),
          onClick: function () { addHit(hit); },
          loading: pending[id] === 'add', disabled: !canWrite || isPending || !!bulk.busy,
          title: !canWrite ? 'Нет права comparable.write' : 'Добавить в аналоги проекта',
          'aria-label': 'Добавить в аналоги: ' + (hit._title || hit._address || 'объект'),
          'data-ws-add': id
        }));
      } else if (comp.status === 'proposed') {
        actions.push(h(P.Button, {
          key: 'approve', variant: 'secondary', size: 'sm',
          iconLeft: h(P.Icon, { name: 'check', size: 15 }),
          onClick: function () { openApproveSingle(hit); },
          disabled: !canApprove || isPending || !!bulk.busy,
          title: !canApprove ? 'Нет права comparable.approve' : 'Утвердить аналог (снимок фиксируется)',
          'aria-label': 'Утвердить аналог: ' + (hit._title || hit._address || 'объект'),
          'data-ws-approve': id
        }));
      }
      if (href) {
        actions.push(h('a', {
          key: 'src', className: 'ock-iconbtn ock-iconbtn--sm ock-iconbtn--bordered', href: href, target: '_blank', rel: 'noopener noreferrer',
          'aria-label': 'Открыть источник в новой вкладке', title: 'Открыть источник', 'data-ws-source': id,
          onClick: function (event) { event.stopPropagation(); }
        }, h(P.Icon, { name: 'external-link', size: 14 })));
      }
      return h('div', { className: 'ws-rowactions' }, actions);
    }

    function handleRowClick(event, hit) {
      var target = event.target;
      if (target && target.closest && target.closest('button, a, input, label, select, textarea')) return;
      openObjectCard(hit);
    }

    function handleRowKey(event, hit) {
      if (event.target !== event.currentTarget) return;
      if (event.key === 'Enter' || event.key === ' ') {
        event.preventDefault();
        openObjectCard(hit);
      }
    }

    function renderTable() {
      var cols = SU.COLUMN_DEFS.filter(function (def) { return columns.indexOf(def.key) !== -1; });
      var colCount = 2 + cols.length + 1;
      var addressVisible = columns.indexOf('address') !== -1;
      var statusVisible = columns.indexOf('status') !== -1;
      var bodyRows = displayItems.map(function (hit, rowIndex) {
        var comp = compOfHit(hit);
        var id = hit._id;
        var isSel = !!selected[id];
        var warnings = warningsOf(hit);
        var flags = SU.flagsOf(hit);
        var anomalies = flags.filter(SU.isAnomalyFlag);
        return h('tr', {
          key: id || ('row-' + rowIndex),
          className: cx('ws-tr', isSel && 'ws-tr--selected', (warnings.length || anomalies.length) && 'ws-tr--warn'),
          'data-ws-row': id, tabIndex: 0,
          onClick: function (event) { handleRowClick(event, hit); },
          onKeyDown: function (event) { handleRowKey(event, hit); }
        },
          h('td', { className: 'ws-td ws-td--check' },
            h('input', {
              type: 'checkbox', checked: isSel,
              onChange: function (event) { toggleSelectHit(hit, event.target.checked); },
              onClick: function (event) { event.stopPropagation(); },
              'aria-label': 'Выбрать: ' + (hit._title || hit._address || 'объект'),
              'data-ws-select': id
            })
          ),
          h('td', { className: 'ws-td ws-td--object' },
            h('button', {
              type: 'button', className: 'ws-objectlink',
              onClick: function (event) { event.stopPropagation(); openObjectCard(hit); },
              'data-ws-open-card': id, title: 'Открыть карточку объекта'
            }, hit._title || hit._address || 'Объект без названия'),
            hit._title && hit._address && !addressVisible ? h('div', { className: 'ws-td__sub small muted' }, hit._address) : null,
            (flags.length || warnings.length || (comp && !statusVisible))
              ? h('div', { className: 'ws-td__chips' },
                  (comp && !statusVisible)
                    ? h(P.Badge, { tone: SU.statusMeta(comp.status).tone, pill: true, dot: true }, SU.statusMeta(comp.status).label)
                    : null,
                  flags.length ? h(FlagChips, { hit: hit }) : null,
                  warnings.length
                    ? h('span', { className: 'ws-flag ws-flag--warn', title: warnings.map(function (w) { return w.text; }).join(' ') }, h(P.Icon, { name: 'triangle-alert', size: 12 }), 'Предупреждение')
                    : null
                )
              : null
          ),
          cols.map(function (def) {
            var cls = cellAnomaly(def, hit);
            var flagsForTitle = cls ? SU.flagsOf(hit).map(SU.flagLabel).join(', ') : undefined;
            return h('td', {
              key: def.key,
              className: cx('ws-td', def.numeric && 'ws-td--num', cls),
              'data-ws-cell': def.key,
              title: flagsForTitle
            }, renderCell(def, hit, comp));
          }),
          h('td', { className: 'ws-td ws-td--actions' }, renderRowActions(hit, comp))
        );
      });
      return h('div', { className: 'ws-table-card' },
        h('div', { className: 'ws-table-wrap', role: 'region', 'aria-label': 'Результаты поиска аналогов (таблица)', tabIndex: 0, 'data-ws-table-wrap': 'true' },
          h('table', { className: 'ws-table', 'aria-busy': search.status === 'loading' ? 'true' : 'false', 'data-ws-table': 'true' },
            h('caption', { className: 'visually-hidden' }, 'Результаты поиска аналогов: объекты, характеристики, сходство и статус рассмотрения'),
            h('thead', null,
              h('tr', null,
                h('th', { scope: 'col', className: 'ws-th ws-th--check' },
                  h(TriCheckbox, {
                    checked: pageAllSelected, indeterminate: pageSomeSelected && !pageAllSelected,
                    onChange: togglePageSelection, label: 'Выбрать все на текущей странице',
                    'data-ws-select-all': 'true'
                  })
                ),
                h('th', { scope: 'col', className: 'ws-th ws-th--object' }, 'Объект'),
                cols.map(renderTh),
                h('th', { scope: 'col', className: 'ws-th ws-th--actions' }, 'Действия')
              )
            ),
            h('tbody', null, bodyRows.length ? bodyRows : h('tr', null, h('td', { colSpan: colCount, className: 'ws-td ws-td--empty' },
              search.status === 'loading' ? h(P.LoadingBlock, { label: 'Загружаем результаты…' }) : 'Нет строк для отображения.')))
          )
        ),
        renderPager()
      );
    }

    /* ---------------- render helpers: cards ---------------- */

    function renderCards() {
      return h('div', { className: 'ws-results' },
        h('div', { className: 'ws-cards', 'data-ws-cards': 'true' },
          displayItems.map(function (hit) {
            var comp = compOfHit(hit);
            return h(ResultCard, {
              key: hit._id,
              hit: hit,
              comp: comp,
              selected: !!selected[hit._id],
              pending: pending[hit._id],
              busy: !!bulk.busy,
              canApprove: canApprove,
              canWrite: canWrite,
              warnings: warningsOf(hit),
              onToggleSelect: function (checked) { toggleSelectHit(hit, checked); },
              onOpenCard: function () { openObjectCard(hit); },
              onAdd: function () { addHit(hit); },
              onApprove: function () { openApproveSingle(hit); }
            });
          })
        ),
        renderPager()
      );
    }

    /* ---------------- render helpers: map ---------------- */

    function legendColor() {
      if (!mapCells.length) return '';
      return 'linear-gradient(90deg, ' + MAP_PALETTE.join(', ') + ')';
    }

    function mapMetricInfo() {
      var hasUnit = mapCells.some(function (c) { return SU.toNumber(c.median_unit_price) != null; });
      var hasPrice = mapCells.some(function (c) { return SU.toNumber(c.median_price) != null; });
      if (hasUnit) return { key: 'median_unit_price', title: 'Цвет — медианная цена за м²', format: function (v) { return SU.fmtMoney(v); } };
      if (hasPrice) return { key: 'median_price', title: 'Цвет — медианная цена', format: function (v) { return SU.fmtMoney(v); } };
      return { key: 'count', title: 'Цвет — число объявлений в ячейке', format: function (v) { return fmtCount(v); } };
    }

    function renderMapSvg() {
      var metric = mapMetricInfo();
      var metricValues = mapCells.map(function (c) { return SU.toNumber(c[metric.key]); }).filter(function (v) { return v != null; });
      var mMin = metricValues.length ? Math.min.apply(null, metricValues) : 0;
      var mMax = metricValues.length ? Math.max.apply(null, metricValues) : 1;
      var counts = mapCells.map(function (c) { return SU.toNumber(c.count) || 0; });
      var maxCount = counts.length ? Math.max.apply(null, counts) : 1;

      function metricColor(value) {
        if (value == null) return '#cbd5e1';
        var t = mMax > mMin ? (value - mMin) / (mMax - mMin) : 1;
        var idx = Math.max(0, Math.min(MAP_PALETTE.length - 1, Math.floor(t * MAP_PALETTE.length)));
        return MAP_PALETTE[idx];
      }

      function screenPoint(lat, lon) {
        if (!mapProj) return null;
        var p = mapProj.project(lat, lon);
        if (p[0] < -24 || p[0] > MAP_W + 24 || p[1] < -24 || p[1] > MAP_H + 24) return null;
        return p;
      }

      var children = [];
      children.push(h('rect', { key: 'bg', x: 0, y: 0, width: MAP_W, height: MAP_H, rx: 12, className: 'ws-map__bg' }));
      var grid = [];
      for (var gi = 1; gi < 6; gi += 1) {
        grid.push(h('line', { key: 'gv' + gi, x1: (MAP_W / 6) * gi, y1: 0, x2: (MAP_W / 6) * gi, y2: MAP_H, className: 'ws-map__grid' }));
        grid.push(h('line', { key: 'gh' + gi, x1: 0, y1: (MAP_H / 6) * gi, x2: MAP_W, y2: (MAP_H / 6) * gi, className: 'ws-map__grid' }));
      }
      children.push(h('g', { key: 'grid', 'aria-hidden': 'true' }, grid));

      if (mapProj) {
        var cellNodes = [];
        mapCells.forEach(function (cell, idx) {
          var lat = SU.toNumber(cell.lat);
          var lon = SU.toNumber(cell.lon);
          if (lat == null || lon == null) return;
          var p = screenPoint(lat, lon);
          if (!p) return;
          var count = SU.toNumber(cell.count) || 0;
          var r = 5 + 13 * Math.sqrt(maxCount > 0 ? count / maxCount : 0);
          var metricVal = SU.toNumber(cell[metric.key]);
          var fill = metricColor(metricVal);
          var tipParts = [];
          tipParts.push('H3-ячейка' + (cell.key ? ' ' + String(cell.key) : '') + ': ' + fmtCount(count) + ' ' + plural(count, 'объявление', 'объявления', 'объявлений'));
          if (cell.median_unit_price != null) tipParts.push('медианная цена за м²: ' + SU.fmtMoney(cell.median_unit_price));
          if (cell.median_price != null) tipParts.push('медианная цена: ' + SU.fmtMoney(cell.median_price));
          if (cell.p25_unit_price != null && cell.p75_unit_price != null) tipParts.push('p25–p75 за м²: ' + SU.fmtNum(cell.p25_unit_price, 0) + '–' + SU.fmtNum(cell.p75_unit_price, 0));
          var label = 'Ячейка H3: ' + fmtCount(count) + ' ' + plural(count, 'объявление', 'объявления', 'объявлений') + (cell.median_unit_price != null ? ', медианная цена за м² ' + SU.fmtMoney(cell.median_unit_price) : '') + '. Нажмите, чтобы выбрать область.';
          cellNodes.push(h('g', {
            key: 'cell-' + (cell.key || idx),
            className: 'ws-map__cell', 'data-ws-cell': cell.key || String(idx),
            tabIndex: 0, role: 'button',
            'aria-label': label,
            onMouseDown: function (event) { event.stopPropagation(); },
            onClick: function (event) { event.stopPropagation(); selectCell(cell); },
            onKeyDown: function (event) {
              if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); event.stopPropagation(); selectCell(cell); }
            }
          },
            h('circle', { cx: p[0], cy: p[1], r: r, fill: fill, stroke: '#ffffff', strokeWidth: 1.5, className: cx('ws-map__dot', metricVal == null && 'ws-map__dot--muted') }),
            r >= 11 ? h('text', { x: p[0], y: p[1], textAnchor: 'middle', dominantBaseline: 'central', className: 'ws-map__celltext', 'aria-hidden': 'true' }, String(count)) : null,
            h('title', null, tipParts.join('; '))
          ));
        });

        mapFallbackPoints.forEach(function (point, idx) {
          var p = screenPoint(point._lat, point._lon);
          if (!p) return;
          cellNodes.push(h('g', { key: 'point-' + (point._id || idx), className: 'ws-map__point', 'data-ws-map-point': point._id || String(idx) },
            h('circle', { cx: p[0], cy: p[1], r: 5.5, fill: '#2f62ad', stroke: '#ffffff', strokeWidth: 1.2 }),
            h('title', null, (point._address || point._title || 'Объект') + (point._price != null ? ' · ' + SU.fmtMoney(point._price, point.currency) : '') + (point._score != null ? ' · сходство ' + SU.fmtScorePct(point._score) : ''))
          ));
        });
        children.push(h('g', { key: 'cells', className: 'ws-map__cells' }, cellNodes));

        /* Markers: valuation object, approved comparables, selected hits. */
        var markerNodes = [];
        if (assetHasCoords) {
          var sp = screenPoint(assetInfo.lat, assetInfo.lon);
          if (sp) {
            markerNodes.push(h('g', { key: 'subject', className: 'ws-map__marker ws-map__marker--subject', 'data-ws-marker': 'subject' },
              h('circle', { cx: sp[0], cy: sp[1], r: 10, fill: '#ffffff', stroke: '#1e4a8f', strokeWidth: 3 }),
              h('line', { x1: sp[0] - 15, y1: sp[1], x2: sp[0] + 15, y2: sp[1], stroke: '#1e4a8f', strokeWidth: 2 }),
              h('line', { x1: sp[0], y1: sp[1] - 15, x2: sp[0], y2: sp[1] + 15, stroke: '#1e4a8f', strokeWidth: 2 }),
              h('title', null, 'Объект оценки: ' + (assetInfo.address || assetInfo.city || 'координаты объекта'))
            ));
          }
        } else if (SU.isNonEmpty(q.values.lat) && SU.isNonEmpty(q.values.lon) && SU.isNonEmpty(q.values.radius_km)) {
          var cp = screenPoint(SU.toNumber(q.values.lat), SU.toNumber(q.values.lon));
          if (cp) {
            markerNodes.push(h('g', { key: 'center', className: 'ws-map__marker ws-map__marker--center', 'data-ws-marker': 'center' },
              h('circle', { cx: cp[0], cy: cp[1], r: 7, fill: '#ffffff', stroke: '#1e4a8f', strokeWidth: 2.5 }),
              h('title', null, 'Центр поиска (радиус ' + SU.fmtNum(q.values.radius_km, 2) + ' км)')
            ));
          }
        }
        approvedMarkers.forEach(function (marker, idx) {
          var p = screenPoint(marker.lat, marker.lon);
          if (!p) return;
          markerNodes.push(h('g', { key: 'approved-' + idx, className: 'ws-map__marker ws-map__marker--approved', 'data-ws-marker': 'approved' },
            h('polygon', { points: (p[0]) + ',' + (p[1] - 9) + ' ' + (p[0] + 9) + ',' + p[1] + ' ' + p[0] + ',' + (p[1] + 9) + ' ' + (p[0] - 9) + ',' + p[1], fill: '#109a6a', stroke: '#ffffff', strokeWidth: 1.5 }),
            h('title', null, 'Утверждённый аналог: ' + marker.label)
          ));
        });
        selectedMarkers.forEach(function (marker, idx) {
          var p = screenPoint(marker.lat, marker.lon);
          if (!p) return;
          markerNodes.push(h('g', { key: 'selected-' + idx, className: 'ws-map__marker ws-map__marker--selected', 'data-ws-marker': 'selected' },
            h('circle', { cx: p[0], cy: p[1], r: 8, fill: 'none', stroke: '#c77a12', strokeWidth: 3 }),
            h('title', null, 'Выбранный объект: ' + (marker.entry.address || marker.entry.observation_id || 'объект'))
          ));
        });
        children.push(h('g', { key: 'markers', className: 'ws-map__markers' }, markerNodes));
      }

      if (mapDrag) {
        children.push(h('rect', {
          key: 'drag',
          x: Math.min(mapDrag.x0, mapDrag.x1), y: Math.min(mapDrag.y0, mapDrag.y1),
          width: Math.abs(mapDrag.x1 - mapDrag.x0), height: Math.abs(mapDrag.y1 - mapDrag.y0),
          className: 'ws-map__drag', 'data-ws-map-drag': 'true', rx: 4
        }));
      }

      return h('svg', {
        className: 'ws-map__svg', viewBox: '0 0 ' + MAP_W + ' ' + MAP_H, preserveAspectRatio: 'xMidYMid meet',
        role: 'group', 'aria-label': 'Схематичная карта: H3-ячейки, объект оценки, утверждённые и выбранные аналоги',
        onMouseDown: handleMapDown, onMouseMove: handleMapMove, onMouseUp: finishMapDrag, onMouseLeave: finishMapDrag,
        'data-ws-map-svg': 'true'
      }, children);
    }

    function renderMapMode() {
      var status = map.status;
      var cells = Array.isArray(mapCells) ? mapCells : [];
      var dataObj = mapData || {};
      var fallbackCount = mapFallbackPoints.length;
      var hasFilterBox = !!bboxActive;
      var canSearchArea = !!(mapSelection || bboxActive || (q.mapView && q.mapView.bbox));
      var resolution = dataObj.resolution != null ? String(dataObj.resolution) : null;
      var totalCells = dataObj.total_cells != null ? dataObj.total_cells : null;
      var totalCount = dataObj.total != null ? dataObj.total : null;
      var mapStatsText = '';
      if (status === 'ready' && !map.fallback) {
        mapStatsText = 'Разрешение H3: ' + (resolution != null ? 'r' + resolution : '—') +
          ' · ячеек: ' + cells.length + (totalCells != null ? ' из ' + fmtCount(totalCells) : '') +
          ' · объявлений: ' + (totalCount != null ? fmtCount(totalCount) : '—') +
          (dataObj.truncated ? ' · выборка обрезана лимитом ' + fmtCount(dataObj.limit || MAP_CELL_LIMIT) : '') +
          ' · масштаб: ' + mapZoom;
      } else if (status === 'ready' && map.fallback) {
        mapStatsText = 'Точечный режим (fallback): объектов с координатами ' + fallbackCount + ' из ' + mapFallbackItems.length + ' · масштаб: ' + mapZoom;
      }

      var top = h('div', { className: 'ws-maphead' },
        h('div', null,
          h('h2', { className: 'ws-section-title' }, 'Карта аналогов'),
          h('p', { className: 'ws-subnote small muted' }, 'Схематично: H3-агрегаты/координаты, не карта улиц. Цвет и размер ячеек — рыночные агрегаты; маркеры — объект оценки, утверждённые и выбранные аналоги. Протяните мышью по карте, чтобы выделить область (bbox).')
        ),
        h('div', { className: 'ws-mapcontrols', role: 'group', 'aria-label': 'Управление картой' },
          h(P.IconButton, { bordered: true, size: 'sm', 'aria-label': 'Уменьшить масштаб', title: 'Уменьшить масштаб (крупнее ячейки)', onClick: function () { changeZoom(-1); }, disabled: mapZoom <= 4, 'data-ws-map-action': 'zoom-out' }, h(P.Icon, { name: 'zoom-out', size: 16 })),
          h('span', { className: 'ws-mapcontrols__zoom small mono', 'data-ws-map-zoom': String(mapZoom) }, 'z' + mapZoom),
          h(P.IconButton, { bordered: true, size: 'sm', 'aria-label': 'Увеличить масштаб', title: 'Увеличить масштаб (детальнее ячейки)', onClick: function () { changeZoom(1); }, disabled: mapZoom >= 13, 'data-ws-map-action': 'zoom-in' }, h(P.Icon, { name: 'zoom-in', size: 16 })),
          h('span', { className: 'ws-mapcontrols__sep', 'aria-hidden': 'true' }),
          h(P.IconButton, { bordered: true, size: 'sm', 'aria-label': 'Сдвинуть карту на запад', title: 'Сдвинуть на запад', onClick: function () { panMap(-1, 0); }, 'data-ws-map-action': 'pan-west' }, h(P.Icon, { name: 'arrow-left', size: 15 })),
          h(P.IconButton, { bordered: true, size: 'sm', 'aria-label': 'Сдвинуть карту на север', title: 'Сдвинуть на север', onClick: function () { panMap(0, 1); }, 'data-ws-map-action': 'pan-north' }, h(P.Icon, { name: 'arrow-up', size: 15 })),
          h(P.IconButton, { bordered: true, size: 'sm', 'aria-label': 'Сдвинуть карту на юг', title: 'Сдвинуть на юг', onClick: function () { panMap(0, -1); }, 'data-ws-map-action': 'pan-south' }, h(P.Icon, { name: 'arrow-down', size: 15 })),
          h(P.IconButton, { bordered: true, size: 'sm', 'aria-label': 'Сдвинуть карту на восток', title: 'Сдвинуть на восток', onClick: function () { panMap(1, 0); }, 'data-ws-map-action': 'pan-east' }, h(P.Icon, { name: 'arrow-right', size: 15 })),
          h(P.Button, { size: 'sm', variant: 'ghost', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 14 }), onClick: function () { loadMap(qRef.current); }, 'data-ws-map-action': 'reload' }, 'Обновить карту')
        )
      );

      var banners = [];
      if (status === 'ready' && map.fallback) {
        banners.push(h(P.Banner, {
          key: 'fallback', tone: 'warning', title: 'Серверная карта недоступна — показаны точки из результатов поиска',
          actions: [h(P.Button, { key: 'retry', size: 'sm', variant: 'secondary', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 14 }), onClick: function () { loadMap(qRef.current); }, 'data-ws-map-action': 'retry-map' }, 'Повторить карту')]
        },
          (map.fallbackError ? API.errorText(map.fallbackError) + '. ' : '') +
          'Показаны объекты с координатами из обычного поиска: ' + fallbackCount + ' из ' + mapFallbackItems.length + '. H3-агрегаты и цвет по цене недоступны; выберите таблицу или карточки для полной выдачи.'
        ));
      }
      if (status === 'error') {
        banners.push(h(P.ProblemBanner, {
          key: 'err', error: map.error, title: 'Не удалось загрузить карту',
          description: map.fallbackError ? 'Резервный список точек тоже не загрузился: ' + API.errorText(map.fallbackError) : 'Проверьте гео-фильтры и повторите. Поиск в режимах «Карточки» и «Таблица» продолжает работать.',
          onRetry: function () { loadMap(qRef.current); },
          actions: [h(P.Button, { key: 'table', size: 'sm', variant: 'secondary', onClick: function () { changeMode('table'); } }, 'Открыть таблицей')]
        }));
      }
      if (status === 'hint') {
        banners.push(h(P.Card, { key: 'hint', className: 'ws-map-hint' },
          h(P.EmptyState, {
            icon: 'map-pin-off', title: 'Карте нужна география', text: map.hint || 'Задайте регион, город, район, радиус или bbox.',
            action: h(P.Button, { variant: 'primary', onClick: function () { focusFilter('region_code'); } }, 'Задать регион')
          })
        ));
      }

      var svg = null;
      if (mapProj && (cells.length || fallbackCount || approvedMarkers.length || selectedMarkers.length || assetHasCoords)) {
        svg = renderMapSvg();
      }

      var areaInfo = [];
      if (bboxActive) areaInfo.push(h('span', { key: 'fb', className: 'ws-map__areatext' }, h('strong', null, 'Активный bbox: '), SU.bboxToParam(bboxActive)));
      if (mapSelection) {
        areaInfo.push(h('span', { key: 'sel', className: 'ws-map__areatext', 'data-ws-map-selection': 'true' },
          h('strong', null, 'Выделено: '), mapSelection.label || 'область',
          h('button', { type: 'button', className: 'ock-btn ock-btn--link ws-linkbtn', onClick: function () { setMapSelection(null); } }, 'снять выделение')
        ));
      }

      var legend = null;
      if (status === 'ready' && !map.fallback && cells.length) {
        var metric = mapMetricInfo();
        var vals = cells.map(function (c) { return SU.toNumber(c[metric.key]); }).filter(function (v) { return v != null; });
        var lo = vals.length ? Math.min.apply(null, vals) : null;
        var hi = vals.length ? Math.max.apply(null, vals) : null;
        legend = h('div', { className: 'ws-map__legend', 'data-ws-map-legend': 'true' },
          h('div', { className: 'ws-map__legend-item' },
            h('span', { className: 'small muted' }, metric.title),
            h('span', { className: 'ws-map__legend-scale', style: { background: legendColor() }, 'aria-hidden': 'true' }),
            lo != null ? h('span', { className: 'small mono' }, metric.format(lo)) : null,
            hi != null ? h('span', { className: 'small muted' }, '—') : null,
            hi != null ? h('span', { className: 'small mono' }, metric.format(hi)) : null
          ),
          h('div', { className: 'ws-map__legend-item small muted' }, 'Размер круга — число объявлений в ячейке'),
          h('div', { className: 'ws-map__legend-item ws-map__legend-markers' },
            assetHasCoords
              ? h('span', { className: 'ws-legendmark ws-legendmark--subject' }, 'Объект оценки')
              : h('span', { className: 'small muted' }, 'Объект оценки: координаты не заданы — маркер не строится'),
            h('span', { className: 'ws-legendmark ws-legendmark--approved' }, 'Утверждённые аналоги: ' + approvedMarkers.length + (approvedWithoutCoords ? ' (без координат: ' + approvedWithoutCoords + ')' : '')),
            h('span', { className: 'ws-legendmark ws-legendmark--selected' }, 'Выбранные: ' + selectedMarkers.length)
          )
        );
      }

      var emptyOverlay = null;
      if (status === 'ready' && !map.fallback && !cells.length) {
        emptyOverlay = h(P.EmptyState, {
          icon: 'map', title: 'В этой области объектов нет',
          text: 'Увеличьте масштаб, сдвиньте карту или измените фильтры. Если область была выделена — сбросьте bbox.',
          action: h('div', { className: 'row', style: { gap: 8, flexWrap: 'wrap', justifyContent: 'center' } },
            bboxActive || mapSelection ? h(P.Button, { variant: 'secondary', size: 'sm', onClick: resetBBox, 'data-ws-map-action': 'clear-bbox' }, 'Сбросить область (bbox)') : null,
            h(P.Button, { variant: 'primary', size: 'sm', onClick: function () { changeMode('table'); } }, 'Открыть таблицей')
          )
        });
      }
      if (status === 'ready' && map.fallback && !fallbackCount) {
        emptyOverlay = h(P.EmptyState, {
          icon: 'map-pin-off', title: 'Нет объектов с координатами',
          text: 'Среди найденных объектов нет координат для точечного отображения. Откройте результаты таблицей или карточками.',
          action: h(P.Button, { variant: 'primary', size: 'sm', onClick: function () { changeMode('table'); } }, 'Открыть таблицей')
        });
      }
      var loading = (status === 'loading' || status === 'idle') && !(cells.length || fallbackCount);
      if (loading) {
        emptyOverlay = h('div', { className: 'ws-maploading', role: 'status', 'aria-live': 'polite' }, h(P.Spinner, { large: true }), h('span', null, 'Загружаем агрегаты карты…'));
      }

      return h('section', { className: 'ws-mapwrap', 'data-ws-map-mode': 'true', 'data-ws-map-fallback': map.fallback ? 'true' : 'false', 'aria-label': 'Схематичная карта аналогов' },
        top,
        banners,
        h('div', { className: 'ws-map__stats small muted', 'data-ws-map-stats': mapStatsText || '', 'aria-live': 'polite' }, mapStatsText || (status === 'loading' ? 'Загружаем карту…' : '')),
        areaInfo.length
          ? h('div', { className: 'ws-map__area' }, areaInfo,
              h('div', { className: 'ws-map__areaactions' },
                h(P.Button, {
                  size: 'sm', variant: 'secondary', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 14 }),
                  onClick: resetBBox, disabled: !(bboxActive || mapSelection), 'data-ws-map-action': 'clear-bbox'
                }, 'Сбросить область (bbox)'),
                h(P.Button, {
                  size: 'sm', variant: 'primary', iconLeft: h(P.Icon, { name: 'list', size: 14 }),
                  onClick: searchInArea, disabled: !canSearchArea, 'data-ws-map-action': 'search-area'
                }, 'Искать в этой области')
              )
            )
          : h('div', { className: 'ws-map__area ws-map__area--idle' },
              h('span', { className: 'small muted' }, 'Выделите область мышью на карте или нажмите на ячейку — затем «Искать в этой области» откроет таблицу с bbox-фильтром.'),
              h('div', { className: 'ws-map__areaactions' },
                h(P.Button, {
                  size: 'sm', variant: 'primary', iconLeft: h(P.Icon, { name: 'list', size: 14 }),
                  onClick: searchInArea, disabled: !canSearchArea, 'data-ws-map-action': 'search-area'
                }, 'Искать в этой области')
              )
            ),
        h('div', { className: 'ws-mapcanvas' }, svg, emptyOverlay, status === 'loading' && svg ? h('div', { className: 'ws-mapcanvas__loading small' }, h(P.Spinner, null), 'Обновляем карту…') : null),
        legend,
        h('p', { className: 'ws-map__note small muted' }, 'Подложка и улицы не загружаются: схема строится по H3-ячейкам из /market/search/map и координатам объектов. Контуры ячеек условны; bbox выделения приблизительный — для точного отбора используйте фильтры.')
      );
    }

    /* ---------------- render helpers: messages ---------------- */

    function renderNotice() {
      if (!notice) return null;
      return h('div', { className: 'ws-notice' },
        h(P.Banner, { tone: notice.tone || 'info', onDismiss: function () { setNotice(null); } }, notice.text)
      );
    }

    function renderActionError() {
      if (!actionError) return null;
      return h('div', { className: 'ws-notice' },
        h(P.ProblemBanner, {
          error: actionError.error,
          title: actionError.title || 'Не удалось выполнить действие',
          onRetry: actionError.retry || undefined,
          onDismiss: function () { setActionError(null); }
        })
      );
    }

    function renderCompsWarning() {
      if (compsState.status !== 'error') return null;
      return h('div', { className: 'ws-notice' },
        h(P.ProblemBanner, {
          error: compsState.error,
          title: 'Статусы аналогов не загрузились',
          description: 'Поиск и карта работают, но бейджи «предложен/утверждён» и кнопки добавления могут быть неполными. Повторите загрузку списка аналогов.',
          onRetry: function () { loadComps(false); }
        })
      );
    }

    function renderSearchMessages() {
      if (q.mode === 'map') return null;
      var out = [];
      if (search.status === 'ready' && search.localSort && search.note) {
        out.push(h('div', { key: 'sortnote', className: 'ws-note', 'data-ws-sort-note': 'local' },
          h(P.Icon, { name: 'info', size: 14 }), h('span', null, search.note)
        ));
      }
      if (search.status === 'ready' && search.data && search.data.truncated) {
        out.push(h('div', { key: 'truncated', className: 'ws-note ws-note--warn' },
          h(P.Icon, { name: 'triangle-alert', size: 14 }),
          h('span', null, 'Сервер ограничил выборку кандидатов (truncated = true). Уточните фильтры, чтобы получить полный результат.')
        ));
      }
      if (search.status === 'ready' && totalExact != null && totalLB) {
        out.push(h('div', { key: 'lb', className: 'ws-note' },
          h(P.Icon, { name: 'info', size: 14 }),
          h('span', null, 'Точное количество не подсчитано: показано не менее ' + fmtCount(totalExact) + ' аналогов (total_is_lower_bound).')
        ));
      }
      return out.length ? out : null;
    }

    function renderEmptyState() {
      return h('div', { className: 'ws-empty' },
        h(P.EmptyState, {
          icon: 'search-x', title: 'По выбранным фильтрам ничего не найдено',
          text: 'Попробуйте ослабить фильтры: расширьте диапазон площади или цены, уберите район/адрес или измените категорию. Тяжёлый запрос без фильтров не выполняется.',
          action: h('div', { className: 'row', style: { gap: 8, flexWrap: 'wrap', justifyContent: 'center' } },
            h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'filter', size: 15 }), onClick: relaxFilters, 'data-ws-action': 'relax' }, 'Ослабить фильтры'),
            h(P.Button, { variant: 'secondary', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }), onClick: resetToDefaults, 'data-ws-action': 'reset-empty' }, 'Вернуть параметры объекта')
          )
        })
      );
    }

    function renderManualState() {
      return h('div', { className: 'ws-empty' },
        h(P.EmptyState, {
          icon: 'list-filter', title: 'Задайте фильтры для поиска',
          text: 'Параметры объекта оценки не загружены, поэтому автоподбор не запускался. Выберите категорию, регион и (при необходимости) площадь — поиск применится автоматически или по кнопке «Применить».',
          action: h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'sliders-horizontal', size: 15 }), onClick: function () { focusFilter('region_code'); } }, 'К фильтрам')
        })
      );
    }

    function renderSearchMode() {
      if (search.status === 'error') {
        return h('div', { className: 'ws-results' },
          h(P.ProblemBanner, {
            error: search.error,
            title: 'Не удалось выполнить поиск',
            description: 'Проверьте фильтры и повторите запрос. Если ошибка повторяется — сообщите trace_id.',
            onRetry: function () { loadSearch(qRef.current); },
            actions: [h(P.Button, { key: 'reset', variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 14 }), onClick: resetToDefaults }, 'Сбросить фильтры')]
          })
        );
      }
      if (boot === 'manual' && search.status === 'idle' && !displayItems.length) {
        return renderManualState();
      }
      if ((search.status === 'idle' || search.status === 'loading') && !displayItems.length) {
        return h('div', { className: 'ws-results' },
          h('div', { className: 'ws-loading', role: 'status', 'aria-live': 'polite' }, h(P.Spinner, { large: true }), h('span', null, 'Ищем аналоги по локальной базе…'))
        );
      }
      if (search.status === 'ready' && !displayItems.length) {
        return renderEmptyState();
      }
      return q.mode === 'table' ? renderTable() : renderCards();
    }

    function renderApproveDialog() {
      if (!approveState) return null;
      var targets = approveState.targets || [];
      var bulk = targets.length > 1;
      var busy = !!approveState.busy;
      var error = approveState.error;
      return h(P.Modal, {
        open: true,
        title: bulk ? 'Утвердить аналогов: ' + targets.length : 'Утвердить аналог',
        subtitle: 'Снимок утверждённого аналога фиксируется и далее не меняется. Утверждение доступно пользователю с правом comparable.approve.',
        size: 'md',
        busy: busy,
        onClose: busy ? undefined : closeApprove,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: closeApprove, disabled: busy }, 'Отмена'),
          h(P.Button, {
            key: 'ok', variant: 'primary',
            iconLeft: h(P.Icon, { name: 'check', size: 15 }),
            onClick: confirmApprove, loading: busy,
            'data-ws-approve-confirm': 'true'
          }, error ? 'Повторить' : (bulk ? 'Утвердить (' + targets.length + ')' : 'Утвердить'))
        ]
      },
        h('div', { className: 'ws-approve', 'data-ws-approve-dialog': 'true' },
          error
            ? h(P.ProblemBanner, {
                error: error, title: 'Не удалось утвердить аналоги',
                description: 'Если данные проекта успели измениться, ревизия будет перечитана автоматически. Нажмите «Повторить» ещё раз.'
              })
            : null,
          h('ul', { className: 'ws-approve__list' },
            targets.slice(0, 8).map(function (t, idx) {
              return h('li', { key: t.compId + '-' + idx },
                h('span', { className: 'strong' }, t.label || 'Объект-аналог'),
                t.price ? h('span', { className: 'small muted' }, ' · ' + t.price) : null
              );
            }),
            targets.length > 8 ? h('li', { className: 'small muted' }, '…и ещё ' + (targets.length - 8)) : null
          ),
          h(P.Textarea, {
            id: 'ws-approve-reason', label: 'Обоснование выбора (необязательно)', rows: 3,
            value: approveState.reason || '',
            onChange: function (event) {
              var value = event.target.value;
              setApproveState(function (prev) { return prev ? Object.assign({}, prev, { reason: value }) : prev; });
            },
            maxLength: 2000,
            hint: 'Можно оставить пустым — сервер не требует обоснование для утверждения. Для одиночного аналога в карточке проекта обоснование можно указать позже.',
            'data-ws-approve-reason': 'true'
          })
        )
      );
    }

    /* ---------------- early guards (after all hooks) ---------------- */

    if (!projectId) {
      return h('div', { className: 'ws', 'data-ws-screen': 'true' },
        h(P.Card, null, h(P.EmptyState, { icon: 'file-question', title: 'Не указан проект', text: 'Откройте проект и перейдите на вкладку «Поиск аналогов».' }))
      );
    }

    if (boot === 'loading') {
      return h('div', { className: 'ws', 'data-ws-screen': 'true', 'data-ws-boot': 'loading' },
        h('div', { className: 'ws-head' },
          h('h1', { className: 'ws-title' }, 'Поиск аналогов'),
          h('p', { className: 'ws-subtitle muted' }, 'Готовим подбор: загружаем объект оценки и список уже выбранных аналогов…')
        ),
        h(P.Card, null,
          h('div', { className: 'ws-loading' }, h(P.Spinner, { large: true }), h('span', null, 'Загрузка параметров поиска…')),
          h('div', { style: { marginTop: 16 } }, h(P.SkeletonRows, { count: 4 }))
        )
      );
    }

    /* ---------------- render ---------------- */

    var head = h('div', { className: 'ws-head' },
      h('div', { className: 'ws-head__main' },
        h('h1', { className: 'ws-title' }, 'Поиск аналогов'),
        h('p', { className: 'ws-subtitle muted' }, 'Подбор объектов-аналогов по локальной базе рыночных наблюдений: фильтры, объяснимое сходство, три режима просмотра. Добавляйте подходящие объекты в аналоги проекта и утверждайте их здесь же.')
      ),
      h('div', { className: 'ws-head__badges' },
        subjectActive
          ? h(P.Badge, { tone: 'info', pill: true, title: 'Ранжирование по сходству с объектом оценки (subject)' }, 'Автоподбор по объекту оценки')
          : h(P.Badge, { tone: 'outline', pill: true }, 'Ручной подбор'),
        h(P.Badge, { tone: 'neutral', pill: true, title: 'Утверждено аналогов в проекте' }, 'Утверждено: ' + approvedAll.length + ' из ' + compsState.items.length)
      )
    );

    var isMap = q.mode === 'map';

    return h('div', { className: 'ws', 'data-ws-screen': 'true', 'data-ws-boot': boot, 'data-ws-mode-current': q.mode },
      head,
      renderAssetContext(),
      renderFilterCard(),
      renderResultBar(),
      renderSelectionBar(),
      (q.mode !== 'map')
        ? h('div', { className: 'ws-statusrow' },
            h('div', Object.assign({
              className: 'ws-count', role: 'status', 'aria-live': 'polite', 'data-ws-count': 'true'
            }, search.status === 'ready' ? { 'data-ws-total': String(totalDisplay), 'data-ws-total-kind': totalKind } : {}),
              search.status === 'loading'
                ? h(React.Fragment, null, h(P.Spinner, null), h('span', null, displayItems.length ? 'Обновляем результаты…' : 'Ищем аналоги…'))
                : search.status === 'error'
                  ? 'Поиск не выполнен'
                  : search.status === 'ready'
                    ? h('span', null, countText)
                    : 'Задайте фильтры'
            ),
            search.status === 'loading' && displayItems.length ? h(P.ProgressBar, { value: 55, showValue: false, ariaLabel: 'Обновляем результаты поиска', style: { maxWidth: 220 } }) : null
          )
        : null,
      renderNotice(),
      renderSearchMessages(),
      renderCompsWarning(),
      renderActionError(),
      isMap ? renderMapMode() : renderSearchMode(),
      approveState ? renderApproveDialog() : null,
      fallbackCard ? h(FallbackCardModal, { hit: fallbackCard, onClose: function () { setFallbackCard(null); } }) : null
    );
  }

  window.ProjectSearch = ProjectSearch;
})();
