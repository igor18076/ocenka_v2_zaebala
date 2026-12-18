/* =====================================================================
   Calculation tab: chosen method + parameters (shared with «Методики»),
   debounced readiness gate, run (202 + job), transparent steps, used
   comparables, approaches, approval, revision-aware history.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var Jobs = window.Jobs;
  var AppStore = window.AppStore;
  var MC = window.MethodsCommon;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Result rendering helpers                                           */
  /* ------------------------------------------------------------------ */

  var STEP_KNOWN_KEYS = [
    'step_no', 'stepNo', 'code', 'label', 'name', 'description', 'formula', 'expression',
    'inputs', 'output', 'result', 'value', 'unit', 'units', 'currency', 'note'
  ];

  var INTERMEDIATE_LABELS = {
    subject_area_m2: 'Площадь объекта, м²',
    weight_sum: 'Сумма весов',
    weighted_sum: 'Взвешенная сумма, ₽·%',
    weighted_price_per_m2: 'Взвешенная цена 1 м², ₽/м²',
    rows_used: 'Использовано строк',
    rows_excluded: 'Исключено строк',
    n: 'N — базовый показатель НЦС',
    m: 'M — мощность объекта',
    n_times_m: 'N × M',
    coefficients: 'Произведение коэффициентов',
    base_with_coefficients: 'База с коэффициентами',
    with_extra: 'С учётом дополнительных затрат (zd)',
    indexed: 'Проиндексировано (k_ind)',
    vat_amount: 'Сумма НДС',
    vat_pct: 'НДС, %',
    k_per: 'Коэффициент k_per',
    k_reg: 'Коэффициент k_reg',
    k_zon: 'Коэффициент k_zon',
    k_seis: 'Коэффициент k_seis',
    k_f: 'Коэффициент k_f',
    k_ind: 'Индекс-дефлятор k_ind',
    zd: 'Дополнительные затраты zd, ₽',
    pgi: 'Потенциальный валовой доход (PGI), ₽',
    noi: 'Чистый операционный доход (NOI), ₽',
    vacancy_factor: 'Коэффициент недозагрузки',
    opex_factor: 'Коэффициент операционных расходов',
    rent_analog_rate: 'Ставка по арендным аналогам, ₽/м²/мес'
  };

  function isNumericLike(value) {
    if (value == null || value === '') return false;
    if (typeof value === 'number') return isFinite(value);
    return /^-?\d+(\.\d+)?$/.test(String(value).trim());
  }

  function formatNumberValue(value, maxDigits) {
    if (value == null || value === '') return '—';
    if (isNumericLike(value)) return U.fmtNumber(value, maxDigits == null ? 6 : maxDigits);
    return String(value);
  }

  function intermediateLabel(key) {
    if (INTERMEDIATE_LABELS[key]) return INTERMEDIATE_LABELS[key];
    var comp = /^component\.(.+)$/.exec(key);
    if (comp) return 'Стоимость подхода: ' + MC.approachLabel(comp[1]);
    return U.humanizeKey(key);
  }

  function StepRow(props) {
    var step = props.step || {};
    var index = props.index || 0;
    var number = step.step_no != null ? step.step_no : (step.stepNo != null ? step.stepNo : index + 1);
    var title = step.label || step.name || '';
    var description = step.description || '';
    var formula = step.formula || step.expression || (!title ? description : '');
    var code = step.code || '';
    var inputs = step.inputs;
    var output = step.output != null ? step.output : (step.result != null ? step.result : step.value);
    var units = step.unit || step.units || (step.currency ? step.currency : '');
    var note = step.note || '';
    var extra = Object.keys(step).filter(function (key) { return STEP_KNOWN_KEYS.indexOf(key) === -1; });

    return h(
      'tr',
      null,
      h('td', { className: 'mono' }, String(number)),
      h(
        'td',
        { className: 'wm-step__main' },
        title ? h('div', { className: 'wm-step__label' }, String(title)) : null,
        code ? h('div', { className: 'wm-step__code mono muted' }, String(code)) : null,
        formula ? h('div', { className: 'wm-step__formula' }, String(formula)) : null,
        note ? h('div', { className: 'wm-step__note small muted' }, String(note)) : null,
        extra.length
          ? h(
              'details',
              { className: 'wm-step__extra' },
              h('summary', { className: 'small muted' }, 'Дополнительные поля'),
              h(
                'div',
                { className: 'score-explanation', style: { marginTop: 4 } },
                extra.map(function (key) {
                  return h('span', { key: key, className: 'score-explanation__item' }, U.humanizeKey(key) + ': ' + U.valueSummary(step[key]));
                })
              )
            )
          : null
      ),
      h(
        'td',
        { className: 'wm-step__inputs' },
        inputs == null
          ? h('span', { className: 'muted' }, '—')
          : typeof inputs === 'object' && !Array.isArray(inputs)
            ? h(
                'div',
                { className: 'score-explanation' },
                U.objectEntries(inputs).map(function (entry) {
                  var text = entry.value != null && typeof entry.value === 'object' ? U.asText(entry.value) : U.valueSummary(entry.value);
                  return h('span', { key: entry.key, className: 'score-explanation__item' }, entry.label + ': ' + text);
                })
              )
            : h('span', null, Array.isArray(inputs) ? inputs.map(U.valueSummary).join(', ') : String(inputs))
      ),
      h(
        'td',
        { className: 'mono', style: { textAlign: 'right', whiteSpace: 'nowrap' } },
        output == null ? '—' : isNumericLike(output) ? U.fmtNumber(output, 6) : U.valueSummary(output)
      ),
      h('td', { className: 'mono' }, units || '—')
    );
  }

  function ApproachCard(props) {
    var approach = props.approach || {};
    var titleSource = approach.name || approach.key || approach.approach || approach.method || approach.method_code || approach.code || '';
    var title = MC.approachLabel(titleSource) || 'Подход';
    var applied = approach.applied;
    var weight = approach.weight != null ? approach.weight : approach.share;
    var share = approach.weight_share_pct != null ? approach.weight_share_pct : null;
    var value = approach.value != null ? approach.value : approach.result;
    var note = approach.note || approach.comment || approach.rationale;
    var warnings = Array.isArray(approach.warnings) ? approach.warnings : [];
    var known = [
      'name', 'approach', 'method', 'code', 'key', 'method_code', 'method_version', 'applied',
      'weight', 'share', 'weight_share_pct', 'value', 'result', 'note', 'comment', 'rationale',
      'currency', 'warnings'
    ];
    var extra = Object.keys(approach).filter(function (key) { return known.indexOf(key) === -1; });

    return h(
      P.Card,
      {
        title: title,
        actions: applied === false
          ? h(P.Badge, { tone: 'neutral', pill: true }, 'Не включён')
          : applied === true
            ? h(P.Badge, { tone: 'success', pill: true, dot: true }, 'Включён')
            : null
      },
      h(P.DetailList, {
        items: [
          { label: 'Стоимость', value: value == null ? (applied === false ? 'Не рассчитывалась' : '—') : U.fmtMoney(value, approach.currency || 'RUB') },
          { label: 'Вес подхода', value: weight == null ? null : U.fmtNumber(weight, 2) + '%' },
          { label: 'Доля в итоге', value: share == null ? null : U.fmtNumber(share, 2) + '%' },
          { label: 'Методика', value: approach.method_code || null, mono: true },
          { label: 'Версия', value: approach.method_version == null ? null : 'v' + approach.method_version },
          { label: 'Комментарий', value: note }
        ]
      }),
      warnings.length
        ? h(
            'div',
            { className: 'wm-approach__warnings' },
            h('div', { className: 'wm-mini-title' }, 'Предупреждения подхода'),
            h('ul', { className: 'wm-method-card__list small' }, warnings.map(function (warning, index) {
              return h('li', { key: index }, String(warning));
            }))
          )
        : null,
      extra.length
        ? h(
            'div',
            { className: 'score-explanation', style: { marginTop: 10 } },
            extra.map(function (key) {
              return h('span', { key: key, className: 'score-explanation__item' }, U.humanizeKey(key) + ': ' + U.valueSummary(approach[key]));
            })
          )
        : null
    );
  }

  /*
   * Reconstruct used comparable rows ONLY from what the saved result contains:
   * - result.steps[code = comp.row_N.*]: inputs (price, area_m2, row_id, adjustments,
   *   weight) and output;
   * - result.intermediates["row_N.<metric>"].
   * Full snapshots / addresses are hidden by the API (request_input json:"-"),
   * so they are not shown or invented.
   */
  function usedComparablesFromResult(result) {
    if (!result || typeof result !== 'object') return [];
    var map = {};
    function ensure(n) {
      if (!map[n]) map[n] = { n: n };
      return map[n];
    }
    var intermediates = result.intermediates && typeof result.intermediates === 'object' ? result.intermediates : {};
    Object.keys(intermediates).forEach(function (key) {
      var match = /^row_(\d+)\.(.+)$/.exec(key);
      if (!match) return;
      ensure(Number(match[1]))[match[2]] = intermediates[key];
    });
    var steps = Array.isArray(result.steps) ? result.steps : [];
    steps.forEach(function (step) {
      if (!step || !step.code) return;
      var match = /^comp\.row_(\d+)\.(.+)$/.exec(String(step.code));
      if (!match) return;
      var row = ensure(Number(match[1]));
      var metric = match[2];
      var output = step.output != null ? step.output : (step.result != null ? step.result : step.value);
      if (output != null) row[metric] = output;
      var inputs = step.inputs && typeof step.inputs === 'object' ? step.inputs : {};
      if (metric === 'price_per_m2') {
        if (inputs.price != null) row.price = inputs.price;
        if (inputs.area_m2 != null) row.area_m2 = inputs.area_m2;
        if (inputs.row_id != null) row.row_id = inputs.row_id;
      } else if (metric === 'adjustment_factor') {
        row.adj_torg_pct = inputs.adj_torg_pct;
        row.adj_loc_pct = inputs.adj_loc_pct;
        row.adj_rep_pct = inputs.adj_rep_pct;
        row.adj_flr_pct = inputs.adj_flr_pct;
      } else if (metric === 'weight_share') {
        if (inputs.weight != null) row.weight = inputs.weight;
        if (inputs.weight_sum != null) row.weight_sum = inputs.weight_sum;
      }
    });
    return Object.keys(map)
      .map(function (key) { return map[key]; })
      .sort(function (a, b) { return a.n - b.n; });
  }

  function UsedComparables(props) {
    var rows = props.rows || [];
    if (!rows.length) return null;
    var currency = props.currency || 'RUB';
    var hasAdjustmentParams = rows.some(function (row) {
      return row.adj_torg_pct != null || row.adj_loc_pct != null || row.adj_rep_pct != null || row.adj_flr_pct != null;
    });
    var excluded = props.rowsExcluded;
    var rowsUsed = props.rowsUsed;

    return h(
      'div',
      { className: 'wm-used', 'data-wm-used-comparables': String(rows.length) },
      h('h3', { className: 'ock-card__title', style: { marginBottom: 6 } }, 'Использованные аналоги'),
      h('p', { className: 'small muted wm-used__note' },
        'Строки восстановлены из шагов и промежуточных величин сохранённого расчёта: ',
        '№ строки, цена, площадь, поправки, вес и вклад. Адреса и полные снимки аналогов в результат API не входят (request_input скрыт) — они не показываются и не восстанавливаются предположительно.',
        (rowsUsed != null || excluded != null)
          ? ' Строк использовано: ' + (rowsUsed != null ? rowsUsed : rows.length) + (excluded != null ? '; исключено: ' + excluded : '') + '.'
          : ''
      ),
      h(
        'div',
        { className: 'ock-table-wrap' },
        h(
          'table',
          { className: 'ock-table wm-used__table' },
          h('caption', { className: 'visually-hidden' }, 'Использованные в расчёте аналоги: строка, цена, площадь, поправки, вес, вклад'),
          h(
            'thead',
            null,
            h(
              'tr',
              null,
              h('th', { scope: 'col' }, '№'),
              h('th', { scope: 'col' }, 'Строка снимка'),
              h('th', { scope: 'col', className: 'wm-num' }, 'Цена, ₽'),
              h('th', { scope: 'col', className: 'wm-num' }, 'Площадь, м²'),
              h('th', { scope: 'col', className: 'wm-num' }, 'Цена 1 м², ₽'),
              h('th', { scope: 'col' }, 'Поправки'),
              h('th', { scope: 'col', className: 'wm-num' }, 'Доля веса'),
              h('th', { scope: 'col', className: 'wm-num' }, 'Вклад, ₽/м²')
            )
          ),
          h(
            'tbody',
            null,
            rows.map(function (row) {
              var adjTitle = hasAdjustmentParams
                ? 'Торг: ' + U.valueSummary(row.adj_torg_pct) + '%; локация: ' + U.valueSummary(row.adj_loc_pct) + '%; ремонт: ' + U.valueSummary(row.adj_rep_pct) + '%; этаж: ' + U.valueSummary(row.adj_flr_pct) + '%.'
                : undefined;
              var sharePct = row.weight_share != null && isNumericLike(row.weight_share)
                ? U.fmtNumber(Number(row.weight_share) * 100, 2) + '%'
                : '—';
              var adjustments = row.adjustment_sum_pct != null || row.adjustment_factor != null
                ? (row.adjustment_sum_pct != null ? U.fmtNumber(row.adjustment_sum_pct, 2) + '%' : '—') +
                  (row.adjustment_factor != null ? ' · ×' + U.fmtNumber(row.adjustment_factor, 4) : '')
                : '—';
              return h(
                'tr',
                { key: row.n },
                h('td', { className: 'mono' }, String(row.n)),
                h('td', { className: 'mono' }, row.row_id ? h('span', { title: String(row.row_id) }, U.shortId(row.row_id, 12)) : '—'),
                h('td', { className: 'wm-num mono' }, row.price != null ? U.fmtMoney(row.price, currency) : '—'),
                h('td', { className: 'wm-num mono' }, row.area_m2 != null ? U.fmtNumber(row.area_m2, 2) : '—'),
                h('td', { className: 'wm-num mono' }, row.price_per_m2 != null ? U.fmtMoney(row.price_per_m2, currency) : '—'),
                h('td', { title: adjTitle }, adjustments),
                h('td', { className: 'wm-num mono', title: row.weight != null ? 'Исходный вес: ' + row.weight : undefined }, sharePct),
                h('td', { className: 'wm-num mono' }, row.contribution != null ? U.fmtMoney(row.contribution, currency) : '—')
              );
            })
          )
        )
      )
    );
  }

  function IntermediateBlock(props) {
    var result = props.result || {};
    var intermediates = result.intermediates && typeof result.intermediates === 'object' ? result.intermediates : null;
    if (!intermediates) return null;
    var keys = Object.keys(intermediates).filter(function (key) { return !/^row_\d+\./.test(key); });
    if (!keys.length) return null;
    return h(
      'div',
      { className: 'wm-intermediates', 'data-wm-intermediates': String(keys.length) },
      h('h3', { className: 'ock-card__title', style: { marginBottom: 8 } }, 'Промежуточные величины и коэффициенты'),
      h(
        'dl',
        { className: 'wm-kv-grid' },
        keys.map(function (key) {
          return h(
            'div',
            { key: key, className: 'wm-kv' },
            h('dt', null, intermediateLabel(key)),
            h('dd', { className: 'mono', title: key }, formatNumberValue(intermediates[key], 6))
          );
        })
      ),
      h('p', { className: 'small muted wm-intermediates__note' }, 'Значения приведены из сохранённого результата расчёта (до 6 знаков после запятой).')
    );
  }

  /* ------------------------------------------------------------------ */
  /* History helpers                                                    */
  /* ------------------------------------------------------------------ */

  function calcCurrentRevision(item, fallbackRevision) {
    var fromItem = Number(item && item.project_revision);
    var fromProject = Number(fallbackRevision);
    var values = [];
    if (isFinite(fromItem) && fromItem > 0) values.push(fromItem);
    if (isFinite(fromProject) && fromProject > 0) values.push(fromProject);
    return values.length ? Math.max.apply(null, values) : null;
  }

  function calcIsStale(item, fallbackRevision) {
    if (!item) return false;
    if (item.is_stale === true) return true;
    var current = calcCurrentRevision(item, fallbackRevision);
    return current != null && item.revision != null && Number(item.revision) !== current;
  }

  function staleMessage(item, currentRevision) {
    return 'Расчёт устарел: выполнен на r' + (item.revision != null ? item.revision : '?') +
      ', текущая ревизия r' + (currentRevision != null ? currentRevision : '?') +
      '; изменились данные/аналоги — выполните новый расчёт.';
  }

  function isStaleCalculation(item, fallbackRevision) {
    return calcIsStale(item, fallbackRevision);
  }

  /* ------------------------------------------------------------------ */
  /* Screen                                                             */
  /* ------------------------------------------------------------------ */

  function ProjectCalculation(props) {
    var project = props.project;
    var projectId = props.projectId;
    var navigate = props.navigate || function () {};

    if (!MC) {
      return h(P.ProblemBanner, {
        error: { name: 'IntegrationError', message: 'Не загружен общий модуль методик js/screens/methods-common.js. Подключите его в index.html перед ProjectCalculation.jsx.' },
        title: 'Модуль методик не загружен'
      });
    }

    var canApprove = AppStore.can('calculation.approve');
    var selectedIdState = React.useState(null);
    var selectedId = selectedIdState[0];
    var setSelectedId = selectedIdState[1];
    var runOpenState = React.useState(false);
    var runOpen = runOpenState[0];
    var setRunOpen = runOpenState[1];
    var jobIdState = React.useState(null);
    var jobId = jobIdState[0];
    var setJobId = jobIdState[1];
    var jobErrorState = React.useState(null);
    var jobError = jobErrorState[0];
    var setJobError = jobErrorState[1];
    var approveForState = React.useState(null);
    var approveFor = approveForState[0];
    var setApproveFor = approveForState[1];
    var submittingState = React.useState(false);
    var submitting = submittingState[0];
    var setSubmitting = submittingState[1];
    var submitErrorState = React.useState(null);
    var submitError = submitErrorState[0];
    var setSubmitError = submitErrorState[1];
    var reloadingProjectState = React.useState(false);
    var reloadingProject = reloadingProjectState[0];
    var setReloadingProject = reloadingProjectState[1];

    var calculationsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/calculations', { signal: signal }); },
      [projectId]
    );
    var methodsState = Forms.useAsync(
      function (signal) {
        return API.get('/knowledge/methods', { signal: signal, retries: 0 }).catch(function (error) {
          if (API.isAbort(error)) throw error;
          return { items: [], default_method_code: '', load_error: MC.errorDetailText(error) };
        });
      },
      []
    );
    var assetsState = Forms.useAsync(
      function (signal) {
        return API.get('/projects/' + projectId + '/assets', { signal: signal, retries: 0 }).catch(function (error) {
          if (API.isAbort(error)) throw error;
          return { items: [] };
        });
      },
      [projectId]
    );

    var methodsPayload = methodsState.data || null;
    var methodsList = MC.methodItems(methodsPayload);
    var assetArea = MC.assetAreaFrom(assetsState.data);

    /* ---- Shared draft: method + parameter form values ---- */
    var draftState = React.useState(function () { return MC.initialDraft(project, null, null); });
    var draft = draftState[0];
    var setDraft = draftState[1];
    var localProjectState = React.useState(project);
    var localProject = localProjectState[0];
    var setLocalProject = localProjectState[1];

    var draftDirtyRef = React.useRef(false);
    var preserveDraftRef = React.useRef(false);
    var catalogAppliedRef = React.useRef(false);
    var assetsAppliedRef = React.useRef(null);
    var selectionKeyRef = React.useRef([
      project && project.selected_method_code || '',
      project && project.selected_method_version || 0,
      JSON.stringify(project && project.method_parameters || {})
    ].join('|'));

    function markDraftDirty() {
      draftDirtyRef.current = true;
    }

    var parseErrors = MC.validateValues(draft.values);
    var hasParseErrors = Object.keys(parseErrors).length > 0;
    var savedPaths = MC.savedParamPaths(localProject.method_parameters);
    var parameters = MC.buildParameters(draft.values, { methodCode: draft.methodCode, savedPaths: savedPaths });

    /* ---- Debounced readiness for the current draft ---- */
    var readiness = MC.useReadiness(
      projectId,
      { method_code: draft.methodCode, method_version: draft.methodVersion, parameters: parameters },
      { enabled: !!draft.methodCode && !hasParseErrors }
    );

    var readinessArea = readiness.data && readiness.data.counts && readiness.data.counts.asset_area_m2 != null
      ? Number(readiness.data.counts.asset_area_m2)
      : null;
    var knownArea = assetArea != null ? assetArea : (readinessArea != null && isFinite(readinessArea) ? readinessArea : null);

    /* ---- Draft defaults: catalog + asset area ---- */
    React.useEffect(function () {
      if (!methodsState.data || catalogAppliedRef.current) return;
      catalogAppliedRef.current = true;
      if (draftDirtyRef.current) return;
      setDraft(function (previous) { return MC.applyCatalogDefaults(previous, project, methodsState.data); });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [methodsState.data]);

    React.useEffect(function () {
      if (knownArea == null || assetsAppliedRef.current === knownArea) return;
      assetsAppliedRef.current = knownArea;
      // Заполняем только пустые поля: введённые пользователем значения не трогаем.
      setDraft(function (previous) {
        var nextValues = MC.fillAreaDefaults(previous.values, knownArea);
        if (nextValues === previous.values) return previous;
        return Object.assign({}, previous, { values: nextValues });
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [knownArea]);

    /* ---- Keep local project snapshot fresh; pull a late-arriving selection ---- */
    React.useEffect(function () {
      setLocalProject(project);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [project]);

    var selectionKey = [
      project && project.selected_method_code || '',
      project && project.selected_method_version || 0,
      JSON.stringify(project && project.method_parameters || {})
    ].join('|');
    React.useEffect(function () {
      if (selectionKey === selectionKeyRef.current) return;
      selectionKeyRef.current = selectionKey;
      if (draftDirtyRef.current || preserveDraftRef.current) return;
      setDraft(function (previous) {
        var next = MC.initialDraft(project, methodsState.data, knownArea);
        if (previous.methodCode === next.methodCode && previous.methodVersion === next.methodVersion && JSON.stringify(previous.values) === JSON.stringify(next.values)) return previous;
        return next;
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [selectionKey]);

    /* ---- Handler: edit field ---- */
    function handleFieldChange(path, value) {
      markDraftDirty();
      setDraft(function (previous) {
        return Object.assign({}, previous, { values: MC.setValue(previous.values, path, value) });
      });
      if (submitError) setSubmitError(null);
    }

    /* ---- Handler: change method (from modal select or fallback input) ---- */
    function handleMethodChange(code) {
      if (!code || code === draft.methodCode) return;
      markDraftDirty();
      var method = MC.findMethod(methodsPayload, code);
      setDraft(function (previous) {
        return {
          methodCode: code,
          methodVersion: MC.methodActiveVersion(method),
          values: MC.fillAreaDefaults(previous.values, knownArea)
        };
      });
      if (submitError) setSubmitError(null);
    }

    function handleManualMethodCode(code) {
      markDraftDirty();
      setDraft(function (previous) {
        return { methodCode: code, methodVersion: 1, values: previous.values };
      });
      if (submitError) setSubmitError(null);
    }

    /* ---- Initial draft if the catalog loaded after the first render ---- */
    var activeMethodObj = MC.findMethod(methodsPayload, draft.methodCode);
    var activeMethodTitle = activeMethodObj ? activeMethodObj.name : draft.methodCode;
    var activeMethodVersion = draft.methodVersion;

    var parametersForSubmit = parameters;

    /* ---- History selection ---- */
    var calculations = (calculationsState.data && calculationsState.data.items) || [];
    var selected = null;
    if (calculations.length) {
      selected = calculations.filter(function (item) { return item.id === selectedId; })[0] || calculations[0];
    }

    React.useEffect(function () {
      if (selectedId && !calculations.some(function (item) { return item.id === selectedId; })) setSelectedId(null);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [calculationsState.data]);

    var projectRevision = localProject && localProject.revision != null ? localProject.revision : project.revision;
    var result = (selected && selected.result) || null;
    var steps = (result && Array.isArray(result.steps) && result.steps) || [];
    var approaches = [];
    if (result) {
      if (Array.isArray(result.components) && result.components.length) approaches = result.components;
      else if (Array.isArray(result.approaches) && result.approaches.length) approaches = result.approaches;
    }
    var warnings = (result && Array.isArray(result.warnings) && result.warnings) || [];
    var usedComparables = usedComparablesFromResult(result);
    var selectedStale = selected ? calcIsStale(selected, projectRevision) : false;
    var selectedCurrentRevision = selected ? calcCurrentRevision(selected, projectRevision) : projectRevision;
    var selectedMethodObj = selected ? MC.findMethod(methodsPayload, selected.method_code) : null;
    var selectedMethodTitle = selectedMethodObj ? selectedMethodObj.name : (selected ? selected.method_code : '');
    var selectedMethodLimitations = selectedMethodObj && selectedMethodObj.requirements && Array.isArray(selectedMethodObj.requirements.limitations)
      ? selectedMethodObj.requirements.limitations
      : [];
    var staleCalculations = calculations.filter(function (item) { return calcIsStale(item, projectRevision); });

    function goTab(tab) {
      navigate(MC.projectTabPath(projectId, tab));
    }

    function goTabFromModal(tab) {
      if (submitting) return;
      setRunOpen(false);
      setSubmitError(null);
      goTab(tab);
    }

    function openRun() {
      setSubmitError(null);
      setRunOpen(true);
    }

    function closeRun() {
      if (submitting) return;
      setRunOpen(false);
      setSubmitError(null);
      setReloadingProject(false);
    }

    function reloadProjectAfterConflict() {
      setReloadingProject(true);
      setSubmitError(function (previous) {
        if (!previous || previous.kind !== 'conflict') return previous;
        return Object.assign({}, previous, { reloading: true, reloadError: null });
      });
      preserveDraftRef.current = true;
      API.get('/projects/' + projectId, { retries: 0 })
        .then(function (fresh) {
          if (fresh && fresh.id) setLocalProject(fresh);
          if (props.onProjectChange) props.onProjectChange();
          readiness.reload();
          setSubmitError(function (previous) {
            if (!previous || previous.kind !== 'conflict') return previous;
            return Object.assign({}, previous, {
              reloading: false,
              reloaded: true,
              reloadError: null,
              freshRevision: fresh && fresh.revision != null ? fresh.revision : null
            });
          });
        })
        .catch(function (error) {
          setSubmitError(function (previous) {
            if (!previous || previous.kind !== 'conflict') return previous;
            return Object.assign({}, previous, { reloading: false, reloaded: false, reloadError: error });
          });
        })
        .then(function () { setReloadingProject(false); });
    }

    function canRunNow() {
      return !submitting && !hasParseErrors && readiness.status === 'ready' && !!(readiness.data && readiness.data.ready === true) && !!draft.methodCode;
    }

    function submitCalculation() {
      if (submitting || !canRunNow()) return;
      setSubmitting(true);
      setSubmitError(null);
      API.post('/projects/' + projectId + '/calculations', {
        method_code: draft.methodCode,
        method_version: draft.methodVersion,
        expected_revision: projectRevision,
        overrides: parametersForSubmit
      })
        .then(function (accepted) {
          if (!accepted || !accepted.job_id) {
            throw new API.ApiError(
              { code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' },
              { status: 202 }
            );
          }
          preserveDraftRef.current = true;
          draftDirtyRef.current = false;
          setRunOpen(false);
          setSubmitError(null);
          setJobError(null);
          setJobId(accepted.job_id);
          if (props.onProjectChange) props.onProjectChange();
        })
        .catch(function (error) {
          if (API.isAbort(error)) return;
          if (MC.isRevisionConflict(error)) {
            setSubmitError({ kind: 'conflict', error: error, reloading: true, reloaded: false, reloadError: null });
            reloadProjectAfterConflict();
          } else {
            setSubmitError({ kind: 'error', error: error });
            // Сервер мог отклонить вход — перепроверяем готовность по текущим значениям.
            readiness.reload();
          }
        })
        .then(function () { setSubmitting(false); });
    }

    function repeatCalculation(item) {
      if (!item) return;
      var code = item.method_code || draft.methodCode;
      if (methodsList.length && !MC.findMethod(methodsPayload, code)) code = draft.methodCode;
      var method = MC.findMethod(methodsPayload, code);
      var version = Number(item.method_version) > 0 ? Number(item.method_version) : MC.methodActiveVersion(method);
      if (method && Number(item.method_version) > 0) version = Number(item.method_version);
      markDraftDirty();
      setSelectedId(item.id);
      setDraft(function (previous) {
        return {
          methodCode: code,
          methodVersion: version || MC.methodActiveVersion(method),
          values: MC.fillAreaDefaults(previous.values, knownArea)
        };
      });
      setSubmitError(null);
      setRunOpen(true);
    }

    /* ---- History columns ---- */
    var historyColumns = [
      {
        key: 'revision',
        header: 'Ревизия',
        width: 84,
        render: function (item) { return h('span', { className: 'mono' }, U.fmtRevision(item.revision)); }
      },
      {
        key: 'method',
        header: 'Методика',
        width: 210,
        render: function (item) {
          var obj = MC.findMethod(methodsPayload, item.method_code);
          return h(
            'div',
            null,
            h('div', { className: 'small' }, obj ? obj.name : (item.method_code || '—')),
            h('div', { className: 'mono small muted' }, (item.method_code || '—') + ' · v' + (item.method_version == null ? '—' : item.method_version))
          );
        }
      },
      {
        key: 'value',
        header: 'Результат',
        width: 160,
        align: 'right',
        render: function (item) {
          var value = item.result && item.result.value != null ? item.result.value : null;
          return h('span', { className: 'mono strong' }, value == null ? '—' : U.fmtMoney(value, item.result.currency));
        }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 120,
        render: function (item) { return h(P.StatusPill, { kind: 'calculation', status: item.status }); }
      },
      {
        key: 'relevance',
        header: 'Актуальность',
        width: 160,
        render: function (item) {
          var stale = calcIsStale(item, projectRevision);
          var rev = calcCurrentRevision(item, projectRevision);
          return stale
            ? h('div', { 'data-wm-history-stale': 'true' },
                h(P.Badge, { tone: 'warning', pill: true, dot: true }, 'Устарел'),
                h('div', { className: 'small muted' }, 'r' + item.revision + ' → сейчас r' + (rev == null ? '?' : rev))
              )
            : h('div', { 'data-wm-history-stale': 'false' },
                h(P.Badge, { tone: 'success', pill: true, dot: true }, 'Актуален для r' + (rev == null ? '?' : rev))
              );
        }
      },
      {
        key: 'created_at',
        header: 'Создан',
        width: 150,
        render: function (item) { return h('span', { className: 'small' }, U.fmtDateTime(item.created_at)); }
      },
      {
        key: 'actions',
        header: '',
        width: 250,
        align: 'right',
        render: function (item) {
          var stale = calcIsStale(item, projectRevision);
          var canApproveRow = canApprove && item.status !== 'approved' && item.status !== 'superseded' && item.status !== 'failed';
          return h(
            'div',
            { className: 'wm-history-actions' },
            h(P.Button, {
              variant: item.id === (selected && selected.id) ? 'primary' : 'secondary',
              size: 'sm',
              onClick: function () { setSelectedId(item.id); }
            }, 'Открыть'),
            h(P.Button, {
              variant: 'secondary',
              size: 'sm',
              onClick: function () { repeatCalculation(item); },
              title: 'Повторить расчёт по текущим данным и параметрам',
              'aria-label': 'Повторить расчёт ' + U.fmtRevision(item.revision)
            }, 'Повторить'),
            canApproveRow
              ? h(P.Button, {
                  variant: 'secondary',
                  size: 'sm',
                  disabled: stale,
                  title: stale ? 'Расчёт устарел — утверждение недоступно. Выполните новый расчёт.' : 'Утвердить расчёт',
                  onClick: function () { if (!stale) setApproveFor(item); }
                }, 'Утвердить')
              : null
          );
        }
      }
    ];

    return h(
      'div',
      { className: 'stack wm-screen wm-calc-screen', 'data-wm-screen': 'calculation' },

      /* Intro: run + readiness + version control */
      h(
        'div',
        { className: 'grid-2', style: { alignItems: 'start' } },
        h(
          P.Card,
          {
            title: 'Расчёт',
            actions: [
              h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: calculationsState.reload, loading: calculationsState.refreshing }, 'Обновить'),
              h(P.Button, { key: 'run', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'calculator', size: 15 }), onClick: openRun, 'data-wm-open-run': 'true' }, 'Выполнить расчёт')
            ]
          },
          h(
            'p',
            { className: 'small muted', style: { marginTop: 0 } },
            'Расчёт запускается фоновой задачей по текущей ревизии проекта. Перед запуском сервер проверяет готовность выбранной методики и её параметров. Результат фиксируется с методикой, версией и хешем входов; история не перезаписывается.'
          ),
          h(P.DetailList, {
            items: [
              { label: 'Всего расчётов', value: calculations.length },
              { label: 'Утверждено', value: calculations.filter(function (item) { return item.status === 'approved'; }).length },
              { label: 'Текущая ревизия проекта', value: U.fmtRevision(projectRevision), mono: true },
              { label: 'Методика для расчёта', value: activeMethodTitle + ' · v' + activeMethodVersion }
            ]
          }),
          h(
            'div',
            { className: 'wm-calc-readiness' },
            h(MC.ReadinessPanel, {
              data: readiness.data,
              status: readiness.status,
              error: readiness.error,
              signature: readiness.dataKey,
              onRetry: readiness.reload,
              onAction: goTab,
              idleMessage: hasParseErrors
                ? 'Исправьте ошибки в числовых полях — проверка готовности приостановлена.'
                : (!draft.methodCode ? 'Выберите методику, чтобы проверить готовность.' : undefined),
              collapseWarnings: true
            }),
            h('p', { className: 'small muted wm-calc-readiness__hint' },
              'Проверка выполняется автоматически по текущим параметрам. Если она не пройдена, окно расчёта покажет причины и не даст запустить расчёт; просмотр истории остаётся доступен.'
            )
          )
        ),
        h(
          P.Card,
          { title: 'Контроль версий' },
          h(
            'p',
            { className: 'small muted', style: { marginTop: 0 } },
            'Новый расчёт не перезаписывает предыдущий: все версии остаются в истории. Если после расчёта изменились данные проекта или аналоги, его ревизия становится меньше текущей — расчёт помечается «Устарел», не может быть утверждён и не перезаписывается; выполните новый расчёт. Утверждённый расчёт блокируется от изменений.'
          ),
          selected
            ? h(P.Badge, { tone: selected.status === 'approved' ? 'success' : 'info', pill: true, dot: true },
                'Выбран: ' + U.fmtRevision(selected.revision) + ' · ' + U.humanLabel(U.CALC_STATUS, selected.status))
            : h('span', { className: 'small muted' }, 'Расчётов ещё нет.'),
          h('div', { className: 'wm-version-hint' },
            h(P.Icon, { name: 'info', size: 15 }),
            h('span', { className: 'small muted' },
              'Методика и параметры меняются на вкладке «Методики». Сохранение методики увеличивает ревизию проекта, поэтому прежние расчёты становятся неактуальными — это защищает историю от подмены данных.'
            )
          )
        )
      ),

      jobError ? h(P.ProblemBanner, { error: jobError, title: 'Ошибка запуска расчёта', onDismiss: function () { setJobError(null); } }) : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Расчёт стоимости',
            onSuccess: function () {
              window.Toast.push('Расчёт завершён. Проверьте шаги и утвердите результат.', { tone: 'success' });
              setSelectedId(null);
              calculationsState.reload();
              setJobId(null);
              if (props.onProjectChange) props.onProjectChange();
              readiness.reload();
            },
            onFailure: function () { calculationsState.reload(); }
          })
        : null,

      calculationsState.error
        ? h(P.ProblemBanner, { error: calculationsState.error, title: 'Не удалось загрузить историю расчётов', onRetry: calculationsState.reload })
        : selected
          ? h(
              P.Card,
              {
                title: 'Результат расчёта ' + U.fmtRevision(selected.revision),
                actions: [
                  h(P.StatusPill, { key: 'status', kind: 'calculation', status: selected.status }),
                  h(P.Button, {
                    key: 'repeat',
                    variant: 'secondary',
                    size: 'sm',
                    iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }),
                    onClick: function () { repeatCalculation(selected); }
                  }, 'Повторить расчёт'),
                  canApprove && selected.status !== 'approved' && selected.status !== 'superseded' && selected.status !== 'failed'
                    ? h(P.Button, {
                        key: 'approve',
                        variant: 'primary',
                        size: 'sm',
                        iconLeft: h(P.Icon, { name: 'badge-check', size: 15 }),
                        disabled: selectedStale,
                        title: selectedStale ? 'Расчёт устарел — утверждение недоступно. Выполните новый расчёт.' : 'Утвердить расчёт',
                        onClick: function () { if (!selectedStale) setApproveFor(selected); }
                      }, 'Утвердить расчёт')
                    : null
                ]
              },
              selectedStale
                ? h('div', { className: 'wm-stale-note', 'data-wm-stale': 'true' },
                    h(P.Banner, { tone: 'warning', title: 'Расчёт устарел' }, staleMessage(selected, selectedCurrentRevision))
                  )
                : h('div', { className: 'wm-stale-note', 'data-wm-stale': 'false' },
                    h(P.Banner, { tone: 'success', title: 'Расчёт актуален' }, 'Актуален для r' + (selectedCurrentRevision != null ? selectedCurrentRevision : '?') + '. Данные проекта и аналоги не изменились после расчёта.')
                  ),
              selectedStale && canApprove && selected.status !== 'approved'
                ? h('p', { className: 'small wm-stale-note__hint' },
                    'Кнопка «Утвердить расчёт» недоступна: сначала выполните новый расчёт на текущей ревизии r' + (selectedCurrentRevision != null ? selectedCurrentRevision : '?') + '. Прежний результат сохранится в истории.')
                : null,
              h(
                'div',
                { className: 'row row--between wm-result-hero', style: { alignItems: 'flex-end', marginBottom: 16 } },
                h(
                  'div',
                  null,
                  h('div', { className: 'small muted' }, 'Итоговая стоимость'),
                  h('div', { className: 'result-value' }, result && result.value != null ? U.fmtMoney(result.value, result.currency) : '—')
                ),
                h(P.DetailList, {
                  items: [
                    { label: 'Методика', value: selectedMethodObj ? selectedMethodObj.name : selected.method_code },
                    { label: 'Код методики', value: selected.method_code, mono: true },
                    { label: 'Версия методики', value: selected.method_version == null ? null : 'v' + selected.method_version },
                    { label: 'Дата и время расчёта', value: U.fmtDateTime(selected.created_at) },
                    { label: 'Ревизия расчёта', value: U.fmtRevision(selected.revision), mono: true },
                    { label: 'Текущая ревизия проекта', value: U.fmtRevision(selectedCurrentRevision), mono: true },
                    { label: 'Утверждён', value: selected.approved_at ? U.fmtDateTime(selected.approved_at) : 'Нет' },
                    { label: 'Хеш входов (input_hash)', value: selected.input_hash ? U.shortId(selected.input_hash, 16) : null, mono: true }
                  ]
                })
              ),
              result && (result.value_per_m2 != null || result.weighted_price_per_m2 != null || result.weight_sum != null || result.rows_used != null || result.rate_code)
                ? h(
                    'div',
                    { className: 'wm-metrics' },
                    result.value_per_m2 != null
                      ? h('div', { className: 'wm-metric' }, h('span', { className: 'wm-metric__label' }, 'Стоимость за 1 м²'), h('span', { className: 'wm-metric__value mono' }, U.fmtMoney(result.value_per_m2, result.currency)))
                      : null,
                    result.weighted_price_per_m2 != null
                      ? h('div', { className: 'wm-metric' }, h('span', { className: 'wm-metric__label' }, 'Взвешенная цена 1 м²'), h('span', { className: 'wm-metric__value mono' }, U.fmtMoney(result.weighted_price_per_m2, result.currency)))
                      : null,
                    result.weight_sum != null
                      ? h('div', { className: 'wm-metric' }, h('span', { className: 'wm-metric__label' }, 'Сумма весов'), h('span', { className: 'wm-metric__value mono' }, U.fmtNumber(result.weight_sum, 2)))
                      : null,
                    result.rows_used != null
                      ? h('div', { className: 'wm-metric' }, h('span', { className: 'wm-metric__label' }, 'Использовано аналогов'), h('span', { className: 'wm-metric__value mono' }, String(result.rows_used)))
                      : null,
                    result.rows_excluded != null
                      ? h('div', { className: 'wm-metric' }, h('span', { className: 'wm-metric__label' }, 'Исключено аналогов'), h('span', { className: 'wm-metric__value mono' }, String(result.rows_excluded)))
                      : null,
                    result.rate_code
                      ? h('div', { className: 'wm-metric' }, h('span', { className: 'wm-metric__label' }, 'Код расценки НЦС'), h('span', { className: 'wm-metric__value mono' }, String(result.rate_code)))
                      : null
                  )
                : null,
              result && result.range_note
                ? h(P.Banner, { tone: 'info', title: 'Примечание к диапазону стоимости' }, String(result.range_note))
                : null,
              warnings.length
                ? h(P.Banner, { tone: 'warning', title: 'Предупреждения расчёта' },
                    h('ul', { className: 'wm-result-list', style: { margin: 0, paddingLeft: 18 } }, warnings.map(function (warning, index) {
                      return h('li', { key: index }, String(warning));
                    }))
                  )
                : null,

              h(
                'div',
                { style: { marginTop: 18 } },
                h('h3', { className: 'ock-card__title', style: { marginBottom: 10 } }, 'Шаги расчёта'),
                steps.length
                  ? h(
                      'div',
                      { className: 'ock-table-wrap' },
                      h(
                        'table',
                        { className: 'ock-table ock-table--num wm-steps-table' },
                        h('caption', { className: 'visually-hidden' }, 'Шаги расчёта: шаг, формула, входы, результат, единицы'),
                        h(
                          'thead',
                          null,
                          h(
                            'tr',
                            null,
                            h('th', { scope: 'col', style: { width: 46 } }, '#'),
                            h('th', { scope: 'col' }, 'Шаг и формула'),
                            h('th', { scope: 'col', style: { width: 290 } }, 'Входы'),
                            h('th', { scope: 'col', style: { width: 140, textAlign: 'right' } }, 'Результат'),
                            h('th', { scope: 'col', style: { width: 86 } }, 'Единицы')
                          )
                        ),
                        h('tbody', null, steps.map(function (step, index) { return h(StepRow, { key: step.step_no != null ? 'step-' + step.step_no : index, step: step, index: index }); }))
                      )
                    )
                  : h(P.EmptyState, {
                      icon: 'list-ordered',
                      title: 'Сервер не вернул шаги расчёта',
                      text: 'Сохранённый результат не содержит детализации шагов (она появилась в API позже). Итоговая стоимость, коэффициенты и промежуточные величины выше показаны из самого результата; ничего не додумываем.'
                    })
              ),

              h(UsedComparables, {
                rows: usedComparables,
                rowsUsed: result ? result.rows_used : null,
                rowsExcluded: result ? result.rows_excluded : null,
                currency: result && result.currency ? result.currency : 'RUB'
              }),

              result && result.rows_used != null && Number(result.rows_used) > 0 && !usedComparables.length
                ? h('p', { className: 'small muted wm-used__fallback' },
                    'В расчёте использовано аналогов: ' + result.rows_used + ', но детализация по строкам в сохранённом результате отсутствует.')
                : null,

              h(IntermediateBlock, { result: result }),

              approaches.length
                ? h(
                    'div',
                    { style: { marginTop: 18 } },
                    h('h3', { className: 'ock-card__title', style: { marginBottom: 10 } }, 'Подходы и согласование'),
                    h(
                      'div',
                      { className: 'grid-3' },
                      approaches.map(function (approach, index) { return h(ApproachCard, { key: (approach && (approach.key || approach.name)) || index, approach: approach }); })
                    )
                  )
                : null,

              selectedMethodLimitations.length
                ? h(
                    'details',
                    { className: 'wm-result-details' },
                    h('summary', null, 'Ограничения методики (' + selectedMethodLimitations.length + ')'),
                    h('ul', { className: 'wm-result-list' }, selectedMethodLimitations.map(function (item, index) {
                      return h('li', { key: index }, String(item));
                    }))
                  )
                : null,

              result && result.rounding && result.rounding.note
                ? h(
                    'details',
                    { className: 'wm-result-details' },
                    h('summary', null, 'Правила округления'),
                    h('p', { className: 'small muted', style: { margin: '8px 0 0' } }, String(result.rounding.note))
                  )
                : null
            )
          : h(
              P.Card,
              null,
              h(P.EmptyState, {
                icon: 'calculator',
                title: 'Расчётов пока нет',
                text: 'Выберите методику и заполните её параметры, затем выполните расчёт. Для сравнительного подхода достаточно ≥1 утверждённого аналога; для затратного и доходного подходов аналоги не требуются. Нерассмотренные кандидаты расчёт не блокируют.',
                action: h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'play', size: 16 }), onClick: openRun, 'data-wm-open-run': 'true' }, 'Выполнить расчёт')
              })
            ),

      calculations.length
        ? h(
            P.Card,
            { title: 'История расчётов', actions: h(P.Badge, { tone: 'neutral' }, String(calculations.length)) },
            staleCalculations.length
              ? h(
                  'div',
                  { className: 'wm-history-stale', 'data-wm-history-stale-block': 'true' },
                  staleCalculations.map(function (item) {
                    return h(
                      'div',
                      { key: item.id, className: 'wm-history-stale__item' },
                      h(P.Icon, { name: 'triangle-alert', size: 16 }),
                      h('span', null, staleMessage(item, calcCurrentRevision(item, projectRevision)))
                    );
                  })
                )
              : null,
            h(P.Table, {
              caption: 'История расчётов проекта: ревизия, методика, результат, статус, актуальность',
              columns: historyColumns,
              rows: calculations,
              getRowKey: function (item) { return item.id; },
              empty: h(P.EmptyState, { title: 'История пуста', text: 'Здесь появятся все версии расчёта.' })
            })
          )
        : null,

      h(RunCalculationModal, {
        open: runOpen,
        projectId: projectId,
        projectRevision: projectRevision,
        methodsPayload: methodsPayload,
        methodsLoading: methodsState.loading && !methodsState.data,
        draft: draft,
        onFieldChange: handleFieldChange,
        onMethodChange: handleMethodChange,
        onManualMethodCode: handleManualMethodCode,
        readiness: readiness,
        parseErrors: parseErrors,
        submitting: submitting,
        submitError: submitError,
        reloadingProject: reloadingProject,
        onDismissError: function () { setSubmitError(null); },
        onReloadProject: reloadProjectAfterConflict,
        onClose: closeRun,
        onSubmit: submitCalculation,
        onAction: goTabFromModal
      }),

      h(ApproveCalculationModal, {
        calculation: approveFor,
        projectRevision: projectRevision,
        stale: approveFor ? calcIsStale(approveFor, projectRevision) : false,
        onProjectChange: props.onProjectChange,
        onClose: function () { setApproveFor(null); },
        onDone: function () {
          setApproveFor(null);
          calculationsState.reload();
          if (props.onProjectChange) props.onProjectChange();
        }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Run calculation modal                                              */
  /* ------------------------------------------------------------------ */

  function RunCalculationModal(props) {
    var draft = props.draft || { methodCode: '', methodVersion: 1, values: {} };
    var readiness = props.readiness || { status: 'idle', data: null, error: null };
    var parseErrors = props.parseErrors || {};
    var hasParseErrors = Object.keys(parseErrors).length > 0;
    var methods = MC.methodItems(props.methodsPayload);
    var methodsLoading = !!props.methodsLoading;
    var checking = readiness.status === 'loading';
    var ready = !!(readiness.data && readiness.data.ready === true);
    var canRun = !props.submitting && !hasParseErrors && readiness.status === 'ready' && ready && !!draft.methodCode;
    var submitError = props.submitError || null;
    var gateId = 'wm-run-gate';

    var methodOptions = methods.map(function (method) {
      return {
        value: method.code,
        label: (method.name || method.code) + ' · v' + MC.methodActiveVersion(method) + ' — ' + method.code
      };
    });

    function gateParts() {
      if (props.submitting) return { tone: 'info', title: 'Отправляю запрос…', detail: 'Задача расчёта создаётся на сервере.' };
      if (hasParseErrors) return { tone: 'warning', title: 'Исправьте ошибки в полях', detail: 'В числовых параметрах есть нечисловые значения — проверка готовности приостановлена.' };
      if (checking) return { tone: 'info', title: 'Проверяю готовность…', detail: 'Кнопка запуска станет доступна после завершения проверки.' };
      if (readiness.status === 'error') {
        return {
          tone: 'danger',
          title: 'Не удалось проверить готовность',
          detail: 'Запуск недоступен без успешной проверки. Повторите проверку или закройте окно и проверьте соединение. ' + (readiness.error ? MC.errorDetailText(readiness.error) : '')
        };
      }
      if (!readiness.data) return { tone: 'warning', title: 'Проверка готовности не выполнена', detail: 'Выберите методику и заполните параметры.' };
      if (ready) return { tone: 'success', title: 'Можно запускать расчёт', detail: 'Все блокирующие условия выполнены. Итог будет привязан к ревизии r' + (props.projectRevision != null ? props.projectRevision : '?') + '.' };
      return {
        tone: 'danger',
        title: 'Запуск расчёта недоступен',
        detail: String(readiness.data.summary || 'Проверка готовности не пройдена. Устраните причины ниже и повторите проверку.')
      };
    }

    var gate = gateParts();
    var gateMissing = !ready && readiness.data && Array.isArray(readiness.data.missing_characteristics) ? readiness.data.missing_characteristics : [];
    var gateActions = !ready && readiness.data && Array.isArray(readiness.data.next_actions) ? readiness.data.next_actions : [];

    var footnoteText = gate.title;
    if (gate.detail && gate.tone !== 'success') footnoteText += ' — ' + gate.detail;
    if (gateMissing.length) footnoteText += ' Не хватает: ' + gateMissing.join(', ') + '.';
    if (gate.tone === 'success') footnoteText = gate.title + '. ' + gate.detail;

    var footer = [
      h('div', {
        key: 'footnote',
        id: 'wm-run-footnote',
        className: 'wm-run-footnote wm-run-footnote--' + gate.tone,
        'data-wm-run-footnote': canRun ? 'ok' : 'blocked'
      }, footnoteText),
      h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: props.submitting }, 'Отмена'),
      h(P.Button, {
        key: 'run',
        variant: 'primary',
        onClick: props.onSubmit,
        loading: props.submitting,
        disabled: !canRun || props.submitting,
        iconLeft: h(P.Icon, { name: 'play', size: 16 }),
        'data-wm-run-submit': 'true',
        'aria-describedby': gateId + ' wm-run-footnote',
        title: canRun ? 'Запустить расчёт' : (ready ? 'Проверка ещё выполняется' : 'Расчёт недоступен: см. причины в окне')
      }, 'Запустить расчёт')
    ];

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Выполнить расчёт',
        subtitle: 'Перед запуском сервер проверяет готовность методики и входных данных; результат появится в истории версий.',
        size: 'lg',
        onClose: props.submitting ? undefined : props.onClose,
        busy: props.submitting,
        footer: footer
      },
      h(
        'div',
        { className: 'wm-run-modal', 'data-wm-run-modal': 'true' },

        /* Errors */
        submitError && submitError.kind === 'conflict'
          ? h(P.Banner, {
              tone: 'warning',
              title: 'Конфликт версий: данные уже изменились — расчёт не запущен',
              actions: [
                h(P.Button, {
                  key: 'reload',
                  variant: 'secondary',
                  size: 'sm',
                  iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }),
                  onClick: props.onReloadProject,
                  loading: props.reloadingProject || submitError.reloading
                }, 'Перечитать данные'),
                h(P.Button, {
                  key: 'dismiss',
                  variant: 'ghost',
                  size: 'sm',
                  onClick: props.onDismissError
                }, 'Закрыть')
              ]
            },
              h('div', null,
                h('div', null, MC.errorDetailText(submitError.error)),
                h('div', { className: 'wm-conflict__note' },
                  submitError.reloading
                    ? 'Перечитываю данные проекта…'
                    : submitError.reloaded
                      ? 'Данные проекта перечитаны: актуальная ревизия r' + (submitError.freshRevision != null ? submitError.freshRevision : '?') + '. Введённые параметры и методика сохранены в форме — проверьте готовность и повторите запуск.'
                      : submitError.reloadError
                        ? 'Не удалось перечитать проект: ' + MC.errorDetailText(submitError.reloadError) + ' Введённые параметры сохранены в форме.'
                        : 'Введённые параметры и методика сохранены в форме. Перечитайте данные проекта и повторите запуск.'
                )
              )
            )
          : null,
        submitError && submitError.kind === 'error'
          ? h(P.ProblemBanner, {
              error: submitError.error,
              title: 'Не удалось запустить расчёт',
              description: MC.errorDetailText(submitError.error),
              onDismiss: props.onDismissError
            })
          : null,

        /* Method choice */
        methods.length
          ? h(P.Select, {
              id: 'calc-method',
              label: 'Методика',
              required: true,
              value: draft.methodCode,
              onChange: function (event) { props.onMethodChange(event.target.value); },
              options: methodOptions,
              hint: 'Версия берётся из active_version каталога; для каждой методики доступна активная версия v' + MC.methodActiveVersion(methods.filter(function (m) { return m.code === draft.methodCode; })[0] || methods[0]) + '.'
            })
          : methodsLoading
            ? h(P.LoadingBlock, { label: 'Загружаю каталог методик…' })
            : h(
                React.Fragment,
                null,
                props.methodsPayload && props.methodsPayload.load_error
                  ? h(P.Banner, { tone: 'warning', title: 'Каталог методик недоступен' },
                      'Не удалось загрузить список методик: ' + props.methodsPayload.load_error + ' Код методики можно ввести вручную; проверка готовности всё равно выполняется сервером.')
                  : null,
                h(P.Input, {
                  id: 'calc-method',
                  label: 'Код методики',
                  required: true,
                  value: draft.methodCode,
                  onChange: function (event) { props.onManualMethodCode(event.target.value); },
                  hint: 'Каталог методик недоступен — введите код вручную.'
                }),
                h(P.Input, {
                  id: 'calc-method-version',
                  label: 'Версия методики',
                  value: String(draft.methodVersion),
                  readOnly: true,
                  hint: 'Поддерживается активная версия v1.'
                })
              ),

        h('div', { className: 'wm-run-meta' },
          h('span', { className: 'wm-chip' }, 'Ревизия проекта: ', h('strong', { className: 'mono' }, U.fmtRevision(props.projectRevision))),
          h('span', { className: 'wm-chip' }, 'Методика: ', h('strong', null, MC.findMethod(props.methodsPayload, draft.methodCode) ? MC.findMethod(props.methodsPayload, draft.methodCode).name : draft.methodCode), h('span', { className: 'mono' }, ' · v' + draft.methodVersion)),
          h('span', { className: 'wm-chip' }, 'Проверка: ', h('strong', null, checking ? 'выполняется…' : readiness.status === 'error' ? 'ошибка' : ready ? 'готова' : 'не пройдена'))
        ),

        /* Parameter fields */
        h(MC.ParameterFields, {
          methodCode: draft.methodCode,
          values: draft.values,
          errors: parseErrors,
          onChange: props.onFieldChange,
          idPrefix: 'calc'
        }),

        /* Readiness details */
        h(MC.ReadinessPanel, {
          data: readiness.data,
          status: readiness.status,
          error: readiness.error,
          signature: readiness.dataKey,
          onRetry: readiness.reload,
          onAction: props.onAction,
          idleMessage: hasParseErrors
            ? 'Исправьте ошибки в числовых полях — проверка готовности приостановлена.'
            : (!draft.methodCode ? 'Выберите методику, чтобы проверить готовность.' : undefined),
          collapseWarnings: true
        }),

        /* Gate next to the footer button */
        h(
          'div',
          { id: gateId, className: 'wm-run-gate wm-run-gate--' + gate.tone, role: 'status', 'data-wm-run-gate': canRun ? 'ok' : 'blocked' },
          h('span', { className: 'wm-run-gate__icon', 'aria-hidden': 'true' },
            h(P.Icon, { name: gate.tone === 'success' ? 'circle-check' : gate.tone === 'info' ? 'info' : 'circle-alert', size: 18 })
          ),
          h('div', { className: 'wm-run-gate__main' },
            h('div', { className: 'wm-run-gate__title' }, gate.title),
            gate.detail ? h('div', { className: 'wm-run-gate__detail' }, gate.detail) : null,
            gateMissing.length
              ? h('div', { className: 'wm-run-gate__missing' }, 'Не хватает: ' + gateMissing.join(', ') + '.')
              : null,
            gateActions.length
              ? h('div', { className: 'wm-run-gate__actions' }, gateActions.map(function (action, index) {
                  return h(P.Button, {
                    key: (action && action.key ? action.key : 'action') + '-' + index,
                    variant: 'secondary',
                    size: 'sm',
                    iconLeft: h(P.Icon, { name: 'arrow-right', size: 14 }),
                    onClick: function () { props.onAction(action.tab || 'overview'); }
                  }, String((action && action.label) || 'Перейти к разделу'));
                }))
              : null
          )
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Approve calculation modal                                          */
  /* ------------------------------------------------------------------ */

  function ApproveCalculationModal(props) {
    var calculation = props.calculation;
    var form = Forms.useForm({
      key: 'approve-calculation',
      initial: { comment: '' },
      validate: function (values) { return Forms.collect(['comment', Forms.maxLen(values.comment, 2000)]); },
      onSubmit: async function (values) {
        var saved = await API.post('/projects/' + calculation.project_id + '/calculations/' + calculation.id + '/approve', {
          expected_revision: props.projectRevision,
          comment: values.comment.trim() || undefined
        });
        window.Toast.push('Расчёт утверждён.', { tone: 'success' });
        form.reset();
        props.onDone(saved);
        return saved;
      }
    });

    React.useEffect(function () {
      if (calculation) form.reset({ comment: '' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [calculation]);

    if (!calculation) return null;
    var result = calculation.result || {};
    var stale = props.stale === true;
    var currentRev = calcCurrentRevision(calculation, props.projectRevision);

    return h(
      P.Modal,
      {
        open: true,
        title: 'Утвердить расчёт',
        subtitle: 'Утверждение фиксирует версию расчёта для отчёта.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, {
            key: 'approve',
            variant: 'primary',
            onClick: form.submit,
            loading: form.submitting,
            disabled: stale,
            title: stale ? 'Расчёт устарел — утверждение недоступно' : 'Утвердить расчёт'
          }, 'Утвердить расчёт')
        ]
      },
      stale
        ? h(P.Banner, { tone: 'warning', title: 'Расчёт устарел — утверждение недоступно' },
            'Выполнен на r' + (calculation.revision != null ? calculation.revision : '?') + ', текущая ревизия r' + (currentRev != null ? currentRev : '?') + '. Выполните новый расчёт на актуальной ревизии; прежний результат останется в истории.')
        : null,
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
      h(
        'div',
        { className: 'snapshot' },
        h('div', { className: 'snapshot__head' }, h(P.Icon, { name: 'lock', size: 14 }), 'Утверждаемая версия'),
        h(P.DetailList, {
          items: [
            { label: 'Ревизия расчёта', value: U.fmtRevision(calculation.revision) },
            { label: 'Текущая ревизия проекта', value: U.fmtRevision(currentRev) },
            { label: 'Методика', value: calculation.method_code, mono: true },
            { label: 'Результат', value: result.value != null ? U.fmtMoney(result.value, result.currency) : '—' },
            { label: 'Входы (hash)', value: calculation.input_hash ? U.shortId(calculation.input_hash, 16) : '—', mono: true }
          ]
        })
      ),
      h(P.Textarea, {
        id: 'calc-comment',
        label: 'Комментарий к решению',
        rows: 3,
        value: form.values.comment,
        onChange: function (event) { form.setField('comment', event.target.value); },
        error: form.errors.comment,
        maxLength: 2000,
        hint: 'Необязательно. Сохраняется в журнале экспертных решений.'
      })
    );
  }

  window.ProjectCalculation = ProjectCalculation;
})();
