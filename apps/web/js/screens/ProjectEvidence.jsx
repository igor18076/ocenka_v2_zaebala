/* =====================================================================
   Evidence tab: facts with source, manual add, approve/reject, conflicts.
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

  var FILTERS = [
    { value: 'all', label: 'Все' },
    { value: 'proposed', label: 'Предложены' },
    { value: 'approved', label: 'Утверждены' },
    { value: 'rejected', label: 'Отклонены' },
    { value: 'conflict', label: 'Конфликты' }
  ];

  function evidenceValue(evidence) {
    switch (evidence.value_type) {
      case 'money':
        return U.fmtMoney(evidence.value_num, evidence.currency);
      case 'number':
        return U.fmtNumber(evidence.value_num) + (evidence.unit ? '\u00A0' + evidence.unit : '');
      case 'date':
        return U.fmtDate(evidence.value_date);
      case 'bool':
        return evidence.value_bool == null ? '—' : evidence.value_bool ? 'Да' : 'Нет';
      default:
        return evidence.value_text == null || evidence.value_text === '' ? '—' : evidence.value_text;
    }
  }

  function ProjectEvidence(props) {
    var projectId = props.projectId;
    var [filter, setFilter] = React.useState('all');
    var [decision, setDecision] = React.useState(null);
    var [addOpen, setAddOpen] = React.useState(false);
    var canApprove = AppStore.can('evidence.approve');
    var canAdd = canApprove || AppStore.writeAccess();

    var evidenceState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/evidence', { signal: signal }); },
      [projectId]
    );
    var documentsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/documents', { signal: signal }).catch(function () { return { items: [] }; }); },
      [projectId]
    );

    var all = (evidenceState.data && evidenceState.data.items) || [];
    var documentsById = {};
    ((documentsState.data && documentsState.data.items) || []).forEach(function (document) { documentsById[document.id] = document; });

    var counts = { all: all.length };
    ['proposed', 'approved', 'rejected', 'conflict'].forEach(function (status) {
      counts[status] = all.filter(function (item) { return item.review_status === status; }).length;
    });

    var filtered = filter === 'all' ? all : all.filter(function (item) { return item.review_status === filter; });
    var conflicts = all.filter(function (item) { return item.review_status === 'conflict'; });

    function sourceLabel(evidence) {
      if (evidence.source_type === 'document') {
        var document = evidence.source_document_id ? documentsById[evidence.source_document_id] : null;
        var name = document ? document.filename : evidence.source_document_id ? 'Документ ' + U.shortId(evidence.source_document_id, 8) : 'Документ';
        return name + (evidence.source_page != null ? ' · стр. ' + evidence.source_page : '');
      }
      return U.SOURCE_TYPE[evidence.source_type] || evidence.source_type || '—';
    }

    var columns = [
      {
        key: 'field',
        header: 'Поле',
        width: 230,
        render: function (evidence) {
          return h(
            'div',
            { style: { minWidth: 0 } },
            h('div', { className: 'strong', style: { overflowWrap: 'anywhere' } }, evidence.label || evidence.field_key),
            h('div', { className: 'small muted mono' }, evidence.field_key)
          );
        }
      },
      {
        key: 'value',
        header: 'Значение',
        width: 200,
        render: function (evidence) {
          return h(
            'div',
            null,
            h('div', { className: 'strong' }, evidenceValue(evidence)),
            h('div', { className: 'small muted' }, U.VALUE_TYPE[evidence.value_type] || evidence.value_type || '')
          );
        }
      },
      {
        key: 'source',
        header: 'Источник',
        render: function (evidence) {
          return h(
            'div',
            { style: { minWidth: 0 } },
            h('div', { className: 'small strong', style: { overflowWrap: 'anywhere' } }, sourceLabel(evidence)),
            evidence.source_fragment
              ? h(
                  'blockquote',
                  { className: 'quote', style: { marginTop: 6 } },
                  h('mark', { className: 'highlight' }, String(evidence.source_fragment).slice(0, 400) + (evidence.source_fragment.length > 400 ? '…' : ''))
                )
              : null,
            evidence.confidence != null
              ? h('div', { className: 'small muted', style: { marginTop: 4 } }, 'Уверенность извлечения: ' + U.fmtPercent(Number(evidence.confidence) * 100))
              : null
          );
        }
      },
      {
        key: 'review_status',
        header: 'Статус',
        width: 140,
        render: function (evidence) { return h(P.StatusPill, { kind: 'evidence', status: evidence.review_status }); }
      },
      {
        key: 'actions',
        header: 'Действия',
        width: 210,
        align: 'right',
        render: function (evidence) {
          if (!canApprove) return h('span', { className: 'small muted' }, 'Нет права evidence.approve');
          return h(
            'div',
            { className: 'table-actions' },
            h(
              P.Button,
              {
                variant: 'secondary',
                size: 'sm',
                disabled: evidence.review_status === 'approved',
                iconLeft: h(P.Icon, { name: 'check', size: 15 }),
                onClick: function () { setDecision({ evidence: evidence, decision: 'approved' }); }
              },
              'Утвердить'
            ),
            h(
              P.Button,
              {
                variant: 'ghost',
                size: 'sm',
                disabled: evidence.review_status === 'rejected',
                iconLeft: h(P.Icon, { name: 'x', size: 15 }),
                onClick: function () { setDecision({ evidence: evidence, decision: 'rejected' }); }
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
      h(P.Card, {
        title: 'Факты проекта',
        actions: [
          h(P.Button, {
            key: 'reload',
            variant: 'ghost',
            size: 'sm',
            iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }),
            onClick: evidenceState.reload,
            loading: evidenceState.refreshing
          }, 'Обновить'),
          canAdd
            ? h(P.Button, { key: 'add', variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'plus', size: 15 }), onClick: function () { setAddOpen(true); } }, 'Добавить факт')
            : h(P.Badge, { key: 'ro', tone: 'neutral' }, 'Просмотр')
        ]
      },
        h(P.Tabs, {
          label: 'Фильтр фактов по статусу',
          value: filter,
          onChange: setFilter,
          items: FILTERS.map(function (item) { return { value: item.value, label: item.label, count: counts[item.value] || 0 }; })
        }),
        h(
          'div',
          { style: { marginTop: 14 } },
          evidenceState.error
            ? h(P.ProblemBanner, { error: evidenceState.error, onRetry: evidenceState.reload })
            : h(P.Table, {
                caption: 'Факты проекта (evidence)',
                columns: columns,
                rows: filtered,
                loading: evidenceState.loading,
                getRowKey: function (evidence) { return evidence.id; },
                empty: evidenceState.loading
                  ? undefined
                  : h(P.EmptyState, {
                      icon: 'list-checks',
                      title: filter === 'all' ? 'Фактов пока нет' : 'В этом статусе фактов нет',
                      text:
                        filter === 'all'
                          ? 'Загрузите документ и запустите извлечение либо добавьте факт вручную. Утверждённые факты используются в расчёте.'
                          : 'Измените фильтр или дождитесь обработки документов.',
                      action: filter === 'all' && canAdd
                        ? h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'plus', size: 16 }), onClick: function () { setAddOpen(true); } }, 'Добавить факт')
                        : null
                    })
              })
        )
      ),

      h(
        P.Card,
        {
          title: 'Конфликты фактов',
          actions: h(P.Badge, { tone: conflicts.length ? 'warning' : 'success', pill: true, dot: true }, conflicts.length ? String(conflicts.length) : 'Нет')
        },
        conflicts.length
          ? h(
              'div',
              { className: 'stack' },
              h(P.Banner, { tone: 'warning', title: 'Обнаружены противоречивые значения' }, 'Утвердите достоверный факт и отклоните неверный. Пока конфликт не разрешён, финализация отчёта блокируется серверной проверкой.'),
              conflicts.map(function (evidence) {
                return h(
                  'div',
                  { key: evidence.id, className: 'finding finding--warning' },
                  h('span', { className: 'finding__icon', 'aria-hidden': 'true' }, h(P.Icon, { name: 'triangle-alert', size: 18 })),
                  h(
                    'div',
                    { className: 'finding__body' },
                    h('div', { className: 'strong' }, (evidence.label || evidence.field_key) + ': ' + evidenceValue(evidence)),
                    h('div', { className: 'small muted' }, 'Источник: ' + sourceLabel(evidence)),
                    evidence.source_fragment ? h('blockquote', { className: 'quote', style: { marginTop: 6 } }, evidence.source_fragment) : null,
                    canApprove
                      ? h(
                          'div',
                          { className: 'row', style: { marginTop: 8 } },
                          h(P.Button, { variant: 'secondary', size: 'sm', onClick: function () { setDecision({ evidence: evidence, decision: 'approved' }); } }, 'Утвердить этот факт'),
                          h(P.Button, { variant: 'ghost', size: 'sm', onClick: function () { setDecision({ evidence: evidence, decision: 'rejected' }); } }, 'Отклонить')
                        )
                      : h('div', { className: 'small muted', style: { marginTop: 6 } }, 'Разрешить конфликт может пользователь с правом evidence.approve.')
                  )
                );
              })
            )
          : h(P.EmptyState, {
              icon: 'shield-check',
              title: 'Конфликтов нет',
              text: 'Признаков противоречивых значений по одним и тем же полям не найдено.'
            })
      ),

      h(EvidenceDecisionModal, {
        decision: decision,
        projectId: projectId,
        projectRevision: props.project.revision,
        onProjectChange: props.onProjectChange,
        onClose: function () { setDecision(null); },
        onDone: function () {
          setDecision(null);
          evidenceState.reload();
          // Утверждение факта поднимает ревизию проекта: без перечитывания
          // следующее решение уходило бы с устаревшим expected_revision.
          if (props.onProjectChange) props.onProjectChange();
        }
      }),

      h(AddEvidenceModal, {
        open: addOpen,
        projectId: projectId,
        onClose: function () { setAddOpen(false); },
        onCreated: function () {
          setAddOpen(false);
          evidenceState.reload();
          if (props.onProjectChange) props.onProjectChange();
        }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Approve / reject                                                   */
  /* ------------------------------------------------------------------ */

  function EvidenceDecisionModal(props) {
    var decision = props.decision;
    var form = Forms.useForm({
      key: 'evidence-decision',
      initial: { note: '' },
      validate: function (values) { return Forms.collect(['note', Forms.maxLen(values.note, 2000)]); },
      onSubmit: async function (values) {
        var saved = await API.patch('/projects/' + props.projectId + '/evidence/' + decision.evidence.id, {
          review_status: decision.decision,
          note: values.note.trim() || undefined,
          expected_revision: props.projectRevision
        });
        window.Toast.push(decision.decision === 'approved' ? 'Факт утверждён.' : 'Факт отклонён.', { tone: 'success' });
        form.reset();
        props.onDone(saved);
        return saved;
      }
    });

    React.useEffect(function () {
      if (decision) form.reset({ note: '' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [decision]);

    if (!decision) return null;
    var evidence = decision.evidence;
    var approve = decision.decision === 'approved';

    return h(
      P.Modal,
      {
        open: true,
        title: approve ? 'Утвердить факт' : 'Отклонить факт',
        subtitle: (evidence.label || evidence.field_key) + ' · ' + evidenceValue(evidence),
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(
            P.Button,
            { key: 'apply', variant: approve ? 'primary' : 'danger', onClick: form.submit, loading: form.submitting },
            approve ? 'Утвердить' : 'Отклонить'
          )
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
          ? 'Утверждённый факт используется в расчёте и отчёте. Изменение значения потребует новой ревизии.'
          : 'Отклонённый факт не участвует в расчёте. Отклонение фиксируется в журнале решений.'),
      h(P.Textarea, {
        id: 'evidence-note',
        label: 'Комментарий',
        rows: 3,
        value: form.values.note,
        onChange: function (event) { form.setField('note', event.target.value); },
        error: form.errors.note,
        maxLength: 2000,
        hint: 'Необязательно. Причина решения будет сохранена в истории.'
      }),
      h(P.Input, {
        id: 'evidence-revision-display',
        label: 'Ожидаемая ревизия проекта',
        value: String(props.projectRevision),
        readOnly: true,
        className: 'mono',
        hint: 'Передаётся как expected_revision: при изменении проекта сервер вернёт 409.'
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Manual evidence                                                    */
  /* ------------------------------------------------------------------ */

  var VALUE_TYPE_OPTIONS = Object.keys(U.VALUE_TYPE).map(function (type) {
    return { value: type, label: U.VALUE_TYPE[type] };
  });

  function AddEvidenceModal(props) {
    var form = Forms.useForm({
      key: 'add-evidence',
      initial: {
        field_key: '',
        label: '',
        value_type: 'string',
        value: '',
        value_bool: false,
        unit: '',
        currency: '',
        source_fragment: '',
        confidence: ''
      },
      validate: function (values) {
        var errors = Forms.collect(
          ['field_key', Forms.required(values.field_key, 'Укажите ключ поля.') || (U.FIELD_KEY_RE.test(values.field_key) ? '' : 'Ключ: строчные латинские буквы, цифры, «_» и «.», начинается с буквы, 2–64 символа.')],
          ['label', Forms.maxLen(values.label, 200)],
          ['value_type', Forms.required(values.value_type, 'Выберите тип значения.')],
          ['unit', Forms.maxLen(values.unit, 30)],
          ['currency', Forms.maxLen(values.currency, 3)],
          ['source_fragment', Forms.maxLen(values.source_fragment, 2000)]
        );
        if (values.value_type !== 'bool' && U.empty(values.value)) {
          errors.value = 'Укажите значение факта.';
        }
        if (values.value_type === 'number' || values.value_type === 'money') {
          if (!U.empty(values.value) && !U.DECIMAL_RE.test(String(values.value).trim())) errors.value = 'Введите число (точка как разделитель).';
        }
        if (values.value_type === 'date' && !U.empty(values.value) && !U.isDateISO(values.value)) {
          errors.value = 'Дата в формате ГГГГ-ММ-ДД.';
        }
        if (!U.empty(values.confidence)) {
          var confidence = Number(values.confidence);
          if (!isFinite(confidence) || confidence < 0 || confidence > 1) errors.confidence = 'Уверенность — число от 0 до 1.';
        }
        return errors;
      },
      onSubmit: async function (values) {
        var payload = {
          field_key: values.field_key.trim(),
          value_type: values.value_type,
          source_type: 'manual'
        };
        if (values.label.trim()) payload.label = values.label.trim();
        if (values.value_type === 'bool') payload.value_bool = !!values.value_bool;
        else if (values.value_type === 'date') payload.value_date = values.value;
        else if (values.value_type === 'number' || values.value_type === 'money') payload.value_num = String(values.value).trim();
        else payload.value_text = values.value;
        if (values.unit.trim()) payload.unit = values.unit.trim();
        if (values.currency.trim()) payload.currency = values.currency.trim().toUpperCase();
        if (values.source_fragment.trim()) payload.source_fragment = values.source_fragment.trim();
        if (!U.empty(values.confidence)) payload.confidence = Number(values.confidence);
        var evidence = await API.post('/projects/' + props.projectId + '/evidence', payload);
        window.Toast.push('Факт добавлен и ожидает утверждения.', { tone: 'success' });
        form.reset();
        props.onCreated(evidence);
        return evidence;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset();
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    var valueControl;
    if (form.values.value_type === 'bool') {
      valueControl = h(P.Checkbox, {
        label: 'Значение: да',
        checked: !!form.values.value_bool,
        onChange: function (event) { form.setField('value_bool', event.target.checked); }
      });
    } else {
      valueControl = h(P.Input, {
        id: 'evidence-value',
        label: 'Значение',
        required: true,
        type: form.values.value_type === 'date' ? 'date' : 'text',
        inputMode: form.values.value_type === 'number' || form.values.value_type === 'money' ? 'decimal' : undefined,
        value: form.values.value,
        onChange: function (event) { form.setField('value', event.target.value); },
        error: form.errors.value
      });
    }

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Новый факт (ручной ввод)',
        subtitle: 'Ручной факт требует утверждения пользователем с правом evidence.approve.',
        size: 'lg',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Добавить факт')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors }, onDismiss: form.clearBanner })
        : null,
      h(
        'div',
        { className: 'grid-2' },
        h(P.Input, {
          id: 'evidence-field-key',
          label: 'Ключ поля',
          required: true,
          value: form.values.field_key,
          onChange: function (event) { form.setField('field_key', event.target.value); },
          error: form.errors.field_key,
          maxLength: 64,
          placeholder: 'object.area_m2',
          hint: 'Латинские строчные буквы, цифры, «_» и «.».',
          'data-autofocus': 'true'
        }),
        h(P.Input, {
          id: 'evidence-label',
          label: 'Подпись',
          value: form.values.label,
          onChange: function (event) { form.setField('label', event.target.value); },
          error: form.errors.label,
          maxLength: 200,
          placeholder: 'Площадь объекта'
        }),
        h(P.Select, {
          id: 'evidence-value-type',
          label: 'Тип значения',
          required: true,
          value: form.values.value_type,
          onChange: function (event) { form.setField('value_type', event.target.value); },
          error: form.errors.value_type,
          options: VALUE_TYPE_OPTIONS
        }),
        valueControl,
        h(P.Input, {
          id: 'evidence-unit',
          label: 'Единица измерения',
          value: form.values.unit,
          onChange: function (event) { form.setField('unit', event.target.value); },
          error: form.errors.unit,
          maxLength: 30,
          placeholder: 'м²'
        }),
        h(P.Input, {
          id: 'evidence-currency',
          label: 'Валюта',
          value: form.values.currency,
          onChange: function (event) { form.setField('currency', event.target.value); },
          error: form.errors.currency,
          maxLength: 3,
          placeholder: 'RUB'
        }),
        h(P.Input, {
          id: 'evidence-confidence',
          label: 'Уверенность (0–1)',
          value: form.values.confidence,
          onChange: function (event) { form.setField('confidence', event.target.value); },
          error: form.errors.confidence,
          inputMode: 'decimal',
          placeholder: '0.9'
        })
      ),
      h(P.Textarea, {
        id: 'evidence-fragment',
        label: 'Фрагмент источника',
        rows: 3,
        value: form.values.source_fragment,
        onChange: function (event) { form.setField('source_fragment', event.target.value); },
        error: form.errors.source_fragment,
        maxLength: 2000,
        hint: 'Цитата или пояснение, откуда взят факт. Отображается в карточке факта.'
      })
    );
  }

  window.ProjectEvidence = ProjectEvidence;
})();
