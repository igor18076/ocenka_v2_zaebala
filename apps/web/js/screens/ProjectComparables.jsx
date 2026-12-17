/* =====================================================================
   Comparables tab: market search (202 + job), candidates with score and
   explanation, approve/reject with immutable snapshot, manual add.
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

  var SNAPSHOT_PRIMARY = ['address', 'rooms', 'floor', 'area_m2', 'price', 'currency', 'price_per_m2', 'year_built', 'wall_material', 'condition', 'source', 'source_url', 'observed_at'];
  var SNAPSHOT_LABELS = {
    address: 'Адрес', rooms: 'Комнатность', floor: 'Этаж', area_m2: 'Площадь',
    price: 'Цена', currency: 'Валюта', price_per_m2: 'Цена за м²',
    year_built: 'Год постройки', wall_material: 'Стены', condition: 'Состояние',
    source: 'Источник', source_url: 'Ссылка', observed_at: 'Дата наблюдения'
  };

  function snapshotLabel(key) {
    return SNAPSHOT_LABELS[key] || U.humanizeKey(key);
  }

  function snapshotValue(snapshot, key) {
    if (!snapshot || snapshot[key] == null || snapshot[key] === '') return null;
    if (key === 'price' || key === 'price_per_m2') return U.fmtMoney(snapshot[key], snapshot.currency);
    if (key === 'area_m2') return U.fmtNumber(snapshot[key]) + ' м²';
    if (key === 'rooms') return Number(snapshot[key]) === 0 ? 'Студия' : String(snapshot[key]) + ' комн.';
    if (key === 'floor') return String(snapshot[key]) + (snapshot.floors_total ? ' / ' + snapshot.floors_total : '') + ' эт.';
    if (key === 'year_built') return String(snapshot[key]) + ' г.';
    if (key === 'observed_at') return U.fmtDateTime(snapshot[key]);
    return String(snapshot[key]);
  }

  function SnapshotDetails(props) {
    var snapshot = props.snapshot || {};
    var keys = Object.keys(snapshot);
    if (!keys.length) return h('span', { className: 'muted small' }, 'Снимок пуст');
    var primary = SNAPSHOT_PRIMARY.filter(function (key) { return keys.indexOf(key) !== -1; });
    var rest = keys.filter(function (key) { return SNAPSHOT_PRIMARY.indexOf(key) === -1; });
    var url = U.safeExternalUrl(snapshot.source_url);

    return h(
      'div',
      { style: { minWidth: 0 } },
      h(
        'div',
        { className: 'stack--tight', style: { display: 'flex', flexDirection: 'column', gap: 3 } },
        primary
          .filter(function (key) { return key !== 'source_url'; })
          .map(function (key) {
            var value = snapshotValue(snapshot, key);
            return value
              ? h(
                  'div',
                  { key: key, className: 'small' },
                  h('span', { className: 'muted' }, snapshotLabel(key) + ': '),
                  h('span', { className: key === 'address' ? 'strong' : undefined }, value)
                )
              : null;
          }),
        url
          ? h(
              'a',
              { href: url, target: '_blank', rel: 'noopener noreferrer', className: 'small', style: { display: 'inline-flex', alignItems: 'center', gap: 4 } },
              'Открыть источник',
              h(P.Icon, { name: 'external-link', size: 13 })
            )
          : null
      ),
      rest.length
        ? h(
            'details',
            { className: 'small', style: { marginTop: 6 } },
            h('summary', { className: 'muted', style: { cursor: 'pointer' } }, 'Все поля снимка (' + rest.length + ')'),
            h(
              'div',
              { className: 'score-explanation', style: { marginTop: 6 } },
              rest.map(function (key) {
                return h('span', { key: key, className: 'score-explanation__item' }, snapshotLabel(key) + ': ' + U.valueSummary(snapshot[key]));
              })
            )
          )
        : null
    );
  }

  function ProjectComparables(props) {
    var project = props.project;
    var projectId = props.projectId;
    var canApprove = AppStore.can('comparable.approve');
    var [searchOpen, setSearchOpen] = React.useState(false);
    var [jobId, setJobId] = React.useState(null);
    var [searchError, setSearchError] = React.useState(null);
    var [decision, setDecision] = React.useState(null);
    var [addOpen, setAddOpen] = React.useState(false);

    var comparablesState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/comparables', { signal: signal }); },
      [projectId]
    );

    var items = (comparablesState.data && comparablesState.data.items) || [];
    var approved = items.filter(function (item) { return item.status === 'approved'; });
    var proposed = items.filter(function (item) { return item.status === 'proposed'; });

    var columns = [
      {
        key: 'rank',
        header: '№',
        width: 60,
        render: function (item) { return h('span', { className: 'mono' }, item.rank == null ? '—' : item.rank); }
      },
      {
        key: 'object',
        header: 'Объект-аналог',
        render: function (item) { return h(SnapshotDetails, { snapshot: item.snapshot }); }
      },
      {
        key: 'score',
        header: 'Оценка близости',
        width: 210,
        render: function (item) {
          var explanation = item.score_explanation && typeof item.score_explanation === 'object' ? U.objectEntries(item.score_explanation) : [];
          return h(
            'div',
            null,
            h('div', { className: 'strong mono' }, U.fmtScore(item.score)),
            explanation.length
              ? h(
                  'div',
                  { className: 'score-explanation', style: { marginTop: 6 } },
                  explanation.slice(0, 6).map(function (entry) {
                    return h('span', { key: entry.key, className: 'score-explanation__item' }, entry.label + ': ' + U.valueSummary(entry.value));
                  })
                )
              : h('div', { className: 'small muted', style: { marginTop: 4 } }, 'Объяснение не передано сервером')
          );
        }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 150,
        render: function (item) {
          return h(
            'div',
            null,
            h(P.StatusPill, { kind: 'evidence', status: item.status }),
            item.approved_at ? h('div', { className: 'small muted', style: { marginTop: 4 } }, 'Утверждён: ' + U.fmtDateTime(item.approved_at)) : null,
            item.selection_reason ? h('div', { className: 'small', style: { marginTop: 4 } }, item.selection_reason) : null
          );
        }
      },
      {
        key: 'actions',
        header: 'Действия',
        width: 230,
        align: 'right',
        render: function (item) {
          if (item.status === 'approved') {
            return h(P.Badge, { tone: 'success', pill: true, dot: true }, 'Снимок зафиксирован');
          }
          if (!canApprove) return h('span', { className: 'small muted' }, 'Нет права comparable.approve');
          return h(
            'div',
            { className: 'table-actions' },
            h(
              P.Button,
              {
                variant: 'secondary',
                size: 'sm',
                iconLeft: h(P.Icon, { name: 'check', size: 15 }),
                onClick: function () { setDecision({ comparable: item, status: 'approved' }); }
              },
              'Утвердить'
            ),
            h(
              P.Button,
              {
                variant: 'ghost',
                size: 'sm',
                disabled: item.status === 'rejected',
                iconLeft: h(P.Icon, { name: 'x', size: 15 }),
                onClick: function () { setDecision({ comparable: item, status: 'rejected' }); }
              },
              'Отклонить'
            )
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
            title: 'Подбор аналогов',
            actions: [
              h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: comparablesState.reload, loading: comparablesState.refreshing }, 'Обновить'),
              h(P.Button, { key: 'search', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'search', size: 15 }), onClick: function () { setSearchOpen(true); } }, 'Запустить поиск')
            ]
          },
          h(
            'p',
            { className: 'small muted', style: { marginTop: 0 } },
            'Поиск выполняется по опубликованным рыночным наблюдениям на дату оценки. Результат приходит фоновой задачей; кандидаты ранжируются по оценке близости.'
          ),
          h(P.DetailList, {
            items: [
              { label: 'Кандидатов', value: proposed.length },
              { label: 'Утверждено', value: approved.length },
              { label: 'Всего', value: items.length }
            ]
          }),
          canApprove ? null : h('div', { style: { marginTop: 12 } }, h(P.Banner, { tone: 'info' }, 'Утверждение аналогов доступно пользователю с правом comparable.approve.'))
        ),
        h(
          P.Card,
          { title: 'Ручное добавление' },
          h('p', { className: 'small muted', style: { marginTop: 0 } }, 'Если подходящего наблюдения нет в рынке, добавьте аналог вручную — снимок фиксируется при утверждении и далее не изменяется.'),
          h(
            P.Button,
            { variant: 'secondary', iconLeft: h(P.Icon, { name: 'plus', size: 16 }), onClick: function () { setAddOpen(true); } },
            'Добавить аналог вручную'
          )
        )
      ),

      searchOpen
        ? h(SearchComparablesModal, {
            open: true,
            projectId: projectId,
            defaultDate: (project && project.valuation_date) || '',
            onClose: function () { setSearchOpen(false); },
            onStarted: function (accepted) {
              setSearchOpen(false);
              setSearchError(null);
              if (accepted && accepted.job_id) setJobId(accepted.job_id);
            },
            onError: function (error) { setSearchError(error); }
          })
        : null,

      searchError ? h(P.ProblemBanner, { error: searchError, title: 'Не удалось запустить поиск', onDismiss: function () { setSearchError(null); } }) : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Поиск аналогов',
            onSuccess: function () {
              window.Toast.push('Поиск аналогов завершён.', { tone: 'success' });
              comparablesState.reload();
              setJobId(null);
            },
            onFailure: function () { comparablesState.reload(); }
          })
        : null,

      comparablesState.error
        ? h(P.ProblemBanner, { error: comparablesState.error, onRetry: comparablesState.reload })
        : h(
            P.Card,
            {
              title: 'Кандидаты и утверждённые аналоги',
              actions: h(P.Badge, { tone: 'neutral' }, String(items.length))
            },
            h(P.Table, {
              caption: 'Кандидаты в аналоги и утверждённые аналоги',
              columns: columns,
              rows: items,
              loading: comparablesState.loading,
              getRowKey: function (item) { return item.id; },
              empty: comparablesState.loading
                ? undefined
                : h(P.EmptyState, {
                    icon: 'binoculars',
                    title: 'Аналогов пока нет',
                    text: 'Запустите поиск по рынку или добавьте аналог вручную. Для расчёта нужно не менее одного утверждённого аналога.',
                    action: h(P.Button, { variant: 'primary', onClick: function () { setSearchOpen(true); } }, 'Запустить поиск')
                  })
            })
          ),

      h(ComparableDecisionModal, {
        decision: decision,
        projectId: projectId,
        projectRevision: project.revision,
        onProjectChange: props.onProjectChange,
        onClose: function () { setDecision(null); },
        onDone: function () {
          setDecision(null);
          comparablesState.reload();
          props.onProjectChange();
        }
      }),

      h(AddComparableModal, {
        open: addOpen,
        projectId: projectId,
        onClose: function () { setAddOpen(false); },
        onCreated: function () {
          setAddOpen(false);
          comparablesState.reload();
          props.onProjectChange();
        }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Search                                                             */
  /* ------------------------------------------------------------------ */

  function SearchComparablesModal(props) {
    var form = Forms.useForm({
      key: 'comparables-search',
      initial: { as_of: props.defaultDate || U.toIsoDate(new Date()), radius_m: '', limit: '50' },
      validate: function (values) {
        return Forms.collect(
          ['as_of', Forms.dateISO(values.as_of)],
          ['radius_m', Forms.integer(values.radius_m, 0, 100000)],
          ['limit', Forms.integer(values.limit, 1, 200)]
        );
      },
      onSubmit: async function (values) {
        var payload = {};
        if (values.as_of) payload.as_of = values.as_of;
        if (values.radius_m !== '') payload.radius_m = Number(values.radius_m);
        if (values.limit !== '') payload.limit = Number(values.limit);
        var accepted = await API.post('/projects/' + props.projectId + '/comparables/search', payload);
        if (!accepted || !accepted.job_id) {
          throw new API.ApiError({ code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' }, { status: 202 });
        }
        props.onStarted(accepted);
        return accepted;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset({ as_of: props.defaultDate || U.toIsoDate(new Date()), radius_m: '', limit: '50' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Поиск аналогов по рынку',
        subtitle: 'Асинхронная задача: сервер вернёт 202 и job_id, прогресс опрашивается автоматически.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'run', variant: 'primary', onClick: form.submit, loading: form.submitting, iconLeft: h(P.Icon, { name: 'play', size: 16 }) }, 'Запустить поиск')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
        : null,
      h(P.Input, {
        id: 'search-as-of',
        label: 'Дата оценки (as_of)',
        type: 'date',
        value: form.values.as_of,
        onChange: function (event) { form.setField('as_of', event.target.value); },
        error: form.errors.as_of,
        hint: 'Будущие наблюдения отсекаются: нельзя использовать данные после даты оценки.'
      }),
      h(
        'div',
        { className: 'grid-2' },
        h(P.Input, {
          id: 'search-radius',
          label: 'Радиус, м',
          value: form.values.radius_m,
          onChange: function (event) { form.setField('radius_m', event.target.value); },
          error: form.errors.radius_m,
          inputMode: 'numeric',
          hint: 'Необязательно, до 100 000 м.'
        }),
        h(P.Input, {
          id: 'search-limit',
          label: 'Максимум кандидатов',
          value: form.values.limit,
          onChange: function (event) { form.setField('limit', event.target.value); },
          error: form.errors.limit,
          inputMode: 'numeric',
          hint: 'От 1 до 200.'
        })
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Approve / reject                                                   */
  /* ------------------------------------------------------------------ */

  function ComparableDecisionModal(props) {
    var decision = props.decision;
    var form = Forms.useForm({
      key: 'comparable-decision',
      initial: { selection_reason: '' },
      validate: function (values) {
        return Forms.collect(
          ['selection_reason', Forms.maxLen(values.selection_reason, 2000)],
          [
            'selection_reason',
            decision && decision.status === 'approved' && values.selection_reason.trim().length < 5
              ? 'Обоснование выбора обязательно (не короче 5 символов).'
              : ''
          ]
        );
      },
      onSubmit: async function (values) {
        var payload = {
          status: decision.status,
          expected_revision: props.projectRevision
        };
        if (values.selection_reason.trim()) payload.selection_reason = values.selection_reason.trim();
        var saved = await API.patch('/projects/' + props.projectId + '/comparables/' + decision.comparable.id, payload);
        window.Toast.push(decision.status === 'approved' ? 'Аналог утверждён, снимок зафиксирован.' : 'Аналог отклонён.', { tone: 'success' });
        form.reset();
        props.onDone(saved);
        return saved;
      }
    });

    React.useEffect(function () {
      if (decision) form.reset({ selection_reason: decision.comparable.selection_reason || '' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [decision]);

    if (!decision) return null;
    var item = decision.comparable;
    var approve = decision.status === 'approved';

    return h(
      P.Modal,
      {
        open: true,
        title: approve ? 'Утвердить аналог' : 'Отклонить аналог',
        subtitle: 'Снимок утверждённого аналога становится неизменяемым.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'apply', variant: approve ? 'primary' : 'danger', onClick: form.submit, loading: form.submitting }, approve ? 'Утвердить аналог' : 'Отклонить')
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
      h(P.Banner, { tone: approve ? 'info' : 'warning' },
        approve
          ? 'После утверждения снимок аналога сохраняется в неизменном виде: даже если рыночная запись изменится, расчёт и отчёт будут ссылаться на зафиксированные значения.'
          : 'Отклонённый кандидат не участвует в расчёте.'),
      h('div', { className: 'snapshot' }, h('div', { className: 'snapshot__head' }, h(P.Icon, { name: 'lock', size: 14 }), 'Текущий снимок кандидата'), h(SnapshotDetails, { snapshot: item.snapshot })),
      h(P.Textarea, {
        id: 'comparable-reason',
        label: approve ? 'Обоснование выбора' : 'Причина отклонения',
        rows: 3,
        value: form.values.selection_reason,
        onChange: function (event) { form.setField('selection_reason', event.target.value); },
        error: form.errors.selection_reason,
        maxLength: 2000,
        required: approve
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Manual comparable                                                  */
  /* ------------------------------------------------------------------ */

  function AddComparableModal(props) {
    var form = Forms.useForm({
      key: 'add-comparable',
      initial: {
        address: '',
        price: '',
        currency: 'RUB',
        area_m2: '',
        source: '',
        source_url: '',
        observed_at: '',
        observation_id: '',
        selection_reason: ''
      },
      validate: function (values) {
        var errors = Forms.collect(
          ['address', Forms.maxLen(values.address, 500)],
          ['price', values.price && !U.DECIMAL_RE.test(String(values.price).trim()) ? 'Цена — число.' : ''],
          ['area_m2', values.area_m2 && !U.AREA_RE.test(String(values.area_m2).replace(',', '.')) ? 'Площадь — число, до 2 знаков после точки.' : ''],
          ['source', Forms.maxLen(values.source, 200)],
          ['source_url', values.source_url && !U.safeExternalUrl(values.source_url) ? 'Ссылка должна начинаться с http:// или https://.' : ''],
          ['selection_reason', Forms.maxLen(values.selection_reason, 2000)]
        );
        if (!values.address.trim() && !values.price && !values.source_url) {
          errors.address = 'Заполните хотя бы адрес, цену или ссылку на источник.';
        }
        return errors;
      },
      onSubmit: async function (values) {
        var snapshot = {};
        if (values.address.trim()) snapshot.address = values.address.trim();
        if (values.price) snapshot.price = String(values.price).trim();
        if (values.currency.trim()) snapshot.currency = values.currency.trim().toUpperCase();
        if (values.area_m2) snapshot.area_m2 = String(values.area_m2).trim().replace(',', '.');
        if (values.source.trim()) snapshot.source = values.source.trim();
        if (values.source_url.trim()) snapshot.source_url = U.safeExternalUrl(values.source_url) || values.source_url.trim();
        if (values.observed_at) snapshot.observed_at = U.fromDateTimeLocal(values.observed_at);
        var payload = { snapshot: snapshot };
        if (values.observation_id.trim()) payload.observation_id = values.observation_id.trim();
        if (values.selection_reason.trim()) payload.selection_reason = values.selection_reason.trim();
        var comparable = await API.post('/projects/' + props.projectId + '/comparables', payload);
        window.Toast.push('Аналог добавлен. Утвердите его, чтобы зафиксировать снимок.', { tone: 'success' });
        form.reset();
        props.onCreated(comparable);
        return comparable;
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
        title: 'Ручное добавление аналога',
        subtitle: 'Снимок сохраняется как есть; значения не пересчитываются.',
        size: 'lg',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Добавить аналог')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors }, onDismiss: form.clearBanner })
        : null,
      h(
        'div',
        { className: 'grid-2' },
        h(P.Input, {
          id: 'comparable-address',
          label: 'Адрес',
          value: form.values.address,
          onChange: function (event) { form.setField('address', event.target.value); },
          error: form.errors.address,
          maxLength: 500
        }),
        h(P.Input, {
          id: 'comparable-source',
          label: 'Источник',
          value: form.values.source,
          onChange: function (event) { form.setField('source', event.target.value); },
          error: form.errors.source,
          maxLength: 200,
          placeholder: 'Авито, ЦИАН, отчёт конкурента'
        }),
        h(P.Input, {
          id: 'comparable-price',
          label: 'Цена',
          value: form.values.price,
          onChange: function (event) { form.setField('price', event.target.value); },
          error: form.errors.price,
          inputMode: 'decimal',
          placeholder: '12500000'
        }),
        h(P.Input, {
          id: 'comparable-currency',
          label: 'Валюта',
          value: form.values.currency,
          onChange: function (event) { form.setField('currency', event.target.value); },
          maxLength: 3
        }),
        h(P.Input, {
          id: 'comparable-area',
          label: 'Площадь, м²',
          value: form.values.area_m2,
          onChange: function (event) { form.setField('area_m2', event.target.value); },
          error: form.errors.area_m2,
          inputMode: 'decimal'
        }),
        h(P.Input, {
          id: 'comparable-observed',
          label: 'Дата наблюдения',
          type: 'datetime-local',
          value: form.values.observed_at,
          onChange: function (event) { form.setField('observed_at', event.target.value); }
        }),
        h(P.Input, {
          id: 'comparable-url',
          label: 'Ссылка на источник',
          value: form.values.source_url,
          onChange: function (event) { form.setField('source_url', event.target.value); },
          error: form.errors.source_url,
          placeholder: 'https://…'
        }),
        h(P.Input, {
          id: 'comparable-observation',
          label: 'ID рыночного наблюдения',
          value: form.values.observation_id,
          onChange: function (event) { form.setField('observation_id', event.target.value); },
          placeholder: 'Необязательно'
        })
      ),
      h(P.Textarea, {
        id: 'comparable-reason-new',
        label: 'Обоснование выбора',
        rows: 2,
        value: form.values.selection_reason,
        onChange: function (event) { form.setField('selection_reason', event.target.value); },
        error: form.errors.selection_reason,
        maxLength: 2000
      })
    );
  }

  window.ProjectComparables = ProjectComparables;
})();
