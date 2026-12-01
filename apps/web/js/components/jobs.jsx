/* =====================================================================
   Ocenka Platform — background job polling (202 + GET /jobs/{id}).
   Exposed as window.Jobs.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var POLL_INTERVAL_MS = 1500;

  /* Watches one job until a terminal status, aborting on unmount/job change. */
  function useJobWatcher(jobId, handlers) {
    var options = handlers || {};
    var jobState = React.useState(null);
    var job = jobState[0];
    var setJob = jobState[1];
    var errorState = React.useState(null);
    var error = errorState[0];
    var setError = errorState[1];
    var runningState = React.useState(!!jobId);
    var running = runningState[0];
    var setRunning = runningState[1];
    var handlersRef = React.useRef(options);
    handlersRef.current = options;

    React.useEffect(function () {
      if (!jobId) {
        setJob(null);
        setError(null);
        setRunning(false);
        return undefined;
      }
      var controller = new AbortController();
      var alive = true;
      setError(null);
      setRunning(true);
      setJob(null);

      API.waitForJob(jobId, {
        signal: controller.signal,
        intervalMs: POLL_INTERVAL_MS,
        onUpdate: function (next) {
          if (alive) setJob(next);
        }
      })
        .then(function (finished) {
          if (!alive) return;
          setJob(finished);
          setRunning(false);
          if (finished.status === 'succeeded') {
            if (handlersRef.current.onSuccess) handlersRef.current.onSuccess(finished);
          } else if (handlersRef.current.onFailure) {
            handlersRef.current.onFailure(finished);
          }
        })
        .catch(function (pollError) {
          if (!alive || API.isAbort(pollError)) return;
          setRunning(false);
          setError(pollError);
          if (handlersRef.current.onFailure) handlersRef.current.onFailure(pollError);
        });

      return function () {
        alive = false;
        controller.abort();
      };
    }, [jobId]);

    function cancel() {
      if (!jobId) return Promise.resolve(null);
      return API.post('/jobs/' + jobId + '/cancel').then(function (next) {
        if (next) setJob(next);
        return next;
      });
    }

    return { job: job, error: error, running: running, cancel: cancel };
  }

  function JobProgress(props) {
    var watcher = useJobWatcher(props.jobId, {
      onSuccess: props.onSuccess,
      onFailure: props.onFailure
    });
    var [cancelling, setCancelling] = React.useState(false);
    var [cancelError, setCancelError] = React.useState(null);

    if (!props.jobId) return null;

    var job = watcher.job;
    var status = job ? job.status : 'queued';
    var progress = job && job.progress != null ? Math.max(0, Math.min(100, Number(job.progress))) : 0;
    var failed = watcher.error || cancelError || (job && job.status === 'failed');
    var terminal = watcher.error || (job && U.JOB_TERMINAL.indexOf(job.status) !== -1);

    function onCancel() {
      setCancelling(true);
      watcher
        .cancel()
        .catch(function (error) { setCancelError(error); })
        .then(function () { setCancelling(false); });
    }

    return h(
      'div',
      { className: 'job-card', role: 'status', 'aria-live': 'polite' },
      h('span', { style: { display: 'inline-flex', color: failed ? 'var(--danger)' : 'var(--text-muted)' }, 'aria-hidden': 'true' },
        watcher.running ? h(P.Spinner, null) : h(P.Icon, { name: failed ? 'circle-alert' : job && job.status === 'succeeded' ? 'circle-check' : 'clock', size: 18 })
      ),
      h(
        'div',
        { className: 'job-card__main' },
        h(
          'div',
          { className: 'job-card__title' },
          props.label || 'Фоновая задача',
          ' ',
          h(P.StatusPill, { kind: 'job', status: status })
        ),
        h(
          'div',
          { className: 'job-card__meta' },
          job && job.type ? 'Тип: ' + job.type + '. ' : '',
          job && job.id ? 'ID: ' + U.shortId(job.id, 8) + '. ' : '',
          watcher.running ? 'Опрос состояния каждые ' + POLL_INTERVAL_MS / 1000 + ' с.' : terminal ? 'Задача завершена.' : 'Ожидание запуска.'
        ),
        job ? h(P.ProgressBar, { value: progress, label: 'Готовность', tone: job.status === 'failed' ? 'warning' : 'brand', style: { marginTop: 8 } }) : null,
        job && job.error_code ? h('div', { className: 'banner__trace' }, 'Код ошибки: ' + job.error_code + (job.error_detail ? ' — ' + job.error_detail : '')) : null,
        watcher.error ? h('div', { className: 'banner__trace', style: { color: 'var(--danger-text)' } }, API.errorText(watcher.error)) : null,
        cancelError ? h('div', { className: 'banner__trace', style: { color: 'var(--danger-text)' } }, 'Не удалось отменить задачу: ' + API.errorText(cancelError)) : null
      ),
      watcher.running && job
        ? h(
            P.Button,
            { variant: 'ghost', size: 'sm', onClick: onCancel, loading: cancelling, disabled: job.status === 'cancel_requested' },
            'Отменить задачу'
          )
        : null,
      job && job.status === 'failed'
        ? h(
            P.Button,
            {
              variant: 'secondary',
              size: 'sm',
              iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }),
              onClick: function () {
                API.post('/jobs/' + job.id + '/retry')
                  .then(function (next) {
                    if (props.onRetryStarted) props.onRetryStarted(next);
                  })
                  .catch(function (error) { window.Toast.error(error); });
              }
            },
            'Повторить'
          )
        : null
    );
  }

  function JobTerminalNote(props) {
    if (!props.jobId) return null;
    var job = props.job;
    return h(P.InlineLoader, { label: props.label || 'Задача выполняется…' });
  }

  window.Jobs = {
    POLL_INTERVAL_MS: POLL_INTERVAL_MS,
    useJobWatcher: useJobWatcher,
    JobProgress: JobProgress,
    JobTerminalNote: JobTerminalNote
  };
})();
