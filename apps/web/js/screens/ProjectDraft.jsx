/* =====================================================================
   Draft tab: generate (202 + job), section editor, evidence links,
   save with edit reason and optimistic locking, version list.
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

  function ProjectDraft(props) {
    var projectId = props.projectId;
    var [selectedId, setSelectedId] = React.useState(null);
    var [generateOpen, setGenerateOpen] = React.useState(false);
    var [jobId, setJobId] = React.useState(null);
    var [jobError, setJobError] = React.useState(null);

    var draftsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/drafts', { signal: signal }); },
      [projectId]
    );
    var evidenceState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/evidence?review_status=approved', { signal: signal }).catch(function () { return { items: [] }; }); },
      [projectId]
    );

    var drafts = (draftsState.data && draftsState.data.items) || [];
    var selected = drafts.find(function (item) { return item.id === selectedId; }) || drafts[0] || null;
    var approvedEvidence = (evidenceState.data && evidenceState.data.items) || [];

    var columns = [
      {
        key: 'revision',
        header: 'Версия',
        width: 100,
        render: function (draft) { return h('span', { className: 'mono' }, U.fmtRevision(draft.revision)); }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 130,
        render: function (draft) { return h(P.Badge, { tone: draft.status === 'approved' ? 'success' : 'neutral', pill: true, dot: true }, draft.status === 'approved' ? 'Утверждён' : 'Черновик'); }
      },
      {
        key: 'generator',
        header: 'Генерация',
        width: 180,
        render: function (draft) {
          return h(
            'div',
            null,
            h('div', { className: 'small' }, draft.generator === 'llm' ? 'LLM' : 'Детерминированная'),
            draft.model_version ? h('div', { className: 'small muted mono' }, draft.model_version) : null
          );
        }
      },
      {
        key: 'sections',
        header: 'Разделов',
        width: 100,
        align: 'right',
        render: function (draft) { return h('span', { className: 'mono' }, String((draft.sections || []).length)); }
      },
      {
        key: 'created_at',
        header: 'Создан',
        width: 160,
        render: function (draft) { return h('span', { className: 'small' }, U.fmtDateTime(draft.created_at)); }
      },
      {
        key: 'actions',
        header: '',
        width: 110,
        align: 'right',
        render: function (draft) {
          return h(P.Button, { variant: draft.id === (selected && selected.id) ? 'primary' : 'secondary', size: 'sm', onClick: function () { setSelectedId(draft.id); } }, 'Открыть');
        }
      }
    ];

    return h(
      'div',
      { className: 'stack' },
      h(
        P.Card,
        {
          title: 'Черновик отчёта',
          actions: [
            h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: draftsState.reload, loading: draftsState.refreshing }, 'Обновить'),
            h(P.Button, { key: 'generate', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'sparkles', size: 15 }), onClick: function () { setGenerateOpen(true); } }, 'Сгенерировать черновик')
          ]
        },
        h(
          'p',
          { className: 'small muted', style: { marginTop: 0 } },
          'Черновик собирается из утверждённых фактов и расчёта. Внешняя LLM по умолчанию отключена: работает детерминированная генерация. Правки разделов сохраняются с указанием причины.'
        ),
        drafts.length
          ? h(P.Table, {
              caption: 'Версии черновика отчёта',
              columns: columns,
              rows: drafts,
              getRowKey: function (draft) { return draft.id; }
            })
          : draftsState.loading
            ? h(P.SkeletonRows, { count: 3 })
            : h(P.EmptyState, {
                icon: 'file-pen',
                title: 'Черновиков пока нет',
                text: 'Сгенерируйте черновик после утверждения фактов и расчёта. Каждая генерация создаёт новую версию.',
                action: h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'sparkles', size: 16 }), onClick: function () { setGenerateOpen(true); } }, 'Сгенерировать черновик')
              })
      ),

      jobError ? h(P.ProblemBanner, { error: jobError, title: 'Не удалось запустить генерацию', onDismiss: function () { setJobError(null); } }) : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Генерация черновика',
            onSuccess: function () {
              window.Toast.push('Черновик сгенерирован.', { tone: 'success' });
              draftsState.reload();
              setJobId(null);
            },
            onFailure: function () { draftsState.reload(); }
          })
        : null,

      draftsState.error ? h(P.ProblemBanner, { error: draftsState.error, onRetry: draftsState.reload }) : null,

      selected
        ? h(DraftEditor, {
            key: selected.id + '-' + selected.revision,
            draft: selected,
            evidence: approvedEvidence,
            onSaved: function () {
              draftsState.reload();
              props.onProjectChange();
            },
            onConflict: draftsState.reload
          })
        : null,

      h(GenerateDraftModal, {
        open: generateOpen,
        projectId: projectId,
        onClose: function () { setGenerateOpen(false); },
        onStarted: function (accepted) {
          setGenerateOpen(false);
          setJobError(null);
          if (accepted && accepted.job_id) setJobId(accepted.job_id);
          else setJobError({ name: 'ApiError', message: 'Сервер не вернул job_id.', status: 202 });
        },
        onError: function (error) { setJobError(error); }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Generate                                                           */
  /* ------------------------------------------------------------------ */

  function GenerateDraftModal(props) {
    var form = Forms.useForm({
      key: 'generate-draft',
      initial: { template_code: '', allow_llm: false },
      validate: function (values) { return Forms.collect(['template_code', Forms.maxLen(values.template_code, 100)]); },
      onSubmit: async function (values) {
        var payload = { allow_llm: !!values.allow_llm };
        if (values.template_code.trim()) payload.template_code = values.template_code.trim();
        var accepted = await API.post('/projects/' + props.projectId + '/drafts', payload);
        if (!accepted || !accepted.job_id) {
          throw new API.ApiError({ code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' }, { status: 202 });
        }
        props.onStarted(accepted);
        return accepted;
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
        title: 'Генерация черновика',
        subtitle: 'Задача выполняется на сервере (202), результат появится в списке версий.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'run', variant: 'primary', onClick: form.submit, loading: form.submitting, iconLeft: h(P.Icon, { name: 'sparkles', size: 16 }) }, 'Сгенерировать')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
        : null,
      h(P.Input, {
        id: 'draft-template',
        label: 'Код шаблона',
        value: form.values.template_code,
        onChange: function (event) { form.setField('template_code', event.target.value); },
        error: form.errors.template_code,
        maxLength: 100,
        hint: 'Необязательно: сервер использует шаблон по умолчанию, если оставить пустым.'
      }),
      h(P.Checkbox, {
        label: 'Разрешить использование внешней LLM',
        checked: !!form.values.allow_llm,
        onChange: function (event) { form.setField('allow_llm', event.target.checked); }
      }),
      h(P.Banner, { tone: 'warning' }, 'Внешняя LLM обрабатывает данные вне контура платформы. Включайте её только при наличии согласия и настроенной политики передачи данных. По умолчанию используется детерминированная генерация.')
    );
  }

  /* ------------------------------------------------------------------ */
  /* Editor                                                             */
  /* ------------------------------------------------------------------ */

  function DraftEditor(props) {
    var draft = props.draft;
    var evidence = props.evidence || [];
    var initialSections = (draft.sections || []).map(function (section) {
      return {
        code: section.code || '',
        title: section.title || '',
        body: section.body || '',
        evidence_ids: Array.isArray(section.evidence_ids) ? section.evidence_ids.slice() : [],
        numbers: Array.isArray(section.numbers) ? section.numbers : undefined
      };
    });

    var [sections, setSections] = React.useState(initialSections);
    var [activeIndex, setActiveIndex] = React.useState(0);
    var [reason, setReason] = React.useState('');
    var [saving, setSaving] = React.useState(false);
    var [banner, setBanner] = React.useState(null);
    var [fieldError, setFieldError] = React.useState('');
    var [savedAt, setSavedAt] = React.useState(draft.created_at || null);
    var dirtyState = React.useState(false);
    var dirty = dirtyState[0];
    var setDirtyFlag = dirtyState[1];
    var guardKey = 'draft-' + draft.id;

    function markDirty(next) {
      setDirtyFlag(next);
      window.Guard.setDirty(guardKey, next);
    }

    React.useEffect(function () {
      return function () { window.Guard.setDirty(guardKey, false); };
    }, [guardKey]);

    function updateSection(patch) {
      setSections(function (previous) {
        var next = previous.slice();
        next[activeIndex] = Object.assign({}, next[activeIndex], patch);
        return next;
      });
      markDirty(true);
    }

    function toggleEvidence(evidenceId) {
      var current = sections[activeIndex].evidence_ids || [];
      var next = current.indexOf(evidenceId) === -1 ? current.concat([evidenceId]) : current.filter(function (id) { return id !== evidenceId; });
      updateSection({ evidence_ids: next });
    }

    function save() {
      if (reason.trim().length < 3) {
        setFieldError('Укажите причину правки (не короче 3 символов).');
        return;
      }
      setFieldError('');
      setBanner(null);
      setSaving(true);
      var payloadSections = sections.map(function (section) {
        var item = {
          code: section.code,
          title: section.title,
          body: section.body,
          evidence_ids: section.evidence_ids
        };
        if (section.numbers) item.numbers = section.numbers;
        return item;
      });
      API.patch('/projects/' + draft.project_id + '/drafts/' + draft.id, {
        sections: payloadSections,
        reason: reason.trim(),
        expected_revision: draft.revision
      })
        .then(function (saved) {
          markDirty(false);
          setReason('');
          setSavedAt(saved.created_at || new Date().toISOString());
          window.Toast.push('Изменения черновика сохранены.', { tone: 'success' });
          props.onSaved(saved);
          return saved;
        })
        .catch(function (error) {
          if (API.isAbort(error)) return;
          var fieldErrors = API.fieldErrorMap(error);
          setFieldError(fieldErrors.sections || fieldErrors.reason || '');
          setBanner({
            message: API.errorText(error),
            traceId: error.traceId || '',
            status: error.status || 0,
            code: error.code || '',
            fieldErrors: error.fieldErrors || [],
            conflict: error.status === 409 || error.status === 412
          });
        })
        .then(function () { setSaving(false); });
    }

    var active = sections[activeIndex] || { title: '', body: '', evidence_ids: [] };
    var linkedEvidence = evidence.filter(function (item) {
      return (active.evidence_ids || []).indexOf(item.id) !== -1;
    });

    return h(
      P.Card,
      {
        title: 'Редактор разделов · ' + U.fmtRevision(draft.revision),
        actions: [
          h(P.Badge, { key: 'gen', tone: 'outline' }, draft.generator === 'llm' ? 'LLM' : 'Детерминированная'),
          h(P.Badge, { key: 'status', tone: draft.status === 'approved' ? 'success' : 'neutral', pill: true, dot: true }, draft.status === 'approved' ? 'Утверждён' : 'Черновик')
        ]
      },
      banner
        ? h(React.Fragment, null,
            h(Forms.ConflictPanel, {
              error: banner,
              revision: draft.revision,
              onReload: function () {
                setBanner(null);
                markDirty(false);
                props.onConflict();
              }
            }),
            !banner.conflict
              ? h(P.ProblemBanner, { error: { name: 'ApiError', message: banner.message, traceId: banner.traceId, status: banner.status, code: banner.code, fieldErrors: banner.fieldErrors }, onDismiss: function () { setBanner(null); } })
              : null
          )
        : null,
      h(P.Banner, { tone: 'info' }, 'Сохранение фиксирует причину правки и ревизию черновика (expected_revision). Изменения сверх ожидаемой ревизии дают 409 — данные не перезаписываются.'),

      sections.length
        ? h(
            'div',
            { className: 'draft-layout' },
            h(
              'div',
              { className: 'pick-list', 'aria-label': 'Разделы черновика' },
              sections.map(function (section, index) {
                return h(
                  'button',
                  {
                    key: (section.code || 'section') + index,
                    type: 'button',
                    className: 'pick-list__item',
                    'aria-current': index === activeIndex ? 'true' : 'false',
                    onClick: function () { setActiveIndex(index); }
                  },
                  h('span', { className: 'cell-clip', style: { maxWidth: 180 } }, section.title || section.code || 'Без названия'),
                  h('span', { className: 'small muted mono' }, section.code || '')
                );
              })
            ),
            h(
              'div',
              { className: 'stack--tight', style: { display: 'flex', flexDirection: 'column', gap: 10 } },
              h(P.Input, {
                id: 'draft-section-title',
                label: 'Заголовок раздела',
                value: active.title,
                onChange: function (event) { updateSection({ title: event.target.value }); }
              }),
              h(P.Input, {
                id: 'draft-section-code',
                label: 'Код раздела',
                value: active.code,
                readOnly: true,
                className: 'mono'
              }),
              h(P.Textarea, {
                id: 'draft-section-body',
                label: 'Текст раздела',
                rows: 12,
                value: active.body,
                onChange: function (event) { updateSection({ body: event.target.value }); }
              }),
              h(
                'div',
                null,
                h('div', { className: 'ock-field__label', style: { marginBottom: 6 } }, 'Ссылки на утверждённые факты'),
                evidence.length
                  ? h(
                      'div',
                      { className: 'pick-list' },
                      evidence.map(function (item) {
                        var checked = (active.evidence_ids || []).indexOf(item.id) !== -1;
                        return h(
                          'label',
                          { key: item.id, className: 'pick-list__item', style: { cursor: 'pointer' } },
                          h(P.Checkbox, {
                            label: (item.label || item.field_key) + ': ' + (item.value_text || item.value_num || item.value_date || ''),
                            checked: checked,
                            onChange: function () { toggleEvidence(item.id); }
                          }),
                          h('span', { className: 'small muted mono' }, U.shortId(item.id, 8))
                        );
                      })
                    )
                  : h('span', { className: 'small muted' }, 'Утверждённых фактов нет — ссылки появятся после утверждения фактов.')
              ),
              linkedEvidence.length
                ? h(
                    'div',
                    { className: 'score-explanation' },
                    linkedEvidence.map(function (item) {
                      return h('span', { key: item.id, className: 'score-explanation__item' }, h(P.Icon, { name: 'link-2', size: 12 }), ' ' + (item.label || item.field_key));
                    })
                  )
                : null
            )
          )
        : h(P.EmptyState, { icon: 'file-text', title: 'В черновике нет разделов', text: 'Сервер вернул пустой список разделов. Попробуйте сгенерировать черновик заново.' }),

      h('hr', { className: 'divider' }),
      h(
        'div',
        { className: 'row row--between', style: { alignItems: 'flex-end' } },
        h(
          'div',
          { style: { flex: 1, minWidth: 240 } },
          h(P.Textarea, {
            id: 'draft-reason',
            label: 'Причина правки',
            required: true,
            rows: 2,
            value: reason,
            onChange: function (event) { setReason(event.target.value); setFieldError(''); },
            error: fieldError,
            maxLength: 2000,
            hint: 'Обязательное поле: фиксируется в истории изменений.'
          })
        ),
        h(
          Forms.FormActions,
          null,
          dirty
            ? h(P.Button, { variant: 'ghost', onClick: function () { setSections(initialSections); setReason(''); markDirty(false); setFieldError(''); } }, 'Отменить правки')
            : null,
          h(P.Button, { variant: 'primary', onClick: save, loading: saving, disabled: !dirty, iconLeft: h(P.Icon, { name: 'save', size: 16 }) }, 'Сохранить разделы')
        )
      ),
      savedAt ? h('p', { className: 'small muted', style: { marginTop: 8 } }, 'Версия создана: ' + U.fmtDateTime(savedAt)) : null
    );
  }

  window.ProjectDraft = ProjectDraft;
})();
