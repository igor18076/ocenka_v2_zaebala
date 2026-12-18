/* =====================================================================
   Methods tab: pick a valuation method, edit its parameters, see the
   server-side readiness check, save the choice (PUT /method) and go to
   the calculation tab. Readiness is recomputed (debounced POST) from the
   current form values and never blocks viewing the screen.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var MC = window.MethodsCommon;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Method card                                                        */
  /* ------------------------------------------------------------------ */

  function MethodCard(props) {
    var method = props.method || {};
    var req = method.requirements || null;
    var selected = !!props.selected;
    var persisted = !!props.persisted;
    var activeVersion = MC.methodActiveVersion(method);
    var cardId = 'wm-method-' + String(method.code || '').replace(/[^a-zA-Z0-9_-]/g, '-');
    var titleId = cardId + '-title';
    var hasReq = !!req;
    var inputs = req ? MC.requiredInputs(req) : [];
    var applicability = (req && Array.isArray(req.applicability)) ? req.applicability : [];
    var limitations = (req && Array.isArray(req.limitations)) ? req.limitations : [];
    var minCount = req && Number(req.min_comparables) > 0 ? Number(req.min_comparables) : 1;

    return h(
      'article',
      {
        className: 'wm-method-card' + (selected ? ' wm-method-card--selected' : ''),
        'aria-labelledby': titleId,
        'data-wm-method': method.code || '',
        'data-wm-selected': selected ? 'true' : 'false',
        'data-wm-persisted': persisted ? 'true' : 'false'
      },
      h(
        'div',
        { className: 'wm-method-card__top' },
        h('span', { className: 'wm-method-card__approach' }, MC.approachLabel(method.approach)),
        h(
          'span',
          { className: 'wm-method-card__badges' },
          selected ? h(P.Badge, { tone: 'brand', pill: true, dot: true }, 'Выбрана') : null,
          selected && persisted ? h(P.Badge, { tone: 'success', pill: true }, 'Сохранена в проекте') : null,
          selected && !persisted ? h(P.Badge, { tone: 'warning', pill: true }, 'Не сохранена') : null
        )
      ),
      h('h3', { className: 'wm-method-card__title', id: titleId }, method.name || method.code || 'Методика'),
      h('div', { className: 'wm-method-card__code mono' }, String(method.code || '—') + ' · v' + activeVersion),
      req && req.summary ? h('p', { className: 'wm-method-card__summary' }, String(req.summary)) : null,
      hasReq
        ? h(
            'div',
            { className: 'wm-method-card__requirements' },
            h('div', { className: 'wm-method-card__section-title' }, 'Ключевые требования'),
            h(
              'ul',
              { className: 'wm-reqs' },
              h('li', { className: 'wm-req' },
                h('span', { className: 'wm-req__label' }, 'Аналоги: '),
                h('span', { className: 'wm-req__value' + (req.requires_comparables ? ' wm-req__value--strong' : '') }, MC.comparablesShortText(req))
              ),
              h('li', { className: 'wm-req' },
                h('span', { className: 'wm-req__label' }, 'Минимум утверждённых: '),
                h('span', { className: 'wm-req__value' },
                  req.requires_comparables ? '≥' + minCount
                    : req.conditional_comparables ? '≥' + minCount + ' при включённом сравнительном подходе'
                    : '0 — не требуются')
              ),
              h('li', { className: 'wm-req' },
                h('span', { className: 'wm-req__label' }, 'Площадь объекта: '),
                h('span', { className: 'wm-req__value' }, req.requires_subject_area ? 'требуется' : 'не требуется')
              ),
              h('li', { className: 'wm-req' },
                h('span', { className: 'wm-req__label' }, 'Обязательные параметры: '),
                h('span', { className: 'wm-req__value' },
                  inputs.length
                    ? inputs.map(function (path) { return MC.inputLabel(path); }).join(', ')
                    : '—')
              )
            ),
            h('p', { className: 'wm-method-card__rule' }, MC.comparablesRuleText(req))
          )
        : h('p', { className: 'wm-method-card__rule' }, 'Требования методики не переданы каталогом — проверьте готовность после выбора.'),
      applicability.length
        ? h(
            'div',
            { className: 'wm-method-card__section' },
            h('div', { className: 'wm-method-card__section-title' }, 'Применимость'),
            h('ul', { className: 'wm-method-card__list' }, applicability.map(function (item, index) {
              return h('li', { key: index }, String(item));
            }))
          )
        : null,
      limitations.length
        ? h(
            'div',
            { className: 'wm-method-card__section' },
            h('div', { className: 'wm-method-card__section-title' }, 'Ограничения'),
            h('ul', { className: 'wm-method-card__list' }, limitations.map(function (item, index) {
              return h('li', { key: index }, String(item));
            }))
          )
        : null,
      h(
        'div',
        { className: 'wm-method-card__actions' },
        h(
          P.Button,
          {
            variant: selected ? 'secondary' : 'primary',
            size: 'sm',
            iconLeft: h(P.Icon, { name: selected ? 'check' : 'mouse-pointer-click', size: 15 }),
            onClick: function () { props.onSelect(method.code); },
            'aria-pressed': selected ? 'true' : 'false',
            'data-wm-select-method': method.code || '',
            'aria-describedby': titleId
          },
          'Выбрать методику'
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Screen                                                             */
  /* ------------------------------------------------------------------ */

  function ProjectMethods(props) {
    var project = props.project;
    var projectId = props.projectId;
    var navigate = props.navigate || function () {};

    var methodsState = Forms.useAsync(
      function (signal) { return API.get('/knowledge/methods', { signal: signal, retries: 0 }); },
      []
    );
    // Площадь объекта — только для prefill cost.m / income.area_m2. Ошибка
    // загрузки активов не должна ломать экран: просто не подставляем площадь.
    var assetsState = Forms.useAsync(
      function (signal) {
        return API.get('/projects/' + projectId + '/assets', { signal: signal, retries: 0 })
          .catch(function (error) { if (API.isAbort(error)) throw error; return { items: [] }; });
      },
      [projectId]
    );

    var catalog = methodsState.data || null;
    var items = MC.methodItems(catalog);
    var assetArea = MC.assetAreaFrom(assetsState.data);

    var draftState = React.useState(function () { return MC.initialDraft(project, null, null); });
    var draft = draftState[0];
    var setDraft = draftState[1];
    var dirtyState = React.useState(false);
    var dirty = dirtyState[0];
    var setDirty = dirtyState[1];
    var dirtyRef = React.useRef(false);
    var localProjectState = React.useState(project);
    var localProject = localProjectState[0];
    var setLocalProject = localProjectState[1];
    var baseRevisionState = React.useState(project.revision);
    var baseRevision = baseRevisionState[0];
    var setBaseRevision = baseRevisionState[1];
    var saveStateResult = React.useState({ status: 'idle', error: null, conflict: false });
    var saveState = saveStateResult[0];
    var setSaveState = saveStateResult[1];
    var savedNoticeState = React.useState(null);
    var savedNotice = savedNoticeState[0];
    var setSavedNotice = savedNoticeState[1];
    var reloadingState = React.useState(false);
    var reloading = reloadingState[0];
    var setReloading = reloadingState[1];

    var syncedKeyRef = React.useRef(MC.projectSyncKey(project));
    var catalogAppliedRef = React.useRef(false);
    var assetsAppliedRef = React.useRef(null);

    function markDirty(value) {
      dirtyRef.current = !!value;
      setDirty(!!value);
    }

    function clearSaveMessages() {
      if (saveState.status !== 'idle' || saveState.error) setSaveState({ status: 'idle', error: null, conflict: false });
      if (savedNotice) setSavedNotice(null);
    }

    /* ---- Current method & parameter serialization ---- */
    var selectedMethod = MC.findMethod(catalog, draft.methodCode);
    var selectedTitle = selectedMethod ? selectedMethod.name : draft.methodCode;
    var selectedMethodVersion = draft.methodVersion;
    var parseErrors = MC.validateValues(draft.values);
    var hasParseErrors = Object.keys(parseErrors).length > 0;
    var savedPaths = MC.savedParamPaths(localProject.method_parameters);
    var parameters = MC.buildParameters(draft.values, { methodCode: draft.methodCode, savedPaths: savedPaths });

    var readiness = MC.useReadiness(
      projectId,
      { method_code: draft.methodCode, method_version: draft.methodVersion, parameters: parameters },
      { enabled: !!draft.methodCode && !hasParseErrors }
    );

    var readinessArea = readiness.data && readiness.data.counts && readiness.data.counts.asset_area_m2 != null
      ? Number(readiness.data.counts.asset_area_m2)
      : null;
    var knownArea = assetArea != null ? assetArea : (readinessArea != null && isFinite(readinessArea) ? readinessArea : null);

    /* ---- Catalog arrival: default method + active version ---- */
    React.useEffect(function () {
      if (!methodsState.data || catalogAppliedRef.current) return;
      catalogAppliedRef.current = true;
      if (dirtyRef.current) return;
      setDraft(function (previous) { return MC.applyCatalogDefaults(previous, project, methodsState.data); });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [methodsState.data]);

    /* ---- Asset area (or readiness counts) fills empty M / area_m2 ---- */
    React.useEffect(function () {
      if (knownArea == null) return;
      if (assetsAppliedRef.current === knownArea) return;
      assetsAppliedRef.current = knownArea;
      // Заполняем только пустые поля: введённые пользователем значения не трогаем.
      setDraft(function (previous) {
        var nextValues = MC.fillAreaDefaults(previous.values, knownArea);
        if (nextValues === previous.values) return previous;
        return Object.assign({}, previous, { values: nextValues });
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [knownArea]);

    /* ---- External project changes: resync only when there are no local edits ---- */
    var projectKey = MC.projectSyncKey(project);
    React.useEffect(function () {
      if (projectKey === syncedKeyRef.current) return;
      if (dirtyRef.current) return;
      syncedKeyRef.current = projectKey;
      setLocalProject(project);
      setBaseRevision(project.revision);
      setDraft(MC.initialDraft(project, methodsState.data, knownArea));
      setSaveState({ status: 'idle', error: null, conflict: false });
      setSavedNotice(null);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [projectKey]);

    /* ---- User handlers ---- */
    function handleFieldChange(path, value) {
      setDraft(function (previous) {
        return Object.assign({}, previous, { values: MC.setValue(previous.values, path, value) });
      });
      markDirty(true);
      clearSaveMessages();
    }

    function handleSelectMethod(code) {
      if (!code || code === draft.methodCode) return;
      var method = MC.findMethod(catalog, code);
      var version = MC.methodActiveVersion(method);
      setDraft(function (previous) {
        return {
          methodCode: code,
          methodVersion: version,
          values: MC.fillAreaDefaults(previous.values, knownArea)
        };
      });
      markDirty(true);
      clearSaveMessages();
      // Move focus to the parameter/readiness area for keyboard users.
      window.setTimeout(function () {
        var target = document.getElementById('wm-parameters');
        if (target && target.scrollIntoView) target.scrollIntoView({ block: 'start', behavior: 'smooth' });
      }, 30);
    }

    function goToTab(tab) {
      navigate(MC.projectTabPath(projectId, tab));
    }

    function reloadProject(keepDraft) {
      setReloading(true);
      return API.get('/projects/' + projectId, { retries: 0 })
        .then(function (fresh) {
          if (!fresh || !fresh.id) return;
          setLocalProject(fresh);
          setBaseRevision(fresh.revision);
          syncedKeyRef.current = MC.projectSyncKey(fresh);
          if (!keepDraft && !dirtyRef.current) {
            setDraft(function (previous) {
              var next = MC.initialDraft(fresh, catalog, knownArea);
              return Object.assign({}, previous, next);
            });
          }
          if (props.onProjectChange) props.onProjectChange();
          setSaveState(function (previous) {
            if (previous.status !== 'conflict') return previous;
            return Object.assign({}, previous, { reloading: false, reloaded: true, reloadError: null, freshRevision: fresh.revision });
          });
        })
        .catch(function (error) {
          setSaveState(function (previous) {
            if (previous.status !== 'conflict') return previous;
            return Object.assign({}, previous, { reloading: false, reloaded: false, reloadError: error });
          });
        })
        .then(function () { setReloading(false); });
    }

    function handleSave() {
      if (saveState.status === 'saving' || reloading) return;
      var errors = MC.validateValues(draft.values);
      if (Object.keys(errors).length) {
        setSaveState({
          status: 'error',
          error: { name: 'ValidationError', message: 'Проверьте числовые поля: введены некорректные значения.', fieldErrors: [] },
          conflict: false
        });
        return;
      }
      if (!draft.methodCode) {
        setSaveState({ status: 'error', error: { name: 'ValidationError', message: 'Выберите методику перед сохранением.' }, conflict: false });
        return;
      }
      var params = MC.buildParameters(draft.values, {
        methodCode: draft.methodCode,
        savedPaths: MC.savedParamPaths(localProject.method_parameters)
      });
      var body = {
        method_code: draft.methodCode,
        method_version: draft.methodVersion,
        parameters: params,
        expected_revision: baseRevision
      };
      setSaveState({ status: 'saving', error: null, conflict: false });
      setSavedNotice(null);
      API.put('/projects/' + projectId + '/method', body)
        .then(function (saved) {
          var next = saved && saved.id ? saved : Object.assign({}, localProject, {
            revision: baseRevision + 1,
            selected_method_code: draft.methodCode,
            selected_method_version: draft.methodVersion,
            method_parameters: params
          });
          setLocalProject(next);
          setBaseRevision(next.revision);
          syncedKeyRef.current = MC.projectSyncKey(next);
          markDirty(false);
          setDraft(function (previous) {
            return Object.assign({}, previous, {
              methodCode: next.selected_method_code || previous.methodCode,
              methodVersion: next.selected_method_version || previous.methodVersion
            });
          });
          setSaveState({ status: 'saved', error: null, conflict: false });
          setSavedNotice({
            revision: next.revision,
            methodCode: next.selected_method_code || draft.methodCode,
            methodTitle: selectedTitle
          });
          if (window.Toast && window.Toast.push) window.Toast.push('Методика и параметры сохранены.', { tone: 'success' });
          if (props.onProjectChange) props.onProjectChange();
        })
        .catch(function (error) {
          if (API.isAbort(error)) {
            setSaveState({ status: 'idle', error: null, conflict: false });
            return;
          }
          if (MC.isRevisionConflict(error)) {
            setSaveState({ status: 'conflict', error: error, conflict: true, reloading: true, reloaded: false, reloadError: null });
            // Перечитываем проект, но введённые значения формы не теряем.
            reloadProject(true);
            return;
          }
          setSaveState({ status: 'error', error: error, conflict: false });
        });
    }

    /* ---- Loading state ---- */
    if (methodsState.loading && !methodsState.data) {
      return h(
        'div',
        { className: 'stack wm-screen', 'data-wm-screen': 'methods', 'data-wm-state': 'loading' },
        h(P.Card, null,
          h(P.LoadingBlock, { label: 'Загружаю каталог методик…' }),
          h('div', { style: { marginTop: 16 } }, h(P.SkeletonRows, { count: 6 }))
        )
      );
    }

    var persisted = String(localProject.selected_method_code || '') === String(draft.methodCode || '');
    var effectiveRevision = localProject.revision != null ? localProject.revision : project.revision;
    var idleMessage = hasParseErrors
      ? 'Исправьте ошибки в числовых полях — проверка готовности приостановлена.'
      : (!draft.methodCode ? 'Выберите методику, чтобы проверить готовность.' : undefined);

    return h(
      'div',
      { className: 'stack wm-screen', 'data-wm-screen': 'methods', 'data-wm-state': 'ready' },

      /* Hero */
      h(
        'header',
        { className: 'wm-hero' },
        h('div', { className: 'wm-hero__eyebrow' }, 'Методики и параметры расчёта'),
        h('h2', { className: 'wm-hero__title' }, 'Выберите методику и проверьте готовность'),
        h('p', { className: 'wm-hero__text' },
          'Методика определяет, какие данные и параметры нужны для расчёта. Для затратного и доходного подходов аналоги не требуются; для сравнительного достаточно ≥1 утверждённого аналога, а нерассмотренные кандидаты расчёт не блокируют. ',
          'Сохранение методики увеличивает ревизию проекта: прежние расчёты не перезаписываются и помечаются как устаревшие.'
        ),
        h('div', { className: 'wm-hero__meta' },
          h('span', { className: 'wm-chip' }, 'Ревизия проекта: ', h('strong', { className: 'mono' }, U.fmtRevision(effectiveRevision))),
          h('span', { className: 'wm-chip' }, 'В форме: ', h('strong', null, selectedTitle || '—')),
          h('span', { className: 'wm-chip' }, 'В проекте: ',
            h('strong', null,
              localProject.selected_method_code
                ? (persisted ? selectedTitle : (MC.findMethod(catalog, localProject.selected_method_code) || {}).name || localProject.selected_method_code)
                : 'не сохранена')
          )
        )
      ),

      methodsState.error
        ? h(P.ProblemBanner, {
            error: methodsState.error,
            title: 'Не удалось загрузить каталог методик',
            description: MC.errorDetailText(methodsState.error) + ' Доступна методика по умолчанию; повторите загрузку каталога.',
            onRetry: methodsState.reload
          })
        : null,

      /* Methods cards */
      h(
        'section',
        { 'aria-labelledby': 'wm-methods-heading', className: 'wm-section' },
        h('div', { className: 'wm-section__head' },
          h('h2', { id: 'wm-methods-heading', className: 'wm-section__title' }, 'Доступные методики'),
          h('span', { className: 'wm-section__meta' }, items.length ? 'В каталоге: ' + items.length : '')
        ),
        items.length
          ? h('div', { className: 'wm-method-grid' }, items.map(function (method) {
              return h(MethodCard, {
                key: method.code,
                method: method,
                selected: method.code === draft.methodCode,
                persisted: method.code === localProject.selected_method_code,
                onSelect: handleSelectMethod
              });
            }))
          : h(P.Card, null,
              methodsState.refreshing
                ? h(P.LoadingBlock, { label: 'Загружаю каталог методик…' })
                : h(P.EmptyState, {
                    icon: 'book-open',
                    title: 'Каталог методик недоступен',
                    text: 'Сервер не вернул список методик. Проверьте соединение и повторите загрузку; выбор по умолчанию — сравнительный подход.',
                    action: h(P.Button, { variant: 'secondary', onClick: methodsState.reload }, 'Повторить загрузку')
                  })
            )
      ),

      /* Parameters + readiness columns */
      h(
        'div',
        { className: 'wm-layout' },
        h(
          'section',
          { className: 'wm-params-card', id: 'wm-parameters', 'aria-labelledby': 'wm-params-heading' },
          h('div', { className: 'wm-params-card__head' },
            h('div', null,
              h('h2', { id: 'wm-params-heading', className: 'wm-section__title' }, 'Параметры методики'),
              h('p', { className: 'wm-params-card__subtitle' },
                selectedTitle,
                ' · v' + selectedMethodVersion,
                h('span', { className: 'mono wm-params-card__code' }, ' ' + draft.methodCode)
              )
            ),
            selectedMethod && selectedMethod.status
              ? h(P.Badge, { tone: 'neutral' }, 'статус: ' + selectedMethod.status)
              : null
          ),
          h(
            'div',
            { className: 'wm-params-card__body' },
            !persisted
              ? h('p', { className: 'wm-params-card__hint', role: 'status' },
                  'Выбранная в форме методика ещё не сохранена в проекте. Нажмите «Сохранить методику и параметры», чтобы зафиксировать выбор.')
              : null,
            h(MC.ParameterFields, {
              methodCode: draft.methodCode,
              values: draft.values,
              errors: parseErrors,
              onChange: handleFieldChange,
              idPrefix: 'wm'
            }),
            hasParseErrors
              ? h(P.Banner, { tone: 'warning', title: 'Проверьте числовые поля' },
                  'Некоторые значения не являются числами. Исправьте выделенные поля — до этого проверка готовности не запускается, а сохранение недоступно.')
              : null
          )
        ),
        h(
          'aside',
          { className: 'wm-side', 'aria-label': 'Готовность к расчёту' },
          h(MC.ReadinessPanel, {
            data: readiness.data,
            status: readiness.status,
            error: readiness.error,
            signature: readiness.dataKey,
            onRetry: readiness.reload,
            onAction: goToTab,
            idleMessage: idleMessage
          }),
          h('p', { className: 'wm-side__hint' },
            'Готовность пересчитывается автоматически через ~0,4 с после изменения методики или параметров. Без успешной проверки запуск расчёта недоступен; просмотр и ввод при этом не блокируются.')
        )
      ),

      /* Save / conflict / error messages */
      saveState.status === 'conflict'
        ? h(P.Banner, {
            tone: 'warning',
            title: 'Конфликт версий: данные уже изменились — сохранение не выполнено',
            actions: [
              h(P.Button, {
                key: 'reload',
                variant: 'secondary',
                size: 'sm',
                iconLeft: h(P.Icon, { name: 'rotate-ccw', size: 15 }),
                onClick: function () { reloadProject(true); },
                loading: reloading || saveState.reloading
              }, 'Перечитать данные'),
              saveState.reloaded
                ? h(P.Button, {
                    key: 'retry',
                    variant: 'primary',
                    size: 'sm',
                    iconLeft: h(P.Icon, { name: 'save', size: 15 }),
                    onClick: handleSave,
                    loading: saveState.status === 'saving'
                  }, 'Повторить сохранение')
                : null,
              h(P.Button, {
                key: 'dismiss',
                variant: 'ghost',
                size: 'sm',
                onClick: function () { setSaveState({ status: 'idle', error: null, conflict: false }); }
              }, 'Закрыть')
            ]
          },
            h('div', null,
              h('div', null, MC.errorDetailText(saveState.error)),
              h('div', { className: 'wm-conflict__note' },
                saveState.reloading
                  ? 'Перечитываю данные проекта…'
                  : saveState.reloaded
                    ? 'Данные проекта перечитаны: актуальная ревизия r' + saveState.freshRevision + '. Введённые параметры сохранены в форме — проверьте изменения и повторите сохранение.'
                    : saveState.reloadError
                      ? 'Не удалось перечитать проект: ' + MC.errorDetailText(saveState.reloadError) + ' Введённые параметры сохранены в форме.'
                      : 'Введённые параметры сохранены в форме. Перечитайте данные проекта и повторите сохранение.'
              )
            )
          )
        : null,
      saveState.status === 'error'
        ? h(P.ProblemBanner, {
            error: saveState.error,
            title: 'Не удалось сохранить методику',
            description: MC.errorDetailText(saveState.error),
            onDismiss: function () { setSaveState({ status: 'idle', error: null, conflict: false }); }
          })
        : null,

      /* Sticky-ish action bar */
      h(
        'div',
        { className: 'wm-savebar', 'data-wm-save-state': saveState.status },
        h('div', { className: 'wm-savebar__info' },
          h('div', { className: 'wm-savebar__title' },
            saveState.status === 'saving'
              ? 'Сохраняю методику и параметры…'
              : saveState.status === 'saved'
                ? 'Методика и параметры сохранены'
                : dirty
                  ? 'Есть несохранённые изменения'
                  : 'Методика и параметры синхронизированы с проектом'
          ),
          saveState.status === 'saved' && savedNotice
            ? h('div', { className: 'wm-savebar__hint', role: 'status' },
                'Ревизия проекта увеличена до r' + savedNotice.revision + '. Методика «' + (savedNotice.methodTitle || savedNotice.methodCode) + '» зафиксирована. ' +
                'Прежние расчёты не перезаписаны: если они были, они помечены как устаревшие — выполните новый расчёт.')
            : h('div', { className: 'wm-savebar__hint' },
                'Сохранение фиксирует выбранную методику и параметры и увеличивает ревизию проекта. Расчёт запускается отдельно — на вкладке «Расчёт».')
        ),
        h('div', { className: 'wm-savebar__actions' },
          h(P.Button, {
            variant: 'secondary',
            iconLeft: h(P.Icon, { name: 'calculator', size: 16 }),
            onClick: function () { navigate('/projects/' + projectId + '/calculation'); },
            'data-wm-go-calculation': 'true'
          }, 'Перейти к расчёту'),
          h(P.Button, {
            variant: 'primary',
            iconLeft: h(P.Icon, { name: 'save', size: 16 }),
            onClick: handleSave,
            loading: saveState.status === 'saving',
            disabled: saveState.status === 'saving' || hasParseErrors || !draft.methodCode,
            'data-wm-save': 'true'
          }, 'Сохранить методику и параметры')
        )
      )
    );
  }

  window.ProjectMethods = ProjectMethods;
})();
