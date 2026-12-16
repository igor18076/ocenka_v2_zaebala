/* =====================================================================
   Reports tab: generate DOCX/PDF/XLSX (202 + job), artifact download,
   immutable version history.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;
  var Jobs = window.Jobs;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var FORMATS = [
    { value: 'docx', label: 'DOCX', icon: 'file-text' },
    { value: 'pdf', label: 'PDF', icon: 'file-type', },
    { value: 'xlsx', label: 'XLSX', icon: 'file-spreadsheet' }
  ];

  var FORMAT_BY_KEY = {};
  FORMATS.forEach(function (format) { FORMAT_BY_KEY[format.value] = format; });

  function reportWarningText(code) {
    if (!code) return '';
    if (code.indexOf('template_not_found:') === 0) return 'шаблон не найден: ' + code.slice('template_not_found:'.length);
    var labels = {
      template_requires_review: 'шаблон требует проверки',
      neutral_template_requires_review: 'нейтральный шаблон требует проверки',
      neutral_template_used: 'использован нейтральный шаблон',
      template_version_missing_fallback: 'версия шаблона не найдена'
    };
    return labels[code] || code;
  }

  function ProjectReports(props) {
    var project = props.project;
    var projectId = props.projectId;
    var [generateOpen, setGenerateOpen] = React.useState(false);
    var [jobId, setJobId] = React.useState(null);
    var [jobError, setJobError] = React.useState(null);
    var [downloadKey, setDownloadKey] = React.useState('');
    var [downloadError, setDownloadError] = React.useState(null);

    var reportsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/reports', { signal: signal }); },
      [projectId]
    );
    var reports = (reportsState.data && reportsState.data.items) || [];
    var active = reports.filter(function (report) { return report.status === 'queued' || report.status === 'rendering'; });

    React.useEffect(function () {
      if (!active.length) return undefined;
      var timer = window.setTimeout(function () { reportsState.reload(); }, 2000);
      return function () { window.clearTimeout(timer); };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [reportsState.data]);

    function downloadArtifact(report, format) {
      var key = report.id + ':' + format;
      setDownloadKey(key);
      setDownloadError(null);
      API.download('/projects/' + projectId + '/reports/' + report.id + '/artifacts/' + format, {
        fallbackName: (project.code || 'report') + '-r' + report.revision + '.' + format
      })
        .then(function (result) {
          U.downloadBlob(result.blob, result.filename || (project.code || 'report') + '-r' + report.revision + '.' + format);
        })
        .catch(function (error) { if (!API.isAbort(error)) setDownloadError(error); })
        .then(function () { setDownloadKey(''); });
    }

    var rows = [];
    reports.forEach(function (report) {
      var artifacts = report.artifacts || [];
      if (!artifacts.length) {
        rows.push({ id: report.id + ':none', report: report, artifact: null });
      } else {
        artifacts.forEach(function (artifact, index) {
          rows.push({ id: report.id + ':' + (artifact.format || index), report: report, artifact: artifact });
        });
      }
    });

    var VALUE_TYPE_LABEL = {
      market: 'Рыночная стоимость',
      investment: 'Инвестиционная стоимость',
      liquidation: 'Ликвидационная стоимость',
      cadastral: 'Кадастровая стоимость',
      replacement: 'Стоимость замещения'
    };
    var APPROACH_LABEL = {
      comparative: 'Сравнительный',
      income: 'Доходный',
      cost: 'Затратный',
      combined: 'Комбинированный'
    };
    var latestSnapshot = null;
    for (var i = 0; i < reports.length; i += 1) {
      if (reports[i].snapshot && reports[i].status === 'ready') { latestSnapshot = reports[i]; break; }
    }
    var snapshotCard = null;
    if (latestSnapshot) {
      var snap = latestSnapshot.snapshot;
      var sProject = snap.project || {};
      var sAsset = snap.asset || {};
      var sAssignment = snap.assignment || {};
      var sCalc = snap.calculation || {};
      var previewRows = [
        ['Номер', (sProject.code || '—') + ' / r' + (latestSnapshot.revision || '—')],
        ['Объект', (U.ASSET_KIND && U.ASSET_KIND[sAsset.kind]) || sAsset.kind || '—'],
        ['Адрес', sAsset.address || '—'],
        ['Вид стоимости', VALUE_TYPE_LABEL[sAssignment.value_type] || sAssignment.value_type || '—'],
        ['Подход', APPROACH_LABEL[sCalc.approach || (sCalc.method_code || '').split('.')[0]] || sCalc.approach || sCalc.method_code || '—'],
        ['Итог', sCalc.value ? U.fmtMoney(sCalc.value, sCalc.currency || 'RUB') : '—']
      ];
      snapshotCard = h(
        P.Card,
        { title: 'Предпросмотр отчёта', subtitle: 'Данные из снапшота финализации — то же, что попадает в DOCX/PDF.' },
        h('dl', { className: 'kv' }, previewRows.map(function (row) {
          return h('div', { key: row[0] }, h('dt', null, row[0]), h('dd', null, row[1]));
        }))
      );
    }

    return h(
      'div',
      { className: 'stack' },
      snapshotCard,
      h(
        P.Card,
        {
          title: 'Отчёты и файлы',
          actions: [
            h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: reportsState.reload, loading: reportsState.refreshing || active.length > 0 }, 'Обновить'),
            h(P.Button, { key: 'generate', variant: 'primary', size: 'sm', iconLeft: h(P.Icon, { name: 'file-check-2', size: 15 }), onClick: function () { setGenerateOpen(true); } }, 'Сформировать отчёт')
          ]
        },
        h(
          'p',
          { className: 'small muted', style: { marginTop: 0 } },
          'Каждая версия отчёта сохраняется отдельно: новый отчёт не перезаписывает предыдущий. Файл выдаётся только по правам, хеш SHA-256 фиксируется при формировании.'
        ),
        active.length
          ? h(P.Banner, { tone: 'info', title: 'Формирование выполняется' }, 'Отчётов в работе: ' + active.length + '. Список обновляется автоматически каждые 2 секунды.')
          : null,
        downloadError ? h('div', { style: { marginTop: 12 } }, h(P.ProblemBanner, { error: downloadError, title: 'Не удалось скачать файл', onDismiss: function () { setDownloadError(null); } })) : null,
        reportsState.error ? h(P.ProblemBanner, { error: reportsState.error, onRetry: reportsState.reload }) : null
      ),

      jobError ? h(P.ProblemBanner, { error: jobError, title: 'Не удалось запустить формирование', onDismiss: function () { setJobError(null); } }) : null,

      jobId
        ? h(Jobs.JobProgress, {
            jobId: jobId,
            label: 'Формирование отчёта',
            onSuccess: function () {
              window.Toast.push('Задача формирования отчёта завершена.', { tone: 'success' });
              reportsState.reload();
              setJobId(null);
            },
            onFailure: function () { reportsState.reload(); }
          })
        : null,

      h(
        P.Card,
        { title: 'История версий отчёта', actions: h(P.Badge, { tone: 'neutral' }, String(reports.length)) },
        h(
          'div',
          { className: 'ock-table-wrap' },
          h(
            'table',
            { className: 'ock-table' },
            h('caption', { className: 'visually-hidden' }, 'Версии отчёта и артефакты'),
            h(
              'thead',
              null,
              h(
                'tr',
                null,
                h('th', { scope: 'col', style: { width: 90 } }, 'Ревизия'),
                h('th', { scope: 'col', style: { width: 110 } }, 'Этап'),
                h('th', { scope: 'col', style: { width: 140 } }, 'Статус'),
                h('th', { scope: 'col', style: { width: 110 } }, 'Формат'),
                h('th', { scope: 'col', style: { width: 110, textAlign: 'right' } }, 'Размер'),
                h('th', { scope: 'col' }, 'SHA-256'),
                h('th', { scope: 'col', style: { width: 170 } }, 'Создан'),
                h('th', { scope: 'col', style: { width: 130 } }, '')
              )
            ),
            h(
              'tbody',
              null,
              reportsState.loading && !rows.length
                ? h('tr', null, h('td', { colSpan: 8 }, h(P.LoadingBlock, { label: 'Загрузка отчётов…' })))
                : rows.length
                  ? rows.map(function (row) {
                      var report = row.report;
                      var artifact = row.artifact;
                      var format = artifact ? artifact.format : null;
                      return h(
                        'tr',
                        { key: row.id },
                        h('td', { className: 'mono' }, U.fmtRevision(report.revision)),
                        h('td', null, report.stage === 'final' ? h(P.Badge, { tone: 'success' }, 'Финальный') : h(P.Badge, { tone: 'neutral' }, 'Черновой')),
                        h(
                          'td',
                          null,
                          h(P.StatusPill, { kind: 'report', status: report.status }),
                          report.warnings && report.warnings.length
                            ? h(
                                'div',
                                {
                                  className: 'small muted',
                                  style: { marginTop: 4 },
                                  title: report.warnings.join('; ')
                                },
                                report.warnings.map(reportWarningText).join('; ')
                              )
                            : null
                        ),
                        h('td', null, format ? h(P.Badge, { tone: 'brand' }, FORMAT_BY_KEY[format] ? FORMAT_BY_KEY[format].label : format.toUpperCase()) : h('span', { className: 'muted small' }, '—')),
                        h('td', { className: 'mono small', style: { textAlign: 'right' } }, artifact ? U.fmtBytes(artifact.size_bytes) : '—'),
                        h('td', { className: 'mono small' }, artifact && artifact.sha256 ? U.shortId(artifact.sha256, 16) : '—'),
                        h('td', { className: 'small' }, U.fmtDateTime(report.created_at)),
                        h(
                          'td',
                          { style: { textAlign: 'right' } },
                          artifact
                            ? h(
                                P.Button,
                                {
                                  variant: 'secondary',
                                  size: 'sm',
                                  loading: downloadKey === report.id + ':' + format,
                                  iconLeft: h(P.Icon, { name: 'download', size: 15 }),
                                  onClick: function () { downloadArtifact(report, format); }
                                },
                                'Скачать'
                              )
                            : h('span', { className: 'small muted' }, report.status === 'failed' ? 'Ошибка' : 'Нет файла')
                        )
                      );
                    })
                  : h(
                      'tr',
                      null,
                      h(
                        'td',
                        { colSpan: 8 },
                        h(P.EmptyState, {
                          icon: 'file-check-2',
                          title: 'Отчётов пока нет',
                          text: 'Сформируйте отчёт после проверки и утверждения ревизии. Доступны DOCX, PDF и XLSX.',
                          action: h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'file-check-2', size: 16 }), onClick: function () { setGenerateOpen(true); } }, 'Сформировать отчёт')
                        })
                      )
                    )
            )
          )
        )
      ),

      h(GenerateReportModal, {
        open: generateOpen,
        projectId: projectId,
        projectStatus: project.status,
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

  function GenerateReportModal(props) {
    var form = Forms.useForm({
      key: 'generate-report',
      initial: { docx: true, pdf: true, xlsx: true, stage: props.projectStatus === 'FINALIZED' ? 'final' : 'draft' },
      validate: function (values) {
        var formats = ['docx', 'pdf', 'xlsx'].filter(function (format) { return values[format]; });
        return Forms.collect(['formats', formats.length ? '' : 'Выберите хотя бы один формат.']);
      },
      onSubmit: async function (values) {
        var formats = ['docx', 'pdf', 'xlsx'].filter(function (format) { return values[format]; });
        var accepted = await API.post('/projects/' + props.projectId + '/reports', {
          formats: formats,
          stage: values.stage
        });
        if (!accepted || !accepted.job_id) {
          throw new API.ApiError({ code: 'invalid_response', title: 'Сервер не вернул задачу', message: 'Ответ 202 не содержит job_id.' }, { status: 202 });
        }
        props.onStarted(accepted);
        return accepted;
      }
    });

    React.useEffect(function () {
      if (props.open) form.reset({ docx: true, pdf: true, xlsx: true, stage: props.projectStatus === 'FINALIZED' ? 'final' : 'draft' });
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Формирование отчёта',
        subtitle: 'Задача выполняется на сервере; файлы появятся в истории версий.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'run', variant: 'primary', onClick: form.submit, loading: form.submitting, iconLeft: h(P.Icon, { name: 'file-check-2', size: 16 }) }, 'Сформировать')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
        : null,
      h(
        'fieldset',
        { className: 'ock-field', style: { border: 'none', padding: 0, margin: 0 } },
        h('legend', { className: 'ock-field__label', style: { padding: 0, marginBottom: 8 } }, 'Форматы'),
        h(
          'div',
          { className: 'row', style: { gap: 18 } },
          FORMATS.map(function (format) {
            return h(P.Checkbox, {
              key: format.value,
              label: format.label,
              checked: !!form.values[format.value],
              onChange: function (event) { form.setField(format.value, event.target.checked); }
            });
          })
        ),
        form.errors.formats ? h('span', { className: 'ock-field__error' }, form.errors.formats) : null
      ),
      h(P.Select, {
        id: 'report-stage',
        label: 'Этап',
        value: form.values.stage,
        onChange: function (event) { form.setField('stage', event.target.value); },
        options: [
          { value: 'draft', label: 'Черновой отчёт (для проверки)' },
          { value: 'final', label: 'Финальный отчёт (после утверждения ревизии)', disabled: props.projectStatus !== 'FINALIZED' }
        ],
        hint: props.projectStatus !== 'FINALIZED' ? 'Финальный отчёт доступен после финализации ревизии.' : undefined
      }),
      h(P.Banner, { tone: 'warning' }, 'Файлы неизменяемы: повторное формирование создаёт новую версию, старые версии сохраняются.')
    );
  }

  window.ProjectReports = ProjectReports;
})();
