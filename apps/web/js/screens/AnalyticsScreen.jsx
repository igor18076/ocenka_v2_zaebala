/* =====================================================================
   Market analytics v2 — screen orchestration.

   Six sections (overview / geo / trends / compare / liquidity / quality)
   over POST /api/v1/market/analytics/v2/*. State lives in the hash query
   so tabs and filters survive reload and browser Back/Forward.
   Attached as window.AnalyticsScreen.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var L = window.Layout;
  var Forms = window.Forms;
  var AppStore = window.AppStore;
  var U = window.U;
  var Core = window.AnalyticsCore;
  var Filters = window.AnalyticsFilters;
  var Sections = window.AnalyticsSections;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  function tabLabel(tab) {
    for (var i = 0; i < Core.TABS.length; i += 1) {
      if (Core.TABS[i].value === tab) return Core.TABS[i].label;
    }
    return 'Аналитика рынка';
  }

  /* ---- module-level response cache ----
     The app's hash router remounts the screen on every query change
     (RenderBoundary is keyed by route.href), so a component-local cache
     would be lost on tab/filter navigation. The cache is namespaced by
     user + active organization, bounded, and cleared by «Обновить».
     TTL is intentionally short (2 min) — the backend has its own 30–60 s
     cache and the user can always force a refresh. */
  var CACHE_TTL_MS = 120000;
  var metaCache = {};
  var depMetaCache = {};
  var dataCache = {};

  function cacheFresh(entry) {
    return !!(entry && (Date.now() - entry.at) < CACHE_TTL_MS);
  }

  function clearAnalyticsCaches() {
    metaCache = {};
    depMetaCache = {};
    dataCache = {};
  }

  function putDataCache(key, data) {
    dataCache[key] = { data: data, at: Date.now() };
    var keys = Object.keys(dataCache);
    if (keys.length > 48) {
      keys.sort(function (a, b) { return dataCache[a].at - dataCache[b].at; });
      var remove = keys.length - 32;
      for (var i = 0; i < remove; i += 1) delete dataCache[keys[i]];
    }
  }

  function AnalyticsScreen(props) {
    var route = props.route || {};
    var navigate = props.navigate;
    var query = route.query || {};
    var appState = AppStore.useAppStore();
    var canRead = AppStore.can('market.read');
    Forms.useTitle('Аналитика рынка');

    /* ---- URL state ---- */
    var view = Core.parseView(query);
    var committed = view.filters;
    var committedKey = JSON.stringify(committed);
    var tab = view.tab;
    var tabName = tabLabel(tab);
    var meState = appState && appState.me ? appState.me : null;
    var cacheNs = (meState && meState.user && meState.user.id ? meState.user.id : 'anon') + '|' +
      (meState && meState.active_organization && meState.active_organization.id ? meState.active_organization.id : 'org');

    var draftState = React.useState(function () { return Object.assign({}, committed); });
    var draft = draftState[0];
    var setDraft = draftState[1];

    React.useEffect(function () {
      setDraft(function (previous) {
        return JSON.stringify(previous) === committedKey ? previous : Object.assign({}, committed);
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [committedKey]);

    /* ---- refs ---- */
    var exportAbortRef = React.useRef(null);

    /* ---- meta (option lists + dates) ---- */
    var metaState = React.useState(null);
    var meta = metaState[0];
    var setMeta = metaState[1];
    var metaErrorState = React.useState(null);
    var metaError = metaErrorState[0];
    var setMetaError = metaErrorState[1];
    var metaReadyState = React.useState(false);
    var metaReady = metaReadyState[0];
    var setMetaReady = metaReadyState[1];
    var metaTickState = React.useState(0);
    var metaTick = metaTickState[0];
    var setMetaTick = metaTickState[1];

    React.useEffect(function () {
      if (!canRead) {
        setMetaReady(true);
        return undefined;
      }
      var cacheKey = cacheNs + '|meta';
      var cachedEntry = metaCache[cacheKey];
      if (cacheFresh(cachedEntry)) {
        setMeta(cachedEntry.data);
        setMetaError(null);
        setMetaReady(true);
        return undefined;
      }
      var controller = new AbortController();
      var alive = true;
      setMetaReady(false);
      setMetaError(null);
      API.post(Core.API_PREFIX + '/meta', Core.buildMetaRequest('', ''), {
        signal: controller.signal,
        timeoutMs: 30000
      })
        .then(function (result) {
          if (!alive) return;
          metaCache[cacheKey] = { data: result || null, at: Date.now() };
          setMeta(result || null);
        })
        .catch(function (error) {
          if (!alive || API.isAbort(error)) return;
          setMeta(null);
          setMetaError(error);
        })
        .then(function () {
          if (!alive) return;
          setMetaReady(true);
        });
      return function () {
        alive = false;
        controller.abort();
      };
    }, [canRead, metaTick, cacheNs]);

    /* ---- dependent city/district options (meta supports region_code/city) ---- */
    var depKey = String(draft.region_code || '') + '|' + String(draft.city || '');
    var depStateResult = React.useState({ key: '', data: null, loading: false, error: null });
    var depState = depStateResult[0];
    var setDepState = depStateResult[1];
    var regionCitiesState = React.useState({ key: '', data: null });
    var regionCities = regionCitiesState[0];
    var setRegionCities = regionCitiesState[1];

    /* Region-level meta keeps the full city list available while a city is
       selected; the region+city request below only narrows districts. */
    React.useEffect(function () {
      if (!canRead || !metaReady || !draft.region_code || !draft.city) {
        setRegionCities(function (previous) {
          return previous.key === '' && previous.data === null ? previous : { key: '', data: null };
        });
        return undefined;
      }
      var cacheKey = cacheNs + '|dep|' + draft.region_code + '|';
      var cachedEntry = depMetaCache[cacheKey];
      if (cacheFresh(cachedEntry)) {
        setRegionCities({ key: draft.region_code, data: cachedEntry.data });
        return undefined;
      }
      var controller = new AbortController();
      var alive = true;
      API.post(Core.API_PREFIX + '/meta', Core.buildMetaRequest(draft.region_code, ''), {
        signal: controller.signal,
        timeoutMs: 20000
      })
        .then(function (result) {
          if (!alive) return;
          depMetaCache[cacheKey] = { data: result, at: Date.now() };
          setRegionCities({ key: draft.region_code, data: result });
        })
        .catch(function () {
          if (!alive) return;
          setRegionCities({ key: draft.region_code, data: null });
        });
      return function () {
        alive = false;
        controller.abort();
      };
    }, [canRead, metaReady, draft.region_code, draft.city, metaTick, cacheNs]);

    React.useEffect(function () {
      if (!canRead || !metaReady) return undefined;
      if (!draft.region_code && !draft.city) {
        setDepState(function (previous) {
          if (previous.key === depKey && previous.data === meta && !previous.loading && !previous.error) return previous;
          return { key: depKey, data: meta, loading: false, error: null };
        });
        return undefined;
      }
      var cacheKey = cacheNs + '|dep|' + depKey;
      var cachedEntry = depMetaCache[cacheKey];
      if (cacheFresh(cachedEntry)) {
        setDepState({ key: depKey, data: cachedEntry.data, loading: false, error: null });
        return undefined;
      }
      var controller = new AbortController();
      var alive = true;
      setDepState(function (previous) {
        return { key: depKey, data: previous.key === depKey ? previous.data : null, loading: true, error: null };
      });
      var timer = window.setTimeout(function () {
        API.post(Core.API_PREFIX + '/meta', Core.buildMetaRequest(draft.region_code, draft.city), {
          signal: controller.signal,
          timeoutMs: 20000
        })
          .then(function (result) {
            if (!alive) return;
            depMetaCache[cacheKey] = { data: result, at: Date.now() };
            setDepState({ key: depKey, data: result, loading: false, error: null });
          })
          .catch(function (error) {
            if (!alive || API.isAbort(error)) return;
            setDepState({ key: depKey, data: null, loading: false, error: error });
          });
      }, 180);
      return function () {
        alive = false;
        window.clearTimeout(timer);
        controller.abort();
      };
    }, [canRead, metaReady, draft.region_code, draft.city, metaTick, depKey, meta, cacheNs]);

    /* ---- compare config + page ---- */
    var compareBaseObj = Core.compareBase(committed, meta, view);
    var compareSig = compareBaseObj ? JSON.stringify(compareBaseObj) : '';
    var comparePageState = React.useState({ sig: '', page: 1 });
    var comparePage = comparePageState[0];
    var setComparePage = comparePageState[1];
    var effectiveComparePage = compareSig && comparePage.sig === compareSig ? Math.max(1, Number(comparePage.page) || 1) : 1;

    React.useEffect(function () {
      setComparePage(function (previous) {
        if (previous.sig === compareSig && previous.page === 1) return previous;
        return { sig: compareSig, page: 1 };
      });
    }, [compareSig]);

    var comparePagingState = React.useState(null);
    var comparePaging = comparePagingState[0];
    var setComparePaging = comparePagingState[1];

    /* ---- request plan + data (cache + abort) ---- */
    var requestPlan = Core.buildTabRequest(tab, committed, meta, view, { page: effectiveComparePage });
    var compareIdle = tab === 'compare' && view.compareMode === 'territories' && view.compareTerritories.length === 0;
    var requestKey;
    if (!canRead) requestKey = 'noaccess';
    else if (!metaReady) requestKey = 'wait';
    else if (requestPlan.skip) requestKey = 'skip|' + tab + '|' + committedKey + '|' + JSON.stringify(view.compareTerritories || []);
    else requestKey = tab + '|' + JSON.stringify(requestPlan.body);

    var dataStateResult = React.useState({ key: '', data: null, error: null, loading: true });
    var dataState = dataStateResult[0];
    var setDataState = dataStateResult[1];
    var dataTickState = React.useState(0);
    var dataTick = dataTickState[0];
    var setDataTick = dataTickState[1];
    var dataStateKey = cacheNs + '|' + requestKey;

    React.useEffect(function () {
      if (!canRead || !metaReady) return undefined;
      if (requestPlan.skip) {
        setDataState({ key: dataStateKey, data: null, error: null, loading: false });
        return undefined;
      }
      var cacheKey = 'data|' + dataStateKey;
      var cachedEntry = dataCache[cacheKey];
      if (cacheFresh(cachedEntry)) {
        var cachedData = cachedEntry.data;
        setDataState(function (previous) {
          if (previous.key === dataStateKey && previous.data === cachedData && !previous.loading && !previous.error) return previous;
          return { key: dataStateKey, data: cachedData, error: null, loading: false };
        });
        return undefined;
      }
      var controller = new AbortController();
      var alive = true;
      setDataState({ key: dataStateKey, data: null, error: null, loading: true });
      API.post(Core.API_PREFIX + '/' + requestPlan.endpoint, requestPlan.body, {
        signal: controller.signal,
        timeoutMs: 60000
      })
        .then(function (result) {
          if (!alive) return;
          putDataCache(cacheKey, result);
          setDataState({ key: dataStateKey, data: result, error: null, loading: false });
        })
        .catch(function (error) {
          if (!alive || API.isAbort(error)) return;
          setDataState({ key: dataStateKey, data: null, error: error, loading: false });
        });
      return function () {
        alive = false;
        controller.abort();
      };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [canRead, metaReady, dataStateKey, dataTick]);

    var dataSettled = dataState.key === dataStateKey;
    var loading = !metaReady || !dataSettled ? true : !!dataState.loading;
    var data = dataSettled ? dataState.data : null;
    var dataError = dataSettled ? dataState.error : null;

    /* Remember paging metadata across compare pages (also for servers that
       only return total/has_more on page 1 or only has_more on later pages). */
    React.useEffect(function () {
      if (tab !== 'compare' || view.compareMode !== 'group' || !data || requestPlan.skip) return;
      var info = Core.comparePaging(data);
      setComparePaging(function (previous) {
        var prevSame = !!(previous && previous.sig === compareSig);
        if (!info.server && !prevSame) return previous;
        var total = info.total !== null ? info.total : (prevSame ? previous.total : null);
        var hasMore;
        if (info.hasMore !== null) hasMore = info.hasMore;
        else if (total !== null) hasMore = effectiveComparePage * Core.PAGE_SIZE < total;
        else hasMore = prevSame ? previous.hasMore : false;
        if (prevSame && previous.total === total && previous.hasMore === hasMore) return previous;
        return { sig: compareSig, total: total, hasMore: hasMore };
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [tab, view.compareMode, compareSig, data, effectiveComparePage, requestPlan.skip]);

    /* ---- export abort on unmount ---- */
    React.useEffect(function () {
      return function () {
        if (exportAbortRef.current) {
          try { exportAbortRef.current.abort(); } catch (error) { /* ignore */ }
          exportAbortRef.current = null;
        }
      };
    }, []);

    /* ---- export ---- */
    var exportingState = React.useState(false);
    var exporting = exportingState[0];
    var setExporting = exportingState[1];
    var exportErrorState = React.useState(null);
    var exportError = exportErrorState[0];
    var setExportError = exportErrorState[1];

    /* ---- actions ---- */
    function go(hash) {
      if (typeof navigate === 'function') navigate(hash);
      else window.location.hash = '#' + hash;
    }

    function commitView(patch) {
      var p = patch || {};
      var next = {
        tab: p.tab != null ? p.tab : view.tab,
        filters: p.filters != null ? p.filters : draft,
        granularity: p.granularity != null ? p.granularity : view.granularity,
        metric: p.metric != null ? p.metric : view.metric,
        geoZoom: p.geoZoom != null ? p.geoZoom : view.geoZoom,
        geoBbox: Object.prototype.hasOwnProperty.call(p, 'geoBbox') ? p.geoBbox : view.geoBbox,
        compareMode: p.compareMode != null ? p.compareMode : view.compareMode,
        compareGroup: p.compareGroup != null ? p.compareGroup : view.compareGroup,
        compareTerritories: p.compareTerritories != null ? p.compareTerritories : view.compareTerritories
      };
      go(Core.buildHash(next));
    }

    function handleFieldChange(field, value) {
      setDraft(function (previous) {
        var next = Object.assign({}, previous);
        next[field] = value;
        if (field === 'region_code') {
          next.city = '';
          next.district = '';
        } else if (field === 'city') {
          next.district = '';
        }
        return next;
      });
    }

    function handleApply() {
      commitView({ filters: Object.assign({}, draft) });
    }

    function handleReset() {
      var defaults = Object.assign({}, Core.DEFAULT_FILTERS);
      setDraft(defaults);
      commitView({ filters: defaults });
    }

    function handleTabChange(nextTab) {
      if (nextTab === view.tab) return;
      commitView({ tab: nextTab });
    }

    function handleGranularity(value) {
      if (value === view.granularity) return;
      commitView({ granularity: value });
    }

    function handleMetric(value) {
      if (value === view.metric) return;
      commitView({ metric: value });
    }

    function handleGeoZoom(value) {
      var zoom = Core.normalizeZoom(value);
      if (zoom === view.geoZoom) return;
      commitView({ geoZoom: zoom });
    }

    function handleGeoBbox(value) {
      var bbox = value ? Core.cleanBbox(value) : null;
      var current = Core.formatBboxParam(view.geoBbox);
      var next = Core.formatBboxParam(bbox);
      if (current === next) return;
      commitView({ geoBbox: bbox });
    }

    function handleCompareViewChange(patch) {
      commitView(patch || {});
    }

    function handleComparePage(nextPage) {
      var next = Math.max(1, Number(nextPage) || 1);
      setComparePage({ sig: compareSig, page: next });
    }

    function retryMeta() {
      setMetaError(null);
      setMetaReady(false);
      setMetaTick(function (value) { return value + 1; });
    }

    function retryData() {
      setDataTick(function (value) { return value + 1; });
    }

    function refreshAll() {
      clearAnalyticsCaches();
      setMetaReady(false);
      setMetaError(null);
      setExportError(null);
      setMetaTick(function (value) { return value + 1; });
      setDataTick(function (value) { return value + 1; });
    }

    function downloadCSV() {
      if (exporting || !metaReady) return;
      if (tab === 'compare' && view.compareMode === 'territories' && view.compareTerritories.length === 0) return;
      if (exportAbortRef.current) {
        try { exportAbortRef.current.abort(); } catch (error) { /* ignore */ }
      }
      var controller = new AbortController();
      exportAbortRef.current = controller;
      setExportError(null);
      setExporting(true);

      var exportTab = view.tab;
      var exportBody = Core.buildExportBody(exportTab, committed, meta, view);
      var payload = Object.assign({ kind: exportTab }, exportBody || {});
      var path = Core.API_PREFIX + '/export';
      var filename = 'market-analytics-' + exportTab + '.csv';

      fetch(API.buildUrl(path), {
        method: 'POST',
        credentials: 'same-origin',
        cache: 'no-store',
        headers: { 'Content-Type': 'application/json', Accept: 'text/csv' },
        body: JSON.stringify(payload),
        signal: controller.signal
      })
        .then(function (response) {
          if (!response.ok) {
            return response.text().then(function (text) {
              var problem = null;
              try { problem = JSON.parse(text); } catch (error) { problem = null; }
              if (!problem || typeof problem !== 'object') {
                problem = {
                  title: 'Не удалось скачать CSV',
                  message: 'Сервер вернул ошибку ' + response.status + '. Попробуйте повторить экспорт.',
                  status: response.status,
                  code: 'export_failed'
                };
              }
              if (!problem.status) problem.status = response.status;
              throw new API.ApiError(problem, { status: response.status, method: 'POST', path: path });
            });
          }
          var contentType = (response.headers.get('content-type') || '').toLowerCase();
          if (contentType.indexOf('json') !== -1) {
            return response.text().then(function (text) {
              var problem = null;
              try { problem = JSON.parse(text); } catch (error) { problem = null; }
              if (!problem || typeof problem !== 'object') problem = { title: 'Не удалось скачать CSV', message: 'Сервер вернул JSON вместо CSV.' };
              throw new API.ApiError(problem, { status: response.status, method: 'POST', path: path });
            });
          }
          return response.blob();
        })
        .then(function (blob) {
          if (controller.signal.aborted) return;
          if (!blob || !blob.size) throw new Error('Сервер вернул пустой CSV-файл.');
          U.downloadBlob(blob, filename);
          if (window.Toast && typeof window.Toast.push === 'function') {
            window.Toast.push('CSV сохранён: ' + filename, { tone: 'success' });
          }
        })
        .catch(function (error) {
          if (controller.signal.aborted || API.isAbort(error)) return;
          setExportError(error);
        })
        .then(function () {
          if (exportAbortRef.current !== controller) return;
          exportAbortRef.current = null;
          if (!controller.signal.aborted) setExporting(false);
        });
    }

    /* ---- no access ---- */
    if (!canRead) {
      return h('div', { className: 'page analytics-v2' },
        h(L.PageHead, { title: 'Аналитика рынка', subtitle: 'Рыночные наблюдения по объявлениям: цены предложения, динамика и качество данных.' }),
        h(P.EmptyState, {
          icon: 'shield-check',
          title: 'Нет доступа к рыночным данным',
          text: 'Для раздела аналитики требуется разрешение market.read.'
        })
      );
    }

    /* ---- derived compare paging / strips ---- */
    var dataPaging = data ? Core.comparePaging(data) : null;
    var storedPaging = comparePaging && comparePaging.sig === compareSig ? comparePaging : null;
    var compareServerPaging = tab === 'compare' && view.compareMode === 'group' && !requestPlan.skip &&
      !!((dataPaging && dataPaging.server) || storedPaging);
    var compareTotal = dataPaging && dataPaging.total !== null ? dataPaging.total : (storedPaging ? storedPaging.total : null);
    var compareHasMore;
    if (dataPaging && dataPaging.hasMore !== null) compareHasMore = dataPaging.hasMore;
    else if (compareTotal !== null) compareHasMore = effectiveComparePage * Core.PAGE_SIZE < compareTotal;
    else compareHasMore = storedPaging ? storedPaging.hasMore : false;
    var comparePageCount = compareTotal !== null ? Math.max(1, Math.ceil(compareTotal / Core.PAGE_SIZE)) : null;
    var comparePagination = compareServerPaging ? {
      page: effectiveComparePage,
      pageSize: Core.PAGE_SIZE,
      total: compareTotal,
      pageCount: comparePageCount,
      hasMore: compareHasMore,
      onPageChange: handleComparePage
    } : null;

    var latestObservedData = data && data.coverage && data.coverage.latest_observed_at
      ? data.coverage.latest_observed_at
      : (data && (data.latest_observed_at || data.last_observed_at)) || null;
    var actualityData = data ? {
      coverage: data.coverage || null,
      mart_rebuilt_at: data.mart_rebuilt_at || null,
      latest_rebuilt_at: data.latest_rebuilt_at || null,
      latest_observed_at: latestObservedData,
      last_observed_at: data.last_observed_at || null,
      algorithm_version: data.algorithm_version || null,
      backfill: data.backfill || null,
      warnings: data.warnings || null
    } : null;

    var structuralMixed = !Core.isComparableFilters(committed);
    var serverBlocked = !!(data && data.comparable === false);
    var showMixed = ['overview', 'geo', 'trends', 'compare'].indexOf(tab) !== -1 && (structuralMixed || serverBlocked);

    var dirty = JSON.stringify(draft) !== committedKey;
    var compareIdleNow = tab === 'compare' && view.compareMode === 'territories' && view.compareTerritories.length === 0;
    var exportDisabled = exporting || !metaReady || compareIdleNow;
    var exportTitle = exporting
      ? 'Экспорт выполняется…'
      : !metaReady
        ? 'Дождитесь загрузки метаданных'
        : compareIdleNow
          ? 'Добавьте территории для сравнения'
          : 'Скачать CSV текущего подраздела (с теми же фильтрами)';

    var refreshButton = h(P.Button, {
      key: 'refresh',
      id: 'analytics-refresh',
      variant: 'ghost',
      iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }),
      loading: loading,
      title: 'Перечитать метаданные и данные раздела',
      onClick: refreshAll
    }, 'Обновить');

    var csvButton = h(P.Button, {
      key: 'csv',
      id: 'analytics-export-csv',
      variant: 'secondary',
      iconLeft: h(P.Icon, { name: 'download', size: 16 }),
      loading: exporting,
      disabled: exportDisabled,
      title: exportTitle,
      onClick: downloadCSV
    }, 'Скачать CSV');

    var header = h(L.PageHead, {
      title: 'Аналитика рынка',
      subtitle: 'Рыночные наблюдения по объявлениям: цены предложения, динамика, геоаналитика, ликвидность и качество данных. Это не цены совершённых сделок.',
      actions: [refreshButton, csvButton]
    });

    var topNotices = [];
    if (exportError) {
      topNotices.push(h(P.ProblemBanner, {
        key: 'export-error',
        error: exportError,
        title: 'Не удалось скачать CSV',
        description: 'Файл не сформирован. Проверьте доступность API и повторите экспорт.',
        onRetry: downloadCSV,
        onDismiss: function () { setExportError(null); }
      }));
    }
    if (metaError) {
      topNotices.push(h(P.ProblemBanner, {
        key: 'meta-error',
        error: metaError,
        title: 'Не удалось загрузить справочники фильтров',
        description: 'Используются резервные значения; часть опций и дат может быть недоступна. Данные раздела загружаются независимо.',
        onRetry: retryMeta
      }));
    }
    topNotices.push(h(Filters.BackfillNotice, { key: 'backfill', meta: meta, data: actualityData }));

    var panelChildren = [];
    if (showMixed) {
      panelChildren.push(h(Filters.MixedNotice, {
        key: 'mixed',
        structural: structuralMixed,
        serverBlocked: serverBlocked && !structuralMixed
      }));
    }
    panelChildren.push(h('div', {
      key: 'live',
      className: 'visually-hidden',
      role: 'status',
      'aria-live': 'polite',
      'aria-atomic': 'true'
    }, loading ? '' : dataError ? '' : data ? ('Раздел «' + tabName + '» загружен.' + (data.generated_at ? ' Сформировано ' + Core.fmtDateTime(data.generated_at) + '.' : '')) : ''));

    var commonProps = {
      data: data || {},
      meta: meta,
      filters: committed,
      view: view,
      onReset: handleReset
    };

    var sectionNode = null;
    if (dataError) {
      sectionNode = h(P.ProblemBanner, {
        error: dataError,
        title: 'Не удалось загрузить раздел «' + tabName + '»',
        description: 'Проверьте доступность API и повторите запрос. Уже загруженные метаданные и фильтры сохранены.',
        onRetry: retryData
      });
    } else if (loading) {
      sectionNode = h('div', { className: 'ock-card an-loading-card' },
        h('div', { className: 'an-loading' }, h(P.LoadingBlock, { label: 'Загружаем данные раздела «' + tabName + '»…' }))
      );
    } else if (compareIdleNow) {
      sectionNode = h(Sections.CompareSection, Object.assign({}, commonProps, {
        idle: true,
        pagination: null,
        onViewChange: handleCompareViewChange
      }));
    } else if (!data) {
      sectionNode = h(EmptyPanel, {
        icon: 'inbox',
        title: 'Нет данных',
        text: 'Сервер не вернул данные для выбранного подраздела.',
        onReset: handleReset
      });
    } else if (tab === 'overview') {
      sectionNode = h(Sections.OverviewSection, commonProps);
    } else if (tab === 'geo') {
      sectionNode = h(Sections.GeoSection, Object.assign({}, commonProps, {
        onGeoZoom: handleGeoZoom,
        onGeoBbox: handleGeoBbox
      }));
    } else if (tab === 'trends') {
      sectionNode = h(Sections.TrendsSection, Object.assign({}, commonProps, {
        onGranularity: handleGranularity,
        onMetric: handleMetric
      }));
    } else if (tab === 'compare') {
      sectionNode = h(Sections.CompareSection, Object.assign({}, commonProps, {
        idle: false,
        pagination: comparePagination,
        onViewChange: handleCompareViewChange
      }));
    } else if (tab === 'liquidity') {
      sectionNode = h(Sections.LiquiditySection, commonProps);
    } else if (tab === 'quality') {
      sectionNode = h(Sections.QualitySection, commonProps);
    }

    return h('div', { className: 'page analytics-v2' },
      header,
      h('div', { className: 'an-actuality-wrap' }, h(Filters.ActualityStrip, { meta: meta, data: actualityData })),
      topNotices.length ? h('div', { className: 'an-top-notices' }, topNotices) : null,
      h(Filters.AnalyticsTabs, { tab: tab, onChange: handleTabChange }),
      h(Filters.Filters, {
        draft: draft,
        committed: committed,
        onChange: handleFieldChange,
        onApply: handleApply,
        onReset: handleReset,
        meta: meta,
        dependentMeta: depState.key === depKey ? depState.data : null,
        dependentIsCurrent: depState.key === depKey,
        cityMeta: draft.region_code && draft.city
          ? (regionCities.key === draft.region_code ? regionCities.data : null)
          : (depState.key === depKey ? depState.data : null),
        depLoading: depState.key === depKey && depState.loading,
        dirty: dirty
      }),
      h(Filters.Methodology, null),
      h('div', {
        id: 'analytics-panel',
        className: 'an-panel',
        role: 'tabpanel',
        'aria-labelledby': 'analytics-tab-' + tab,
        'data-analytics-section': tab,
        tabIndex: 0,
        'aria-busy': loading ? 'true' : 'false'
      }, panelChildren, sectionNode)
    );
  }

  window.AnalyticsScreen = AnalyticsScreen;
})();
