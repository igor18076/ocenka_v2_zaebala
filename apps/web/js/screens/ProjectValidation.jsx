/* =====================================================================
   Validation tab: protocol (error/warning/info), finalization gate,
   review decisions log.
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

  function ProjectValidation(props) {
    var project = props.project;
    var projectId = props.projectId;
    var [runOpen, setRunOpen] = React.useState(false);
    var [jobId, setJobId] = React.useState(null);
    var [jobError, setJobError] = React.useState(null);
    var [selectedId, setSelectedId] = React.useState(null);
    var [acknowledged, setAcknowledged] = React.useState(false);
    var [comment, setComment] = React.useState('');
    var [commentError, setCommentError] = React.useState('');
    var [finalizeBusy, setFinalizeBusy] = React.useState(false);
    var [finalizeBanner, setFinalizeBanner] = React.useState(null);
    var [finalizeJobId, setFinalizeJobId] = React.useState(null);

    var validationsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/validations', { signal: signal }); },
      [projectId]
    );
    var reviewsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/reviews', { signal: signal }); },
      [projectId]
    );
    var draftsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/drafts', { signal: signal }).catch(function () { return { items: [] }; }); },
      [projectId]
    );

    var validations = (validationsState.data && validationsState.data.items) || [];
    var reviews = (reviewsState.data && reviewsState.data.items) || [];
    var selected = validations.find(function (item) { return item.id === selectedId; }) || validations[0] || null;
    var findings = (selected && selected.findings) || [];
    var errors = findings.filter(function (finding) { return finding.severity === 'error'; });
    var warnings = findings.filter(function (finding) { return finding.severity === 'warning'; });
    var infos = findings.filter(function (finding) { return finding.severity === 'info'; });

    var projectFinalized = project.status === 'FINALIZED' || project.status === 'FINALIZING';
    var blockReasons = [];
    if (!selected) blockReasons.push('Проверка ещё не выполнялась: запустите её перед финализацией.');
    if (selected && errors.length) blockReasons.push('В протоколе есть ошибки (' + errors.length + '): финализация заблокирована до их устранения.');
    else if (selected && selected.status === 'failed') blockReasons.push('Последняя проверка завершилась с ошибками. Устраните их и запустите проверку повторно.');
    if (selected && !selected.status) blockReasons.push('Статус проверки не передан сервером.');
    if (selected && warnings.length && !acknowledged) blockReasons.push('Есть предупреждения (' + warnings.length + '): требуется явное подтверждение решения.');
    if (projectFinalized) blockReasons.push('Проект уже финализируется или финализирован. Изменения создадут новую ревизию.');
    var canFinalize = AppStore.can('report.approve') || AppStore.can('review.finalize') || AppStore.writeAccess();
    if (!canFinalize) blockReasons.push('Нет права на финализацию ревизии.');

    function finalize() {
      if (!selected) return;
      if (warnings.length && comment.trim().length < 3) {
        setCommentError('Опишите принятое решение по предупреждениям (не короче 3 символов).');
        return;
      }
      setCommentError('');
      setFinalizeBanner(null);
      setFinalizeBusy(true);
      var ackCodes = [];
      warnings.forEach(function (f) { if (f && f.code && ackCodes.indexOf(f.code) === -1) ackCodes.push(f.code); });
      API.post('/projects/' + projectId + '/reviews/finalize', {
        expected_revision: project.revision,
        comment: comment.trim() || undefined,
        acknowledged_findings: warnings.length ? ackCodes : undefined
      })
        .then(function (accepted) {
          if (accepted && accepted.job_id) {
            setFinalizeJobId(accepted.job_id);
            window.Toast.push('Финализация запущена. Отчёт формируется фоновой задачей.', { tone: 'success' });
            setComment('');
            setAcknowledged(false);
          } else {
            setFinalizeBanner({ name: 'ApiError', message: 'Сервер не вернул job_id.', status: 202 });
          }
        })
        .catch(function (error) { if (!API.isAbort(error)) setFinalizeBanner(error); })
        .then(function () { setFinalizeBusy(false); });
    }

    return h(
      'div',
      { className: 'stack' },
      h(
        'div',
        { className: 'grid-2', style: { alignItems: 'start' } },
        h(
          P.Card,
          {
            title: 'Проверка проекта',
            actions: [
              h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: validationsState.reload, loading: validationsState.refreshing }, 'Обновить'),
              h(P.Button, { key: 'run', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'shield-check', size: 15 }), onClick: function () { setRunOpen(true); } }, 'Запустить проверку')
            ]
          },
          h(
            'p',
            { className: 'small muted', style: { marginTop: 0 } },
            'Проверка сопоставляет черновик, расчёт и источники: ошибки блокируют финализацию, предупреждения требуют явного решения.'
          ),
          h(P.DetailList, {
            items: [
              { label: 'Проверок выполнено', value: validations.length },
              { label: 'Последний статус', value: selected ? h(P.StatusPill, { kind: 'validation', status: selected.status }) : '—' },
              { label: 'Ошибки', value: errors.length },
              { label: 'Предупреждения', value: warnings.length },
              { label: 'Информация', value: infos.length }
            ]
          })
        ),
        h(
          P.Card,
          { title: 'Финализация ревизии' },
          projectFinalized
            ? h(P.Banner, { tone: 'success', title: 'Проект финализируется или финализирован' }, 'Ревизия ' + U.fmtRevision(project.revision) + ' зафиксирована. Изменения после финализации создают новую ревизию и новый отчёт.')
            : null,
          blockReasons.length
            ? h(
                'div',
                { style: { marginTop: projectFinalized ? 12 : 0 } },
                h(P.Banner, { tone: 'warning', title: 'Финализация заблокирована' },
                  h('ul', { style: { margin: 0, paddingLeft: 18 } },
                    blockReasons.map(function (reason, index) { return h('li', { key: index }, reason); })
                  )
                )
              )
            : null,
          warnings.length
            ? h('div', { style: { marginTop: 12 } },
                h(P.Checkbox, {
                  label: 'Ознакомлен с предупреждениями (' + warnings.length + ') и принимаю решение продолжить',
                  checked: acknowledged,
                  onChange: function (event) { setAcknowledged(event.target.checked); }
                })
              )
            : null,
          h('div', { style: { marginTop: 12 } },
            h(P.Textarea, {
              id: 'finalize-comment',
              label: 'Комментарий к решению',
              rows: 2,
              value: comment,
              onChange: function (event) { setComment(event.target.value); setCommentError(''); },
              error: commentError,
              maxLength: 2000,
              hint: warnings.length ? 'Обязательно при наличии предупреждений.' : 'Необязательно. Сохраняется в журнале решений.',
              disabled: projectFinalized
            })
          ),
          finalizeBanner
            ? h('div', { style: { marginTop: 12 } },
                h(Forms.ConflictPanel, {
                  error: Object.assign({}, finalizeBanner, {
                    conflict: finalizeBanner.code === 'revision_conflict' || finalizeBanner.code === 'conflict' ||
                      (Array.isArray(finalizeBanner.fieldErrors) && finalizeBanner.fieldErrors.some(function (f) { return f && f.code === 'revision_conflict'; }))
                  }),
                  revision: project.revision,
                  onReload: function () { setFinalizeBanner(null); props.onProjectChange(); validationsState.reload(); }
                }),
                !(finalizeBanner.code === 'revision_conflict' || finalizeBanner.code === 'conflict' ||
                  (Array.isArray(finalizeBanner.fieldErrors) && finalizeBanner.fieldErrors.some(function (f) { return f && f.code === 'revision_conflict'; })))
                  ? h(P.ProblemBanner, { error: finalizeBanner, onDismiss: function () { setFinalizeBanner(null); } })
                  : null
              )
            : null,
          h(
            'div',
            { className: 'row row--end', style: { marginTop: 12 } },
            h(
              P.Button,
              {
                variant: 'primary',
                onClick: finalize,
                loading: finalizeBusy,
                disabled: blockReasons.length > 0,
                iconLeft: h(P.Icon, { name: 'file-check-2', size: 16 })
              },
              'Финализировать ревизию'
            )
          )
        )
      ),

      jobError ? h(P.ProblemBanner, { error: jobError, title: 'Не удалось запустить проверку', onDismiss: function () { setJobError(null); } }) : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Проверка проекта',
            onSuccess: function () {
              window.Toast.push('Проверка завершена. Ознакомьтесь с протоколом.', { tone: 'success' });
              validationsState.reload();
              setJobId(null);
            },
            onFailure: function () { validationsState.reload(); }
          })
        : null,

      finalizeJobId
        ? h(Jobs.JobProgress, {
            jobId: finalizeJobId,
            label: 'Формирование финального отчёта',
            onSuccess: function () {
              window.Toast.push('Ревизия утверждена, отчёт сформирован.', { tone: 'success' });
              setFinalizeJobId(null);
              validationsState.reload();
              reviewsState.reload();
              props.onProjectChange();
              props.onTabChange('reports');
            },
            onFailure: function () { setFinalizeJobId(null); props.onProjectChange(); }
          })
        : null,

      validationsState.error
        ? h(P.ProblemBanner, { error: validationsState.error, onRetry: validationsState.reload })
        : selected
          ? h(
              P.Card,
              {
                title: 'Протокол проверки ' + U.fmtRevision(selected.revision),
                actions: [
                  h(P.StatusPill, { key: 'status', kind: 'validation', status: selected.status }),
                  h(P.Badge, { key: 'date', tone: 'neutral' }, U.fmtDateTime(selected.created_at))
                ]
              },
              h(
                'div',
                { className: 'row', style: { marginBottom: 14 } },
                h(P.Badge, { tone: 'danger', pill: true, dot: true }, 'Ошибки: ' + errors.length),
                h(P.Badge, { tone: 'warning', pill: true, dot: true }, 'Предупреждения: ' + warnings.length),
                h(P.Badge, { tone: 'info', pill: true, dot: true }, 'Информация: ' + infos.length)
              ),
              findings.length
                ? h(
                    'div',
                    { className: 'findings' },
                    findings.map(function (finding, index) {
                      return h(
                        'div',
                        { key: finding.code + '-' + index, className: 'finding finding--' + (finding.severity || 'info') },
                        h('span', { className: 'finding__icon', style: { color: 'var(--' + (finding.severity === 'error' ? 'danger' : finding.severity === 'warning' ? 'warning' : 'info') + ')' }, 'aria-hidden': 'true' },
                          h(P.Icon, { name: U.SEVERITY_ICON[finding.severity] || 'info', size: 18 })
                        ),
                        h(
                          'div',
                          { className: 'finding__body' },
                          h('div', null, finding.message || 'Без описания'),
                          finding.location ? h('div', { className: 'finding__loc' }, 'Где: ' + finding.location) : null,
                          h(
                            'div',
                            { className: 'row', style: { gap: 8, marginTop: 4 } },
                            h('span', { className: 'finding__code' }, finding.code || '—'),
                            h('span', { className: 'finding__code' }, U.SEVERITY[finding.severity] || finding.severity),
                            finding.evidence_ids && finding.evidence_ids.length
                              ? h('span', { className: 'finding__code' }, 'Фактов: ' + finding.evidence_ids.length)
                              : null
                          )
                        )
                      );
                    })
                  )
                : h(P.EmptyState, {
                    icon: 'circle-check',
                    title: 'Замечаний нет',
                    text: 'Проверка не выявила ошибок, предупреждений и информационных замечаний.'
                  })
            )
          : validationsState.loading
            ? h(P.Card, null, h(P.SkeletonRows, { count: 4 }))
            : h(
                P.Card,
                null,
                h(P.EmptyState, {
                  icon: 'clipboard-check',
                  title: 'Проверка ещё не выполнялась',
                  text: 'Запустите проверку, чтобы получить протокол замечаний. Без успешной проверки финализация невозможна.',
                  action: h(P.Button, { variant: 'primary', onClick: function () { setRunOpen(true); } }, 'Запустить проверку')
                })
              ),

      validations.length > 1
        ? h(
            P.Card,
            { title: 'История проверок', actions: h(P.Badge, { tone: 'neutral' }, String(validations.length)) },
            h(
              'div',
              { className: 'pick-list' },
              validations.map(function (item) {
                return h(
                  'button',
                  {
                    key: item.id,
                    type: 'button',
                    className: 'pick-list__item',
                    'aria-current': selected && selected.id === item.id ? 'true' : 'false',
                    onClick: function () { setSelectedId(item.id); }
                  },
                  h('span', null, U.fmtRevision(item.revision) + ' · ' + U.fmtDateTime(item.created_at) + ' · ' + (item.findings || []).length + ' замечаний'),
                  h(P.StatusPill, { kind: 'validation', status: item.status })
                );
              })
            )
          )
        : null,

      h(
        P.Card,
        {
          title: 'Журнал экспертных решений',
          actions: h(P.Badge, { tone: 'neutral' }, String(reviews.length))
        },
        reviewsState.error
          ? h(P.ProblemBanner, { error: reviewsState.error, onRetry: reviewsState.reload })
          : h(P.Table, {
              caption: 'Экспертные решения по проекту',
              columns: [
                { key: 'subject_type', header: 'Объект', width: 120, render: function (review) { return h('span', null, U.REVIEW_SUBJECT[review.subject_type] || review.subject_type); } },
                { key: 'subject_id', header: 'ID объекта', width: 130, render: function (review) { return h('span', { className: 'mono small' }, U.shortId(review.subject_id, 8)); } },
                { key: 'decision', header: 'Решение', width: 130, render: function (review) { return h(P.StatusPill, { kind: 'evidence', status: review.decision }); } },
                { key: 'comment', header: 'Комментарий', render: function (review) { return h('span', { className: 'small' }, review.comment || '—'); } },
                { key: 'created_at', header: 'Дата', width: 160, render: function (review) { return h('span', { className: 'small' }, U.fmtDateTime(review.created_at)); } }
              ],
              rows: reviews,
              loading: reviewsState.loading,
              getRowKey: function (review) { return review.id; },
              empty: reviewsState.loading ? undefined : h(P.EmptyState, { title: 'Решений пока нет', text: 'Утверждения и отклонения фактов, аналогов и расчётов появятся здесь.' })
            })
      ),

      h(RunValidationModal, {
        open: runOpen,
        projectId: projectId,
        activeDraftId: draftsState.data && draftsState.data.items && draftsState.data.items[0] ? draftsState.data.items[0].id : '',
        drafts: (draftsState.data && draftsState.data.items) || [],
        onClose: function () { setRunOpen(false); },
        onStarted: function (accepted) {
          setRunOpen(false);
          setJobError(null);
          if (accepted && accepted.job_id) setJobId(accepted.job_id);
          else setJobError({ name: 'ApiError', message: 'Сервер не вернул job_id.', status: 202 });
        },
        onError: function (error) { setJobError(error); }
      })
    );
  }

  function RunValidationModal(props) {
    var form = Forms.useForm({
      key: 'run-validation',
      initial: { draft_id: props.activeDraftId || '' },
      validate: function () { return {}; },
      onSubmit: async function (values) {
        var payload = {};
        if (values.draft_id) payload.draft_id = values.draft_id;
        var accepted = await API.post('/projects/' + props.projectId + '/validations', payload);
        if (!accepted || !accepted.job_id) {
          throw new API.ApiError({ code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' }, { status: 202 });
        }
        props.onStarted(accepted);
        return accepted;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset({ draft_id: props.activeDraftId || '' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Запустить проверку',
        subtitle: 'Проверка выполняется фоновой задачей; протокол появится после завершения.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'run', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Запустить проверку')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
        : null,
      props.drafts.length
        ? h(P.Select, {
            id: 'validation-draft',
            label: 'Проверяемый черновик',
            value: form.values.draft_id,
            onChange: function (event) { form.setField('draft_id', event.target.value); },
            options: [{ value: '', label: 'Текущий черновик (по умолчанию)' }].concat(
              props.drafts.map(function (draft) {
                return { value: draft.id, label: U.fmtRevision(draft.revision) + ' · ' + U.fmtDateTime(draft.created_at) };
              })
            )
          })
        : h(P.Banner, { tone: 'info' }, 'Черновик ещё не сгенерирован: проверка запустится по текущему состоянию проекта.')
    );
  }

  window.ProjectValidation = ProjectValidation;
})();
