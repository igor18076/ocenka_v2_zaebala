/* =====================================================================
   Documents tab: upload (multipart + progress), list, download, extract.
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

  function ProjectDocuments(props) {
    var project = props.project;
    var projectId = props.projectId;
    var docsState = Forms.useAsync(
      function (signal) { return API.get('/projects/' + projectId + '/documents', { signal: signal }); },
      [projectId]
    );
    var [file, setFile] = React.useState(null);
    var [kind, setKind] = React.useState('');
    var [progress, setProgress] = React.useState(null);
    var [uploading, setUploading] = React.useState(false);
    var [uploadError, setUploadError] = React.useState(null);
    var [uploadController, setUploadController] = React.useState(null);
    var [pollDocumentId, setPollDocumentId] = React.useState(null);
    var [downloadingId, setDownloadingId] = React.useState(null);
    var [extractJobId, setExtractJobId] = React.useState(null);
    var [extractingDocId, setExtractingDocId] = React.useState(null);
    var [extractError, setExtractError] = React.useState(null);
    var fileInputRef = React.useRef(null);
    var uploadRef = React.useRef(null);
    var downloadRef = React.useRef(null);
    var canUpload = AppStore.writeAccess() || AppStore.can('document.upload');

    React.useEffect(function () {
      return function () {
        if (uploadRef.current) uploadRef.current.abort();
        if (downloadRef.current) downloadRef.current.abort();
      };
    }, []);

    var documents = (docsState.data && docsState.data.items) || [];

    function submitUpload(event) {
      event.preventDefault();
      if (!file) {
        setUploadError({ message: 'Выберите файл для загрузки.' });
        return;
      }
      var controller = new AbortController();
      uploadRef.current = controller;
      setUploadController(controller);
      setUploading(true);
      setUploadError(null);
      setProgress({ loaded: 0, total: file.size || 0, percent: 0 });
      var formData = new FormData();
      formData.append('file', file);
      if (kind.trim()) formData.append('kind', kind.trim());

      API.upload('/projects/' + projectId + '/documents', formData, {
        signal: controller.signal,
        onProgress: function (value) { setProgress(value); }
      })
        .then(function (document) {
          window.Toast.push('Документ загружен: ' + (document && document.filename ? document.filename : file.name), { tone: 'success' });
          setFile(null);
          setKind('');
          setProgress(null);
          if (fileInputRef.current) fileInputRef.current.value = '';
          docsState.reload();
          // Загрузка документа поднимает ревизию проекта — перечитываем её,
          // иначе следующие правки получат 409 (revision_conflict).
          if (props.onProjectChange) props.onProjectChange();
          if (document && document.status === 'pending') setPollDocumentId(document.id);
        })
        .catch(function (error) {
          if (API.isAbort(error)) {
            window.Toast.push('Загрузка отменена.', { tone: 'warning' });
            return;
          }
          setUploadError(error);
        })
        .then(function () {
          setUploading(false);
          setUploadController(null);
          uploadRef.current = null;
        });
    }

    function cancelUpload() {
      if (uploadController) uploadController.abort();
    }

    function download(document) {
      setDownloadingId(document.id);
      if (downloadRef.current) downloadRef.current.abort();
      var controller = new AbortController();
      downloadRef.current = controller;
      API.download('/projects/' + projectId + '/documents/' + document.id + '/content', {
        fallbackName: document.filename || 'document',
        signal: controller.signal
      })
        .then(function (result) {
          U.downloadBlob(result.blob, result.filename || document.filename);
        })
        .catch(function (error) {
          if (!API.isAbort(error)) window.Toast.error(error);
        })
        .then(function () {
          setDownloadingId(null);
          if (downloadRef.current === controller) downloadRef.current = null;
        });
    }

    function extract(document) {
      setExtractError(null);
      setExtractingDocId(document.id);
      API.post('/projects/' + projectId + '/documents/' + document.id + '/extract')
        .then(function (accepted) {
          if (accepted && accepted.job_id) {
            setExtractJobId(accepted.job_id);
            window.Toast.push('Извлечение запущено. Факты появятся после завершения задачи.', { tone: 'default' });
          } else {
            setExtractError({ message: 'Сервер не вернул идентификатор задачи.' , name: 'ApiError' });
          }
        })
        .catch(function (error) { setExtractError(error); })
        .then(function () { setExtractingDocId(null); });
    }

    var columns = [
      {
        key: 'filename',
        header: 'Документ',
        render: function (document) {
          return h(
            'div',
            { style: { minWidth: 0 } },
            h('div', { className: 'strong', style: { overflowWrap: 'anywhere' } }, document.filename || 'Без имени'),
            h(
              'div',
              { className: 'row small muted', style: { gap: 8 } },
              document.kind ? h('span', null, document.kind) : null,
              document.mime ? h('span', { className: 'mono' }, document.mime) : null,
              document.version ? h('span', null, 'v' + document.version) : null
            )
          );
        }
      },
      {
        key: 'size',
        header: 'Размер',
        width: 110,
        align: 'right',
        render: function (document) { return h('span', { className: 'mono small' }, U.fmtBytes(document.size_bytes)); }
      },
      {
        key: 'status',
        header: 'Статус',
        width: 140,
        render: function (document) {
          return h(
            'div',
            null,
            h(P.StatusPill, { kind: 'document', status: document.status }),
            document.rejection_reason ? h('div', { className: 'small', style: { color: 'var(--danger-text)', marginTop: 4 } }, document.rejection_reason) : null
          );
        }
      },
      {
        key: 'sha256',
        header: 'SHA-256',
        width: 150,
        render: function (document) {
          if (!document.sha256) return h('span', { className: 'muted small' }, '—');
          return h(
            'div',
            { className: 'row small mono', style: { gap: 6 } },
            h('span', { title: document.sha256 }, U.shortId(document.sha256, 12)),
            h(P.CopyInline, { value: document.sha256, title: 'Скопировать SHA-256' })
          );
        }
      },
      {
        key: 'uploaded_at',
        header: 'Загружен',
        width: 160,
        render: function (document) { return h('span', { className: 'small' }, U.fmtDateTime(document.uploaded_at)); }
      },
      {
        key: 'actions',
        header: 'Действия',
        width: 250,
        align: 'right',
        render: function (document) {
          return h(
            'div',
            { className: 'table-actions' },
            h(
              P.Button,
              {
                variant: 'secondary',
                size: 'sm',
                loading: downloadingId === document.id,
                iconLeft: h(P.Icon, { name: 'download', size: 15 }),
                onClick: function () { download(document); }
              },
              'Скачать'
            ),
            h(
              P.Button,
              {
                variant: 'secondary',
                size: 'sm',
                loading: extractingDocId === document.id,
                disabled: document.status !== 'available',
                title: document.status !== 'available' ? 'Извлечение доступно только для документа в статусе «Доступен»' : undefined,
                iconLeft: h(P.Icon, { name: 'scan-text', size: 15 }),
                onClick: function () { extract(document); }
              },
              'Извлечь'
            )
          );
        }
      }
    ];

    return h(
      'div',
      { className: 'stack' },
      h(P.Card, {
        title: 'Загрузка документа',
        actions: h(P.Badge, { tone: 'outline' }, 'multipart/form-data')
      },
        canUpload
          ? h(
              'form',
              { onSubmit: submitUpload, noValidate: true },
              h(
                'div',
                { className: 'stack--tight', style: { display: 'flex', flexDirection: 'column', gap: 12 } },
                h(
                  'div',
                  { className: 'grid-2' },
                  h(
                    'div',
                    null,
                    h(
                      'label',
                      { className: 'ock-field__label', htmlFor: 'doc-file' },
                      'Файл',
                      h('span', { className: 'ock-field__req', 'aria-hidden': 'true' }, '*')
                    ),
                    h('input', {
                      id: 'doc-file',
                      ref: fileInputRef,
                      type: 'file',
                      className: 'ock-input__el',
                      style: {
                        display: 'block',
                        width: '100%',
                        padding: '8px 12px',
                        minHeight: 38,
                        background: 'var(--surface-card)',
                        border: '1px solid var(--border-default)',
                        borderRadius: 'var(--radius-md)',
                        marginTop: 6
                      },
                      disabled: uploading,
                      onChange: function (event) {
                        setFile(event.target.files && event.target.files[0] ? event.target.files[0] : null);
                        setUploadError(null);
                      }
                    }),
                    h('span', { className: 'ock-field__hint' }, 'Допустимые типы и максимальный размер определяет сервер; при отказе будет показана причина.')
                  ),
                  h(P.Input, {
                    id: 'doc-kind',
                    label: 'Тип документа',
                    value: kind,
                    onChange: function (event) { setKind(event.target.value); },
                    maxLength: 50,
                    disabled: uploading,
                    hint: 'Необязательно: договор, отчёт, выписка, фото и т. п.'
                  })
                ),
                progress
                  ? h(P.ProgressBar, {
                      value: progress.percent || 0,
                      label: 'Загрузка: ' + U.fmtBytes(progress.loaded) + ' из ' + U.fmtBytes(progress.total),
                      tone: 'brand'
                    })
                  : null,
                uploadError
                  ? h(P.ProblemBanner, {
                      error: uploadError,
                      title: uploadError.status === 413 ? 'Файл слишком большой' : uploadError.status === 415 ? 'Недопустимый тип файла' : 'Не удалось загрузить документ',
                      onDismiss: function () { setUploadError(null); }
                    })
                  : null,
                h(
                  'div',
                  { className: 'row row--between' },
                  h('span', { className: 'small muted' }, file ? 'Выбран файл: ' + file.name : 'Файл не выбран'),
                  h(
                    Forms.FormActions,
                    null,
                    uploading ? h(P.Button, { variant: 'ghost', onClick: cancelUpload }, 'Отменить загрузку') : null,
                    h(
                      P.Button,
                      { type: 'submit', variant: 'primary', loading: uploading, disabled: !file, iconLeft: h(P.Icon, { name: 'upload', size: 16 }) },
                      'Загрузить'
                    )
                  )
                )
              )
            )
          : h(P.Banner, { tone: 'info', title: 'Загрузка недоступна' }, 'Нет права document.upload для активной организации.')
      ),

      pollDocumentId
        ? h(DocumentStatusWatcher, {
            projectId: projectId,
            documentId: pollDocumentId,
            onSettled: function (document) {
              setPollDocumentId(null);
              docsState.reload();
              if (document && document.status === 'available') {
                window.Toast.push('Документ проверен и доступен.', { tone: 'success' });
              } else if (document && document.status === 'rejected') {
                window.Toast.push('Документ отклонён: ' + (document.rejection_reason || 'причина не указана'), { tone: 'danger' });
              }
            }
          })
        : null,

      extractJobId
        ? h(Jobs.JobProgress, {
            jobId: extractJobId,
            label: 'Извлечение фактов из документа',
            onSuccess: function () {
              window.Toast.push('Извлечение завершено. Проверьте предложенные факты в разделе «Факты».', { tone: 'success' });
              docsState.reload();
              // Извлечение создаёт факты и поднимает ревизию проекта.
              if (props.onProjectChange) props.onProjectChange();
              setExtractJobId(null);
            },
            onFailure: function () { docsState.reload(); }
          })
        : null,

      extractError
        ? h(P.ProblemBanner, {
            error: extractError,
            title: 'Не удалось запустить извлечение',
            onDismiss: function () { setExtractError(null); }
          })
        : null,

      docsState.error
        ? h(P.ProblemBanner, { error: docsState.error, onRetry: docsState.reload })
        : h(
            P.Card,
            {
              title: 'Документы проекта',
              actions: [
                h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: docsState.reload, loading: docsState.refreshing }, 'Обновить'),
                h(P.Badge, { key: 'count', tone: 'neutral' }, String(documents.length))
              ]
            },
            h(P.Table, {
              caption: 'Документы проекта',
              columns: columns,
              rows: documents,
              loading: docsState.loading,
              getRowKey: function (document) { return document.id; },
              empty: docsState.loading
                ? undefined
                : h(P.EmptyState, {
                    icon: 'file-text',
                    title: 'Документов пока нет',
                    text: 'Загрузите договор, выписку или отчёт — из документов можно извлечь факты для расчёта.'
                  })
            })
          )
    );
  }

  /* Polls document metadata until the server leaves the pending state. */
  function DocumentStatusWatcher(props) {
    React.useEffect(function () {
      var controller = new AbortController();
      var startedAt = Date.now();
      var timer = null;

      function poll() {
        API.get('/projects/' + props.projectId + '/documents/' + props.documentId, { signal: controller.signal, retries: 0 })
          .then(function (document) {
            if (controller.signal.aborted) return;
            if (document && document.status !== 'pending') {
              props.onSettled(document);
              return;
            }
            if (Date.now() - startedAt > 60000) {
              props.onSettled(document);
              return;
            }
            timer = window.setTimeout(poll, 2000);
          })
          .catch(function (error) {
            if (!API.isAbort(error)) props.onSettled(null);
          });
      }

      timer = window.setTimeout(poll, 1200);
      return function () {
        controller.abort();
        if (timer) window.clearTimeout(timer);
      };
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.documentId, props.projectId]);

    return h(P.InlineLoader, { label: 'Проверяем документ…' });
  }

  window.ProjectDocuments = ProjectDocuments;
})();
