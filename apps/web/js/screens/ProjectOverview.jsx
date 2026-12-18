/* =====================================================================
   Project overview: project card, object of valuation, assignment.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var ASSET_KIND_OPTIONS = Object.keys(U.ASSET_KIND).map(function (kind) {
    return { value: kind, label: U.ASSET_KIND[kind] };
  });

  function ProjectOverview(props) {
    var project = props.project;
    var canWrite = AppStore.writeAccess();

    var membersState = Forms.useAsync(
      function (signal) {
        var me = AppStore.get().me;
        var org = me && me.active_organization;
        if (!org) return Promise.resolve({ items: [] });
        return API.get('/organizations/' + org.id + '/members', { signal: signal, retries: 0 }).catch(function (error) {
          if (error.status === 403 || error.status === 404) return { items: [] };
          throw error;
        });
      },
      []
    );

    return h(
      'div',
      { className: 'stack' },
      h(
        'div',
        { className: 'grid-2', style: { alignItems: 'start' } },
        h(ReadinessCard, { project: project }),
        h(ValuationSummaryCard, { project: project })
      ),
      h(
        'div',
        { className: 'grid-2', style: { alignItems: 'start' } },
        h(ProjectCard, {
          project: project,
          members: (membersState.data && membersState.data.items) || [],
          canWrite: canWrite,
          onSaved: props.onProjectChange,
          navigate: props.navigate
        }),
        h(AssignmentCard, { project: project, canWrite: canWrite, onSaved: props.onProjectChange })
      ),
      h(AssetsCard, { project: project, canWrite: canWrite, onSaved: props.onProjectChange })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Readiness (готовность к отчёту: CTL-09 / INT-01)                   */
  /* ------------------------------------------------------------------ */

  function ReadinessCard(props) {
    var [data, setData] = React.useState(null);
    var [error, setError] = React.useState(null);

    React.useEffect(function () {
      var controller = new AbortController();
      API.get('/projects/' + props.project.id + '/checklist', { signal: controller.signal, retries: 0 })
        .then(function (result) { setData(result); })
        .catch(function (loadError) {
          if (API.isAbort(loadError)) return;
          setError(loadError);
        });
      return function () { controller.abort(); };
    }, [props.project.id, props.project.revision]);

    if (error) return null;
    if (!data) return null;

    var tone = data.ready_for_finalize ? 'success' : (data.percent >= 50 ? 'warning' : 'neutral');

    return h(
      P.Card,
      {
        title: 'Готовность к отчёту',
        subtitle: 'Вычисляется по данным проекта: пункты нельзя отметить вручную в обход проверок.',
        actions: h(P.Badge, { tone: data.ready_for_finalize ? 'success' : 'warning' },
          data.ready_for_finalize ? 'Готов к финализации' : data.percent + ' %')
      },
      h('div', { style: { display: 'grid', gap: 12 } },
        h(P.ProgressBar, { value: data.percent, tone: tone, label: 'Заполнено ' + data.done + ' из ' + data.total }),
        h('ul', { className: 'stack', style: { listStyle: 'none', margin: 0, padding: 0, gap: 6 } },
          (data.items || []).map(function (item) {
            return h('li', {
              key: item.code,
              className: 'row',
              style: { gap: 8, alignItems: 'flex-start', opacity: item.done ? 1 : 0.85 }
            },
              h(P.Icon, { name: item.done ? 'check-circle-2' : 'circle', size: 16 }),
              h('div', null,
                h('div', { className: item.done ? 'strong' : '' }, item.title, item.required ? null : h('span', { className: 'muted small' }, ' · необязательно')),
                item.done ? null : h('div', { className: 'small muted' }, item.hint)));
          })))
    );
  }

  /* ------------------------------------------------------------------ */
  /* Сводка стоимости (CTL-10): последний утверждённый расчёт           */
  /* ------------------------------------------------------------------ */

  var APPROACH_LABEL = {
    comparative: 'Сравнительный подход',
    income: 'Доходный подход',
    cost: 'Затратный подход',
    combined: 'Комбинированный подход'
  };

  function ValuationSummaryCard(props) {
    var state = Forms.useAsync(
      function (signal) {
        return API.get('/projects/' + props.project.id + '/calculations', { signal: signal, retries: 0 });
      },
      [props.project.id, props.project.revision]
    );

    if (!state.data) return null;
    var approved = (state.data.items || []).filter(function (item) { return item.status === 'approved'; });
    approved.sort(function (a, b) { return String(b.created_at || '').localeCompare(String(a.created_at || '')); });
    var currentApproved = approved.filter(function (item) { return item.revision === props.project.revision; });
    var latest = currentApproved[0] || null;
    var staleApproved = latest ? null : (approved[0] || null);
    var shown = latest || staleApproved;
    var result = (shown && shown.result) || {};
    var currency = result.currency || 'RUB';
    var approach = APPROACH_LABEL[result.approach] || APPROACH_LABEL[latest && latest.method_code] || (latest && latest.method_code) || '';

    var meta = [];
    if (result.value_per_m2) meta.push(U.fmtMoney(result.value_per_m2, currency) + ' / м²');
    if (shown && shown.approved_at) meta.push('утверждён ' + U.fmtDateTime(shown.approved_at));

    return h(
      P.Card,
      {
        title: 'Стоимость объекта',
        subtitle: latest
          ? 'Последний утверждённый расчёт текущей ревизии.'
          : (staleApproved
              ? 'Утверждённый расчёт относится к ревизии r' + staleApproved.revision + ', текущая — r' + props.project.revision + '. Требуется новый расчёт.'
              : 'Показывается после утверждения расчёта.'),
        actions: latest
          ? h(P.Badge, { tone: 'success' }, 'Утверждён')
          : (staleApproved ? h(P.Badge, { tone: 'warning' }, 'Устарел · r' + staleApproved.revision) : h(P.Badge, { tone: 'outline' }, 'Нет расчёта'))
      },
      shown
        ? h('div', { style: { display: 'grid', gap: 8 } },
            h('div', { style: { fontSize: 26, fontWeight: 700, letterSpacing: '-0.02em' } },
              U.fmtMoney(result.value, currency)),
            h('div', { className: 'small muted' }, approach),
            staleApproved ? h(P.Banner, { tone: 'warning', title: 'Расчёт устарел' }, 'Показана предыдущая утверждённая версия; она не является актуальной для текущей ревизии проекта. Выполните и утвердите новый расчёт.') : null,
            h('div', { className: 'row', style: { gap: 14, flexWrap: 'wrap' } },
              meta.map(function (text, index) {
                return h('span', { key: index, className: 'small muted' }, text);
              })))
        : h(P.EmptyState, {
            title: 'Расчёт ещё не утверждён',
            text: 'Выполните расчёт на вкладке «Расчёт» и утвердите его — стоимость появится здесь.'
          })
    );
  }
  /* ------------------------------------------------------------------ */
  /* Project card (title / assignee / archive)                          */
  /* ------------------------------------------------------------------ */

  function ProjectCard(props) {
    var project = props.project;
    var form = Forms.useForm({
      key: 'project-' + project.id,
      initial: {
        title: project.title || '',
        assignee_id: project.assignee_id || '',
        archived: project.status === 'ARCHIVED'
      },
      validate: function (values) {
        return Forms.collect(
          ['title', Forms.required(values.title, 'Укажите название проекта.') || Forms.maxLen(values.title, 300, 'Название не длиннее 300 символов.')],
          ['assignee_id', values.assignee_id && !U.isUuid(values.assignee_id) ? 'Ответственный должен быть указан UUID.' : '']
        );
      },
      onSubmit: async function (values) {
        var payload = { expected_revision: project.revision };
        var trimmed = values.title.trim();
        if (trimmed !== (project.title || '')) payload.title = trimmed;
        if (values.assignee_id && values.assignee_id !== (project.assignee_id || '')) payload.assignee_id = values.assignee_id;
        if (values.archived !== (project.status === 'ARCHIVED')) payload.archived = values.archived;
        if (Object.keys(payload).length === 1) {
          window.Toast.push('Изменений нет: сохранять нечего.', { tone: 'default' });
          return { keepDirty: false };
        }
        var saved = await API.patch('/projects/' + project.id, payload);
        window.Toast.push('Карточка проекта сохранена.', { tone: 'success' });
        props.onSaved();
        return saved;
      }
    });

    var reloadAfterConflictRef = React.useRef(false);
    React.useEffect(function () {
      if (!reloadAfterConflictRef.current) return;
      reloadAfterConflictRef.current = false;
      form.reset({
        title: project.title || '',
        assignee_id: project.assignee_id || '',
        archived: project.status === 'ARCHIVED'
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [project.revision]);

    var memberOptions = [{ value: '', label: 'Не назначать' }].concat(
      (props.members || []).map(function (member) {
        return { value: member.id, label: member.display_name || member.email };
      })
    );
    var assigneeKnown = (props.members || []).some(function (member) { return member.id === project.assignee_id; });
    if (project.assignee_id && !assigneeKnown) {
      memberOptions.push({ value: project.assignee_id, label: 'Текущий ответственный (' + U.shortId(project.assignee_id, 8) + ')' });
    }

    return h(
      P.Card,
      {
        title: 'Карточка проекта',
        actions: h(P.Badge, { tone: 'outline', className: 'mono' }, U.fmtRevision(project.revision))
      },
      h(
        'form',
        { onSubmit: form.handleSubmit, noValidate: true },
        h(
          'div',
          { className: 'stack--tight', style: { display: 'flex', flexDirection: 'column', gap: 12 } },
          form.banner
            ? h(
                React.Fragment,
                null,
                h(Forms.ConflictPanel, {
                  error: form.banner,
                  revision: project.revision,
                  onReload: function () {
                    reloadAfterConflictRef.current = true;
                    props.onSaved();
                  }
                }),
                !form.banner.conflict
                  ? h(P.ProblemBanner, {
                      error: {
                        name: 'ApiError',
                        message: form.banner.message,
                        traceId: form.banner.traceId,
                        status: form.banner.status,
                        code: form.banner.code,
                        fieldErrors: form.banner.fieldErrors
                      },
                      onDismiss: form.clearBanner
                    })
                  : null
              )
            : null,
          h(P.Input, {
            id: 'overview-title',
            label: 'Название проекта',
            required: true,
            value: form.values.title,
            onChange: function (event) { form.setField('title', event.target.value); },
            error: form.errors.title,
            disabled: !props.canWrite || form.submitting,
            maxLength: 300
          }),
          h(P.Select, {
            id: 'overview-assignee',
            label: 'Ответственный',
            value: form.values.assignee_id,
            onChange: function (event) { form.setField('assignee_id', event.target.value); },
            error: form.errors.assignee_id,
            disabled: !props.canWrite || form.submitting,
            options: memberOptions,
            hint: !props.canWrite
              ? 'Нет прав на изменение проекта.'
              : 'Пустое значение не снимает ответственного: контракт не поддерживает null. Выберите другого сотрудника.'
          }),
          h(
            'label',
            { className: 'ock-check', 'data-disabled': !props.canWrite || form.submitting ? 'true' : 'false' },
            h('input', {
              type: 'checkbox',
              checked: !!form.values.archived,
              disabled: !props.canWrite || form.submitting,
              onChange: function (event) { form.setField('archived', event.target.checked); }
            }),
            h('span', { className: 'ock-check__box', 'aria-hidden': 'true' }, h(P.Icon, { name: 'check', size: 13, strokeWidth: 3 })),
            h('span', { className: 'ock-check__label' }, 'Проект в архиве')
          ),
          h(
            'div',
            { className: 'row row--between' },
            h(
              'div',
              { className: 'small muted' },
              'ID: ',
              h('span', { className: 'mono' }, project.id)
            ),
            h(
              Forms.FormActions,
              null,
              form.dirty
                ? h(P.Button, { variant: 'ghost', onClick: function () { form.reset(); }, disabled: form.submitting }, 'Отменить правки')
                : null,
              props.canWrite
                ? h(P.Button, { type: 'submit', variant: 'primary', loading: form.submitting, iconLeft: h(P.Icon, { name: 'save', size: 16 }) }, 'Сохранить проект')
                : h(P.Badge, { tone: 'neutral' }, 'Только просмотр')
            )
          )
        )
      ),
      h(
        'dl',
        { className: 'kv', style: { marginTop: 16 } },
        h('dt', null, 'Статус'),
        h('dd', null, h(P.StatusPill, { kind: 'project', status: project.status })),
        h('dt', null, 'Стадия'),
        h('dd', null, ({
          draft: 'Черновик', evidence: 'Проверка фактов', comparables: 'Подбор аналогов',
          calculation: 'Расчёт', drafting: 'Черновик отчёта', validation: 'Проверка',
          report_review: 'Согласование отчёта', finalizing: 'Финализация',
          finalized: 'Финализирован', archived: 'Архив'
        })[project.stage] || project.stage || '—'),
        h('dt', null, 'Создан'),
        h('dd', null, U.fmtDateTime(project.created_at)),
        h('dt', null, 'Обновлён'),
        h('dd', null, U.fmtDateTime(project.updated_at))
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Assignment (задание на оценку)                                     */
  /* ------------------------------------------------------------------ */

  function AssignmentCard(props) {
    var project = props.project;
    var assignmentState = Forms.useAsync(
      function (signal) {
        return API.get('/projects/' + project.id + '/assignment', { signal: signal, retries: 0 }).catch(function (error) {
          if (error.status === 404) return null;
          throw error;
        });
      },
      [project.id]
    );

    var assignment = assignmentState.data;
    var form = Forms.useForm({
      key: 'assignment-' + project.id,
      initial: {
        purpose: '',
        value_type: '',
        valuation_date: '',
        customer: '',
        restrictions: '',
        basis: ''
      },
      validate: function (values) {
        return Forms.collect(
          ['purpose', Forms.required(values.purpose, 'Укажите цель оценки.') || Forms.maxLen(values.purpose, 500)],
          ['value_type', Forms.required(values.value_type, 'Укажите вид стоимости.') || Forms.maxLen(values.value_type, 100)],
          ['valuation_date', Forms.required(values.valuation_date, 'Укажите дату оценки.') || Forms.dateISO(values.valuation_date)],
          ['customer', Forms.required(values.customer, 'Укажите заказчика.') || Forms.maxLen(values.customer, 500)],
          ['restrictions', Forms.maxLen(values.restrictions, 2000)],
          ['basis', Forms.maxLen(values.basis, 2000)]
        );
      },
      onSubmit: async function (values) {
        var payload = {
          purpose: values.purpose.trim(),
          value_type: values.value_type.trim(),
          valuation_date: values.valuation_date,
          customer: values.customer.trim(),
          restrictions: values.restrictions.trim(),
          basis: values.basis.trim(),
          expected_revision: project.revision
        };
        var saved = await API.put('/projects/' + project.id + '/assignment', payload);
        window.Toast.push('Задание на оценку сохранено.', { tone: 'success' });
        props.onSaved();
        form.reset({
          purpose: saved.purpose || '',
          value_type: saved.value_type || '',
          valuation_date: saved.valuation_date ? U.toIsoDate(saved.valuation_date) : '',
          customer: saved.customer || '',
          restrictions: saved.restrictions || '',
          basis: saved.basis || ''
        });
        return saved;
      }
    });

    var initializedRef = React.useRef(false);
    var resetOnLoadRef = React.useRef(false);
    React.useEffect(function () {
      if (assignmentState.loading) return;
      if (initializedRef.current && !resetOnLoadRef.current) return;
      initializedRef.current = true;
      resetOnLoadRef.current = false;
      form.reset({
        purpose: assignment ? assignment.purpose || '' : '',
        value_type: assignment ? assignment.value_type || '' : '',
        valuation_date: assignment && assignment.valuation_date ? U.toIsoDate(assignment.valuation_date) : '',
        customer: assignment ? assignment.customer || '' : '',
        restrictions: assignment ? assignment.restrictions || '' : '',
        basis: assignment ? assignment.basis || '' : ''
      });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [assignmentState.loading, assignment]);

    return h(
      P.Card,
      { title: 'Задание на оценку' },
      assignmentState.loading
        ? h(P.SkeletonRows, { count: 4 })
        : assignmentState.error
          ? h(P.ProblemBanner, { error: assignmentState.error, onRetry: assignmentState.reload })
          : h(
              'form',
              { onSubmit: form.handleSubmit, noValidate: true },
              h(
                'div',
                { style: { display: 'flex', flexDirection: 'column', gap: 12 } },
                form.banner
                  ? h(
                      React.Fragment,
                      null,
                      h(Forms.ConflictPanel, {
                        error: form.banner,
                        revision: project.revision,
                        onReload: function () {
                          resetOnLoadRef.current = true;
                          assignmentState.reload();
                          props.onSaved();
                        }
                      }),
                      !form.banner.conflict
                        ? h(P.ProblemBanner, {
                            error: {
                              name: 'ApiError',
                              message: form.banner.message,
                              traceId: form.banner.traceId,
                              status: form.banner.status,
                              code: form.banner.code,
                              fieldErrors: form.banner.fieldErrors
                            },
                            onDismiss: form.clearBanner
                          })
                        : null
                    )
                  : null,
                !assignment && !assignmentState.error
                  ? h(P.Banner, { tone: 'info', title: 'Задание ещё не заполнено' }, 'Заполните цель, вид стоимости и дату оценки — без задания расчёт и проверка будут недоступны.')
                  : null,
                h(P.Input, {
                  id: 'assignment-purpose',
                  label: 'Цель оценки',
                  required: true,
                  value: form.values.purpose,
                  onChange: function (event) { form.setField('purpose', event.target.value); },
                  error: form.errors.purpose,
                  disabled: !props.canWrite || form.submitting,
                  maxLength: 500,
                  placeholder: 'Например: определение рыночной стоимости для сделки'
                }),
                h(
                  'div',
                  { className: 'grid-2' },
                  h(P.Input, {
                    id: 'assignment-value-type',
                    label: 'Вид стоимости',
                    required: true,
                    value: form.values.value_type,
                    onChange: function (event) { form.setField('value_type', event.target.value); },
                    error: form.errors.value_type,
                    disabled: !props.canWrite || form.submitting,
                    maxLength: 100,
                    placeholder: 'Рыночная'
                  }),
                  h(P.Input, {
                    id: 'assignment-date',
                    label: 'Дата оценки',
                    required: true,
                    type: 'date',
                    value: form.values.valuation_date,
                    onChange: function (event) { form.setField('valuation_date', event.target.value); },
                    error: form.errors.valuation_date,
                    disabled: !props.canWrite || form.submitting
                  })
                ),
                h(P.Input, {
                  id: 'assignment-customer',
                  label: 'Заказчик',
                  required: true,
                  value: form.values.customer,
                  onChange: function (event) { form.setField('customer', event.target.value); },
                  error: form.errors.customer,
                  disabled: !props.canWrite || form.submitting,
                  maxLength: 500
                }),
                h(P.Textarea, {
                  id: 'assignment-restrictions',
                  label: 'Ограничения и допущения',
                  rows: 3,
                  value: form.values.restrictions,
                  onChange: function (event) { form.setField('restrictions', event.target.value); },
                  error: form.errors.restrictions,
                  disabled: !props.canWrite || form.submitting,
                  maxLength: 2000
                }),
                h(P.Textarea, {
                  id: 'assignment-basis',
                  label: 'Основание',
                  rows: 2,
                  value: form.values.basis,
                  onChange: function (event) { form.setField('basis', event.target.value); },
                  error: form.errors.basis,
                  disabled: !props.canWrite || form.submitting,
                  maxLength: 2000
                }),
                h(
                  'div',
                  { className: 'row row--between' },
                  assignment && assignment.updated_at
                    ? h('span', { className: 'small muted' }, 'Сохранено: ' + U.fmtDateTime(assignment.updated_at))
                    : h('span', { className: 'small muted' }, 'Задание будет создано при сохранении.'),
                  h(
                    Forms.FormActions,
                    null,
                    form.dirty ? h(P.Button, { variant: 'ghost', onClick: function () { form.reset(); }, disabled: form.submitting }, 'Отменить правки') : null,
                    props.canWrite
                      ? h(P.Button, { type: 'submit', variant: 'primary', loading: form.submitting, iconLeft: h(P.Icon, { name: 'save', size: 16 }) }, 'Сохранить задание')
                      : h(P.Badge, { tone: 'neutral' }, 'Только просмотр')
                  )
                )
              )
            )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Assets (объекты оценки)                                            */
  /* ------------------------------------------------------------------ */

  function AssetsCard(props) {
    var project = props.project;
    var assetsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + project.id + '/assets', { signal: signal }); },
      [project.id]
    );
    var [createOpen, setCreateOpen] = React.useState(false);
    var assets = (assetsState.data && assetsState.data.items) || [];

    return h(
      P.Card,
      {
        title: 'Объект оценки',
        actions: props.canWrite
          ? h(P.Button, { variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'plus', size: 15 }), onClick: function () { setCreateOpen(true); } }, 'Добавить объект')
          : h(P.Badge, { tone: 'neutral' }, 'Только просмотр')
      },
      assetsState.loading
        ? h(P.SkeletonRows, { count: 3 })
        : assetsState.error
          ? h(P.ProblemBanner, { error: assetsState.error, onRetry: assetsState.reload })
          : assets.length
            ? h(
                'div',
                { className: 'stack' },
                assets.map(function (asset) {
                  return h(AssetCard, { key: asset.id, asset: asset });
                }),
                h(
                  'p',
                  { className: 'small muted', style: { margin: 0 } },
                  'Контракт внешнего API не содержит операции изменения существующего объекта (только создание). Чтобы исправить параметры, добавьте объект заново или обновите его через сервисный API.'
                )
              )
            : h(P.EmptyState, {
                icon: 'building-2',
                title: 'Объект оценки не добавлен',
                text: 'Добавьте объект: вид, адрес, площадь и характеристики. Без объекта невозможен подбор аналогов и расчёт.',
                action: props.canWrite
                  ? h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'plus', size: 16 }), onClick: function () { setCreateOpen(true); } }, 'Добавить объект')
                  : null
              }),
      h(CreateAssetModal, {
        open: createOpen,
        projectId: project.id,
        projectRevision: project.revision,
        onClose: function () { setCreateOpen(false); },
        onCreated: function () {
          setCreateOpen(false);
          window.Toast.push('Объект оценки добавлен.', { tone: 'success' });
          assetsState.reload();
          props.onSaved();
        }
      })
    );
  }

  function AssetCard(props) {
    var asset = props.asset;
    var attributes = asset.attributes && typeof asset.attributes === 'object' ? U.objectEntries(asset.attributes) : [];
    // Готовность объекта (legacy INT-05): доля заполненных ключевых полей.
    // Проверка предупреждает оценщика до подбора аналогов и расчёта.
    var COMPLETENESS_FIELDS = [
      ['kind', 'вид объекта'],
      ['address', 'адрес'],
      ['area_m2', 'площадь'],
      ['floors', 'этажность'],
      ['year_built', 'год постройки'],
      ['walls', 'материал стен'],
      ['condition', 'состояние']
    ];
    var missing = COMPLETENESS_FIELDS
      .filter(function (field) {
        var value = asset[field[0]];
        return value == null || value === '';
      })
      .map(function (field) { return field[1]; });
    var filledPercent = Math.round(((COMPLETENESS_FIELDS.length - missing.length) / COMPLETENESS_FIELDS.length) * 100);
    return h(
      'div',
      { className: 'ock-card', style: { boxShadow: 'var(--card-ring)', padding: 16 } },
      h(
        'div',
        { className: 'row row--between', style: { marginBottom: 10 } },
        h('div', { className: 'strong' }, U.humanLabel(U.ASSET_KIND, asset.kind)),
        h('span', { className: 'mono small muted' }, U.shortId(asset.id, 8))
      ),
      h(
        'div',
        { style: { marginBottom: 12 } },
        h(P.ProgressBar, {
          value: filledPercent,
          tone: filledPercent === 100 ? 'success' : (filledPercent >= 60 ? 'warning' : 'neutral'),
          label: 'Готовность объекта: ' + filledPercent + ' %'
        }),
        missing.length
          ? h('div', { className: 'small muted', style: { marginTop: 6 } }, 'Не заполнено: ' + missing.join(', '))
          : null
      ),
      h(P.DetailList, {
        items: [
          { label: 'Адрес', value: asset.address },
          { label: 'Регион', value: asset.region },
          { label: 'Город', value: asset.city },
          { label: 'Кадастровый №', value: asset.cadastral_no, mono: true },
          { label: 'Площадь, м²', value: asset.area_m2 },
          { label: 'Этажность', value: asset.floors },
          { label: 'Год постройки', value: asset.year_built },
          { label: 'Стены', value: asset.walls },
          { label: 'Состояние', value: asset.condition },
          { label: 'Координаты', value: asset.lat != null && asset.lon != null ? asset.lat + ', ' + asset.lon : null, mono: true }
        ]
      }),
      attributes.length
        ? h(
            'div',
            { style: { marginTop: 12 } },
            h('div', { className: 'small muted', style: { marginBottom: 6 } }, 'Дополнительные атрибуты'),
            h(
              'div',
              { className: 'score-explanation' },
              attributes.map(function (item) {
                return h('span', { key: item.key, className: 'score-explanation__item' }, item.label + ': ' + U.valueSummary(item.value));
              })
            )
          )
        : null
    );
  }

  function CreateAssetModal(props) {
    var form = Forms.useForm({
      key: 'create-asset-' + props.projectId,
      initial: {
        kind: 'residential_house',
        address: '',
        region: '',
        city: '',
        cadastral_no: '',
        area_m2: '',
        floors: '',
        year_built: '',
        walls: '',
        condition: ''
      },
      validate: function (values) {
        return Forms.collect(
          ['kind', Forms.required(values.kind, 'Выберите вид объекта.')],
          ['address', Forms.maxLen(values.address, 500)],
          ['region', Forms.maxLen(values.region, 200)],
          ['city', Forms.maxLen(values.city, 200)],
          ['cadastral_no', Forms.maxLen(values.cadastral_no, 50)],
          ['area_m2', values.area_m2 && !U.AREA_RE.test(String(values.area_m2).replace(',', '.')) ? 'Площадь — число с точкой, не более 2 знаков после запятой.' : ''],
          ['floors', Forms.integer(values.floors, 0, 200)],
          ['year_built', Forms.integer(values.year_built, 1800, 2100)]
        );
      },
      onSubmit: async function (values) {
        var payload = { kind: values.kind };
        ['address', 'region', 'city', 'cadastral_no', 'walls', 'condition'].forEach(function (field) {
          if (values[field] && String(values[field]).trim()) payload[field] = String(values[field]).trim();
        });
        if (values.area_m2) payload.area_m2 = String(values.area_m2).replace(',', '.');
        if (values.floors !== '') payload.floors = Number(values.floors);
        if (values.year_built !== '') payload.year_built = Number(values.year_built);
        if (props.projectRevision) payload.expected_revision = props.projectRevision;
        var asset = await API.post('/projects/' + props.projectId + '/assets', payload);
        form.reset();
        props.onCreated(asset);
        return asset;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset();
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Новый объект оценки',
        size: 'lg',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Добавить объект')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, {
            error: {
              name: 'ApiError',
              message: form.banner.message,
              traceId: form.banner.traceId,
              status: form.banner.status,
              code: form.banner.code,
              fieldErrors: form.banner.fieldErrors
            }
          })
        : null,
      h(
        'div',
        { className: 'grid-2' },
        h(P.Select, {
          id: 'asset-kind',
          label: 'Вид объекта',
          required: true,
          value: form.values.kind,
          onChange: function (event) { form.setField('kind', event.target.value); },
          error: form.errors.kind,
          options: ASSET_KIND_OPTIONS
        }),
        h(P.Input, {
          id: 'asset-area',
          label: 'Площадь, м²',
          value: form.values.area_m2,
          onChange: function (event) { form.setField('area_m2', event.target.value); },
          error: form.errors.area_m2,
          inputMode: 'decimal',
          placeholder: '214.60'
        }),
        h(P.Input, {
          id: 'asset-address',
          label: 'Адрес',
          value: form.values.address,
          onChange: function (event) { form.setField('address', event.target.value); },
          error: form.errors.address,
          maxLength: 500
        }),
        h(P.Input, {
          id: 'asset-region',
          label: 'Регион',
          value: form.values.region,
          onChange: function (event) { form.setField('region', event.target.value); },
          error: form.errors.region,
          maxLength: 200
        }),
        h(P.Input, {
          id: 'asset-city',
          label: 'Город',
          value: form.values.city,
          onChange: function (event) { form.setField('city', event.target.value); },
          error: form.errors.city,
          maxLength: 200
        }),
        h(P.Input, {
          id: 'asset-cadastral',
          label: 'Кадастровый номер',
          value: form.values.cadastral_no,
          onChange: function (event) { form.setField('cadastral_no', event.target.value); },
          error: form.errors.cadastral_no,
          maxLength: 50
        }),
        h(P.Input, {
          id: 'asset-floors',
          label: 'Этажность',
          value: form.values.floors,
          onChange: function (event) { form.setField('floors', event.target.value); },
          error: form.errors.floors,
          inputMode: 'numeric'
        }),
        h(P.Input, {
          id: 'asset-year',
          label: 'Год постройки',
          value: form.values.year_built,
          onChange: function (event) { form.setField('year_built', event.target.value); },
          error: form.errors.year_built,
          inputMode: 'numeric'
        }),
        h(P.Input, {
          id: 'asset-walls',
          label: 'Материал стен',
          value: form.values.walls,
          onChange: function (event) { form.setField('walls', event.target.value); },
          error: form.errors.walls,
          maxLength: 100
        }),
        h(P.Input, {
          id: 'asset-condition',
          label: 'Состояние',
          value: form.values.condition,
          onChange: function (event) { form.setField('condition', event.target.value); },
          error: form.errors.condition,
          maxLength: 100
        })
      )
    );
  }

  window.ProjectOverview = ProjectOverview;
})();
