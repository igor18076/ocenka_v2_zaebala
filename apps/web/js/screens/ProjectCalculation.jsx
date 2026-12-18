/* =====================================================================
   Calculation tab: run (202 + job), transparent steps, approaches,
   approval, version history.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var Jobs = window.Jobs;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var STEP_KEYS = ['formula', 'expression', 'description', 'inputs', 'result', 'value', 'unit', 'units', 'currency', 'name', 'label'];

  function StepRow(props) {
    var step = props.step || {};
    var index = props.index;
    var extra = Object.keys(step).filter(function (key) { return STEP_KEYS.indexOf(key) === -1; });

    var formula = step.formula || step.expression || step.description || step.name || step.label;
    var inputs = step.inputs;
    var result = step.result != null ? step.result : step.value;
    var units = step.unit || step.units || (step.currency ? step.currency : '');
    var resultCurrency = step.currency && units !== step.currency ? step.currency : '';

    return h(
      'tr',
      null,
      h('td', { className: 'mono' }, String(index + 1)),
      h(
        'td',
        { style: { overflowWrap: 'anywhere' } },
        formula ? h('span', null, String(formula)) : h('span', { className: 'muted' }, '—'),
        extra.length
          ? h(
              'details',
              { style: { marginTop: 4 } },
              h('summary', { className: 'small muted', style: { cursor: 'pointer' } }, 'Дополнительные поля'),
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
        { style: { overflowWrap: 'anywhere' } },
        inputs == null
          ? h('span', { className: 'muted' }, '—')
          : typeof inputs === 'object'
            ? h(
                'div',
                { className: 'score-explanation' },
                U.objectEntries(inputs).map(function (entry) {
                  var text = entry.value != null && typeof entry.value === 'object' ? U.asText(entry.value) : U.valueSummary(entry.value);
                  return h('span', { key: entry.key, className: 'score-explanation__item' }, entry.label + ': ' + text);
                })
              )
            : h('span', null, String(inputs))
      ),
      h('td', { className: 'mono', style: { textAlign: 'right' } }, result == null ? '—' : typeof result === 'object' ? U.valueSummary(result) : U.fmtNumber(result, 4)),
      h('td', { className: 'mono' }, units || resultCurrency || '—')
    );
  }

  function ApproachCard(props) {
    var approach = props.approach || {};
    var title = approach.name || approach.approach || approach.method || approach.code || 'Подход';
    var weight = approach.weight != null ? approach.weight : approach.share;
    var value = approach.value != null ? approach.value : approach.result;
    var note = approach.note || approach.comment || approach.rationale;
    var known = ['name', 'approach', 'method', 'code', 'weight', 'share', 'value', 'result', 'note', 'comment', 'rationale', 'currency'];
    var extra = Object.keys(approach).filter(function (key) { return known.indexOf(key) === -1; });

    return h(
      P.Card,
      { title: U.humanLabel(U.APPROACH, title, title) },
      h(P.DetailList, {
        items: [
          { label: 'Стоимость', value: value == null ? null : U.fmtMoney(value, approach.currency) },
          { label: 'Вес', value: weight == null ? null : U.fmtNumber(weight, 2) + '%' },
          { label: 'Комментарий', value: note }
        ]
      }),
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

  function ProjectCalculation(props) {
    var project = props.project;
    var projectId = props.projectId;
    var canApprove = AppStore.can('calculation.approve');
    var [selectedId, setSelectedId] = React.useState(null);
    var [runOpen, setRunOpen] = React.useState(false);
    var [jobId, setJobId] = React.useState(null);
    var [jobError, setJobError] = React.useState(null);
    var [approveFor, setApproveFor] = React.useState(null);

    var calculationsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/calculations', { signal: signal }); },
      [projectId]
    );
    var methodsState = Forms.useAsync(
      function (signal) { return API.get('/knowledge/methods', { signal: signal, retries: 0 }).catch(function () { return { items: [] }; }); },
      []
    );

    var calculations = (calculationsState.data && calculationsState.data.items) || [];
    var selected = null;
    if (calculations.length) {
      selected =
        calculations.find(function (item) { return item.id === selectedId; }) ||
        calculations[0];
    }

    React.useEffect(function () {
      if (selectedId && !calculations.some(function (item) { return item.id === selectedId; })) setSelectedId(null);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [calculationsState.data]);

    var result = (selected && selected.result) || null;
    var steps = (result && Array.isArray(result.steps) && result.steps) || [];
    var approaches = (result && Array.isArray(result.approaches) && result.approaches) || [];
    var warnings = (result && Array.isArray(result.warnings) && result.warnings) || [];

    var historyColumns = [
      {
        key: 'revision',
        header: 'Ревизия',
        width: 90,
        render: function (item) { return h('span', { className: 'mono' }, U.fmtRevision(item.revision)); }
      },
      {
        key: 'method',
        header: 'Методика',
        width: 220,
        render: function (item) {
          return h(
            'div',
            null,
            h('div', { className: 'mono small' }, item.method_code || '—'),
            h('div', { className: 'small muted' }, 'версия ' + (item.method_version == null ? '—' : item.method_version))
          );
        }
      },
      {
        key: 'value',
        header: 'Результат',
        width: 190,
        align: 'right',
        render: function (item) {
          var value = item.result && item.result.value != null ? item.result.value : null;
          return h('span', { className: 'mono strong' }, value == null ? '—' : U.fmtMoney(value, item.result.currency));
        }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 130,
        render: function (item) { return h(P.StatusPill, { kind: 'calculation', status: item.status }); }
      },
      {
        key: 'created_at',
        header: 'Создан',
        width: 160,
        render: function (item) { return h('span', { className: 'small' }, U.fmtDateTime(item.created_at)); }
      },
      {
        key: 'actions',
        header: '',
        width: 120,
        align: 'right',
        render: function (item) {
          return h(
            P.Button,
            {
              variant: item.id === (selected && selected.id) ? 'primary' : 'secondary',
              size: 'sm',
              onClick: function () { setSelectedId(item.id); }
            },
            'Открыть'
          );
        }
      }
    ];

    return h(
      'div',
      { className: 'stack' },
      h(
        'div',
        { className: 'grid-2', style: { alignItems: 'start' } },
        h(
          P.Card,
          {
            title: 'Расчёт',
            actions: [
              h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: calculationsState.reload, loading: calculationsState.refreshing }, 'Обновить'),
              h(P.Button, { key: 'run', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'calculator', size: 15 }), onClick: function () { setRunOpen(true); } }, 'Выполнить расчёт')
            ]
          },
          h(
            'p',
            { className: 'small muted', style: { marginTop: 0 } },
            'Расчёт запускается фоновой задачей по утверждённым фактам и аналогам текущей ревизии. Результат фиксируется с версией методики и хешем входов.'
          ),
          h(P.DetailList, {
            items: [
              { label: 'Всего расчётов', value: calculations.length },
              { label: 'Утверждено', value: calculations.filter(function (item) { return item.status === 'approved'; }).length },
              { label: 'Текущая ревизия проекта', value: U.fmtRevision(project.revision), mono: true }
            ]
          }),
          canApprove ? null : h('div', { style: { marginTop: 12 } }, h(P.Banner, { tone: 'info' }, 'Утверждение расчёта доступно пользователю с правом calculation.approve.'))
        ),
        h(
          P.Card,
          { title: 'Контроль версий' },
          h(
            'p',
            { className: 'small muted', style: { marginTop: 0 } },
            'Новый расчёт не перезаписывает предыдущий: старые версии остаются в истории со статусом «Устарел». Утверждённый расчёт блокируется от изменений.'
          ),
          selected
            ? h(P.Badge, { tone: selected.status === 'approved' ? 'success' : 'info', pill: true, dot: true }, 'Выбран: ' + U.fmtRevision(selected.revision) + ' · ' + U.humanLabel(U.CALC_STATUS, selected.status))
            : h('span', { className: 'small muted' }, 'Расчётов ещё нет.')
        )
      ),

      jobError ? h(P.ProblemBanner, { error: jobError, title: 'Ошибка запуска расчёта', onDismiss: function () { setJobError(null); } }) : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Расчёт стоимости',
            onSuccess: function () {
              window.Toast.push('Расчёт завершён. Проверьте шаги и утвердите результат.', { tone: 'success' });
              calculationsState.reload();
              setJobId(null);
            },
            onFailure: function () { calculationsState.reload(); }
          })
        : null,

      calculationsState.error
        ? h(P.ProblemBanner, { error: calculationsState.error, onRetry: calculationsState.reload })
        : selected
          ? h(
              P.Card,
              {
                title: 'Результат расчёта ' + U.fmtRevision(selected.revision),
                actions: [
                  h(P.StatusPill, { key: 'status', kind: 'calculation', status: selected.status }),
                  canApprove && selected.status !== 'approved'
                    ? h(
                        P.Button,
                        { key: 'approve', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'badge-check', size: 15 }), onClick: function () { setApproveFor(selected); } },
                        'Утвердить расчёт'
                      )
                    : null
                ]
              },
              h(
                'div',
                { className: 'row row--between', style: { alignItems: 'flex-end', marginBottom: 16 } },
                h(
                  'div',
                  null,
                  h('div', { className: 'small muted' }, 'Итоговая стоимость'),
                  h('div', { className: 'result-value' }, result && result.value != null ? U.fmtMoney(result.value, result.currency) : '—')
                ),
                h(P.DetailList, {
                  items: [
                    { label: 'Методика', value: selected.method_code, mono: true },
                    { label: 'Версия методики', value: selected.method_version },
                    { label: 'Ревизия проекта', value: U.fmtRevision(project.revision) },
                    { label: 'Утверждён', value: selected.approved_at ? U.fmtDateTime(selected.approved_at) : 'Нет' }
                  ]
                })
              ),
              warnings.length
                ? h(P.Banner, { tone: 'warning', title: 'Предупреждения расчёта' }, h('ul', { style: { margin: 0, paddingLeft: 18 } }, warnings.map(function (warning, index) { return h('li', { key: index }, String(warning)); })))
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
                        { className: 'ock-table ock-table--num' },
                        h('caption', { className: 'visually-hidden' }, 'Шаги расчёта: формула, входы, результат, единицы'),
                        h(
                          'thead',
                          null,
                          h(
                            'tr',
                            null,
                            h('th', { scope: 'col', style: { width: 50 } }, '#'),
                            h('th', { scope: 'col' }, 'Формула'),
                            h('th', { scope: 'col', style: { width: 300 } }, 'Входы'),
                            h('th', { scope: 'col', style: { width: 140, textAlign: 'right' } }, 'Результат'),
                            h('th', { scope: 'col', style: { width: 90 } }, 'Единицы')
                          )
                        ),
                        h('tbody', null, steps.map(function (step, index) { return h(StepRow, { key: index, step: step, index: index }); }))
                      )
                    )
                  : h(P.EmptyState, {
                      icon: 'list-ordered',
                      title: 'Сервер не вернул шаги расчёта',
                      text: 'Результат получен, но прозрачные шаги (formula/inputs/result) отсутствуют в ответе. Это ограничение реализации API, а не отсутствие данных в интерфейсе.'
                    })
              ),
              approaches.length
                ? h(
                    'div',
                    { style: { marginTop: 18 } },
                    h('h3', { className: 'ock-card__title', style: { marginBottom: 10 } }, 'Подходы и согласование'),
                    h(
                      'div',
                      { className: 'grid-3' },
                      approaches.map(function (approach, index) { return h(ApproachCard, { key: index, approach: approach }); })
                    )
                  )
                : h('div', { style: { marginTop: 18 } }, h(P.EmptyState, { icon: 'waypoints', title: 'Подходы не переданы', text: 'Ответ расчёта не содержит блока approaches.' }))
            )
          : h(
              P.Card,
              null,
              h(P.EmptyState, {
                icon: 'calculator',
                title: 'Расчётов пока нет',
                text: 'Утвердите факты и аналоги, затем выполните расчёт. Первый расчёт появится здесь с шагами и историей версий.',
                action: h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'play', size: 16 }), onClick: function () { setRunOpen(true); } }, 'Выполнить расчёт')
              })
            ),

      calculations.length
        ? h(
            P.Card,
            { title: 'История расчётов', actions: h(P.Badge, { tone: 'neutral' }, String(calculations.length)) },
            h(P.Table, {
              caption: 'История расчётов проекта',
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
        projectRevision: project.revision,
        projectStatus: project.status,
        onProjectChange: props.onProjectChange,
        methods: (methodsState.data && methodsState.data.items) || [],
        onClose: function () { setRunOpen(false); },
        onStarted: function (accepted) {
          setRunOpen(false);
          setJobError(null);
          if (accepted && accepted.job_id) setJobId(accepted.job_id);
          else setJobError({ name: 'ApiError', message: 'Сервер не вернул job_id.', status: 202 });
        },
        onError: function (error) { setJobError(error); }
      }),

      h(ApproveCalculationModal, {
        calculation: approveFor,
        projectRevision: project.revision,
        onProjectChange: props.onProjectChange,
        onClose: function () { setApproveFor(null); },
        onDone: function () {
          setApproveFor(null);
          calculationsState.reload();
          props.onProjectChange();
        }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Run calculation                                                    */
  /* ------------------------------------------------------------------ */

  // Каталог /knowledge/methods отдаёт active_version + versions[], а не
  // плоское поле version (см. valuation/internal/api/dto.go). Берём активную
  // версию, иначе максимальную из versions, иначе 1.
  function methodActiveVersion(method) {
    if (!method) return 1;
    var active = Number(method.active_version);
    if (isFinite(active) && active > 0) return active;
    if (Array.isArray(method.versions) && method.versions.length) {
      var max = 0;
      method.versions.forEach(function (v) { var n = Number(v && v.version); if (isFinite(n) && n > max) max = n; });
      if (max > 0) return max;
    }
    return 1;
  }

  function RunCalculationModal(props) {
    var methods = props.methods || [];
    var form = Forms.useForm({
      key: 'run-calculation',
      initial: { method_code: methods[0] ? methods[0].code : '', method_version: methods[0] ? String(methodActiveVersion(methods[0])) : '1' },
      validate: function (values) {
        return Forms.collect(
          ['method_code', Forms.required(values.method_code, 'Укажите код методики.')],
          ['method_version', Forms.integer(values.method_version, 1)]
        );
      },
      onSubmit: async function (values) {
        var payload = { method_code: values.method_code.trim(), expected_revision: props.projectRevision };
        if (values.method_version !== '') payload.method_version = Number(values.method_version);
        var accepted = await API.post('/projects/' + props.projectId + '/calculations', payload);
        if (!accepted || !accepted.job_id) {
          throw new API.ApiError({ code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' }, { status: 202 });
        }
        props.onStarted(accepted);
        return accepted;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset({ method_code: methods[0] ? methods[0].code : '', method_version: methods[0] ? String(methodActiveVersion(methods[0])) : '1' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    var methodOptions = methods.map(function (method) {
      return { value: method.code, label: method.name + ' (' + method.code + ', v' + methodActiveVersion(method) + ')' };
    });
    var selectedMethod = methods.filter(function (m) { return m.code === form.values.method_code; })[0] || methods[0] || null;
    var availableVersions = selectedMethod && Array.isArray(selectedMethod.versions)
      ? selectedMethod.versions.map(function (v) { return v && v.version; }).filter(function (v) { return v != null; }).sort(function (a, b) { return Number(a) - Number(b); })
      : [];
    var methodVersionHint = selectedMethod
      ? ('Активная версия: v' + methodActiveVersion(selectedMethod) + (availableVersions.length ? '. Доступны: ' + availableVersions.map(function (v) { return 'v' + v; }).join(', ') : '') + '.')
      : 'Версия из каталога методик.';
    var projectStatus = String(props.projectStatus || '');
    var statusHint = '';
    if (projectStatus === 'DRAFT' || projectStatus === 'EVIDENCE_REVIEW') {
      statusHint = 'Проект в статусе «' + (projectStatus === 'DRAFT' ? 'Черновик' : 'Проверка фактов') + '». Расчёт станет доступен после того, как вы добавите и утвердите факты, а затем рассмотрите всех аналогов-кандидатов (утвердить или отклонить).';
    } else if (projectStatus === 'COMPARABLE_REVIEW') {
      statusHint = 'Проект на этапе проверки аналогов. Чтобы запустить расчёт, утвердите хотя бы один аналог и рассмотрите всех оставшихся кандидатов (утвердить или отклонить).';
    }

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Выполнить расчёт',
        subtitle: 'Задача выполняется на сервере; результат появится в истории версий.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'run', variant: 'primary', onClick: form.submit, loading: form.submitting, iconLeft: h(P.Icon, { name: 'play', size: 16 }) }, 'Запустить расчёт')
        ]
      },
      statusHint
        ? h(P.Banner, { tone: 'info', title: 'Расчёт пока недоступен' }, statusHint)
        : null,
      form.banner
        ? h(React.Fragment, null,
            h(Forms.ConflictPanel, {
              error: form.banner,
              revision: props.projectRevision,
              onReload: function () {
                // Перечитываем проект (ревизия), но модалку не закрываем:
                // пользователь сразу повторяет отправку уже с актуальной r.
                form.clearBanner();
                if (props.onProjectChange) props.onProjectChange();
              }
            }),
            !form.banner.conflict
              ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
              : null
          )
        : null,
      methods.length
        ? h(P.Select, {
            id: 'calc-method',
            label: 'Методика',
            required: true,
            value: form.values.method_code,
            onChange: function (event) {
              var nextCode = event.target.value;
              form.setField('method_code', nextCode);
              var nextMethod = methods.filter(function (m) { return m.code === nextCode; })[0];
              if (nextMethod) form.setField('method_version', String(methodActiveVersion(nextMethod)));
            },
            error: form.errors.method_code,
            options: methodOptions
          })
        : h(P.Input, {
            id: 'calc-method',
            label: 'Код методики',
            required: true,
            value: form.values.method_code,
            onChange: function (event) { form.setField('method_code', event.target.value); },
            error: form.errors.method_code,
            hint: 'Каталог методик недоступен — введите код вручную.'
          }),
      h(P.Input, {
        id: 'calc-method-version',
        label: 'Версия методики',
        value: form.values.method_version,
        onChange: function (event) { form.setField('method_version', event.target.value); },
        error: form.errors.method_version,
        inputMode: 'numeric',
        hint: methodVersionHint
      }),
      h(P.Input, {
        id: 'calc-expected-revision',
        label: 'Ожидаемая ревизия проекта',
        value: String(props.projectRevision),
        readOnly: true,
        className: 'mono',
        hint: 'При изменении проекта сервер вернёт 409 — расчёт не будет выполнен по устаревшим данным.'
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Approve calculation                                                */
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
          h(P.Button, { key: 'approve', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Утвердить расчёт')
        ]
      },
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
