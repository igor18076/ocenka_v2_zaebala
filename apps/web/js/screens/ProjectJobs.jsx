/* =====================================================================
   Project jobs tab: list of background jobs with live status.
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

  function ProjectJobs(props) {
    var projectId = props.projectId;
    var [items, setItems] = React.useState([]);
    var [nextCursor, setNextCursor] = React.useState(null);
    var [loading, setLoading] = React.useState(true);
    var [loadingMore, setLoadingMore] = React.useState(false);
    var [error, setError] = React.useState(null);
    var [tick, setTick] = React.useState(0);
    var [actionKey, setActionKey] = React.useState('');

    React.useEffect(function () {
      var controller = new AbortController();
      setLoading(true);
      setError(null);
      API.get('/jobs', { signal: controller.signal, query: { project_id: projectId, limit: 25 } })
        .then(function (data) {
          setItems((data && data.items) || []);
          setNextCursor((data && data.next_cursor) || null);
        })
        .catch(function (loadError) { if (!API.isAbort(loadError)) setError(loadError); })
        .then(function () { if (!controller.signal.aborted) setLoading(false); });
      return function () { controller.abort(); };
    }, [projectId, tick]);

    var active = items.some(function (job) { return U.JOB_TERMINAL.indexOf(job.status) === -1; });

    React.useEffect(function () {
      if (!active) return undefined;
      var timer = window.setTimeout(function () { setTick(function (value) { return value + 1; }); }, 2000);
      return function () { window.clearTimeout(timer); };
    }, [active, items]);

    function loadMore() {
      if (!nextCursor || loadingMore) return;
      setLoadingMore(true);
      API.get('/jobs', { query: { project_id: projectId, limit: 25, cursor: nextCursor } })
        .then(function (data) {
          setItems(function (previous) { return previous.concat((data && data.items) || []); });
          setNextCursor((data && data.next_cursor) || null);
        })
        .catch(function (loadError) { window.Toast.error(loadError); })
        .then(function () { setLoadingMore(false); });
    }

    function jobAction(job, action) {
      var key = job.id + ':' + action;
      setActionKey(key);
      API.post('/jobs/' + job.id + '/' + action)
        .then(function () {
          window.Toast.push(action === 'cancel' ? 'Отмена задачи запрошена.' : 'Повтор задачи запущен.', { tone: 'success' });
          setTick(function (value) { return value + 1; });
        })
        .catch(function (actionError) { if (!API.isAbort(actionError)) window.Toast.error(actionError); })
        .then(function () { setActionKey(''); });
    }

    return h(
      'div',
      { className: 'stack' },
      h(
        P.Card,
        {
          title: 'Фоновые задания проекта',
          actions: [
            h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: function () { setTick(function (value) { return value + 1; }); }, loading: loading }, 'Обновить'),
            active ? h(P.Badge, { key: 'live', tone: 'info', pill: true, dot: true }, 'Обновляется автоматически') : null
          ]
        },
        h(
          'p',
          { className: 'small muted', style: { marginTop: 0 } },
          'Журнал асинхронных операций: извлечение фактов, поиск аналогов, расчёт, генерация черновика и отчёта, финализация. Ошибки можно повторить, выполняющиеся задачи — отменить.'
        ),
        h(P.Table, {
          caption: 'Фоновые задания проекта',
          columns: [
            { key: 'type', header: 'Тип', width: 210, render: function (job) { return h('span', { className: 'mono small' }, job.type || '—'); } },
            {
              key: 'status',
              header: 'Состояние',
              width: 200,
              render: function (job) {
                return h(
                  'div',
                  { style: { minWidth: 140 } },
                  h(P.StatusPill, { kind: 'job', status: job.status }),
                  h('div', { className: 'progress-mini', style: { marginTop: 6 } }, h('div', { className: 'progress-mini__fill', style: { width: Math.max(0, Math.min(100, Number(job.progress) || 0)) + '%' } }))
                );
              }
            },
            {
              key: 'progress',
              header: 'Готовность',
              width: 100,
              align: 'right',
              render: function (job) { return h('span', { className: 'mono' }, (job.progress == null ? 0 : job.progress) + '%'); }
            },
            {
              key: 'created_at',
              header: 'Создано',
              width: 160,
              render: function (job) { return h('span', { className: 'small' }, U.fmtDateTime(job.created_at)); }
            },
            {
              key: 'error',
              header: 'Ошибка',
              render: function (job) {
                if (!job.error_code) return h('span', { className: 'muted small' }, '—');
                return h(
                  'div',
                  { className: 'small', style: { color: 'var(--danger-text)' } },
                  h('div', { className: 'mono' }, job.error_code),
                  job.error_detail ? h('div', null, job.error_detail) : null
                );
              }
            },
            {
              key: 'actions',
              header: 'Действия',
              width: 200,
              align: 'right',
              render: function (job) {
                var canCancel = ['queued', 'running'].indexOf(job.status) !== -1;
                var canRetry = job.status === 'failed' || job.status === 'cancelled';
                if (!canCancel && !canRetry) return h('span', { className: 'small muted' }, '—');
                return h(
                  'div',
                  { className: 'table-actions' },
                  canCancel
                    ? h(P.Button, { variant: 'ghost', size: 'sm', loading: actionKey === job.id + ':cancel', onClick: function () { jobAction(job, 'cancel'); } }, 'Отменить')
                    : null,
                  canRetry
                    ? h(P.Button, { variant: 'secondary', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), loading: actionKey === job.id + ':retry', onClick: function () { jobAction(job, 'retry'); } }, 'Повторить')
                    : null
                );
              }
            }
          ],
          rows: items,
          loading: loading,
          getRowKey: function (job) { return job.id; },
          empty: loading
            ? undefined
            : h(P.EmptyState, {
                icon: 'activity',
                title: 'Заданий пока нет',
                text: 'Здесь появятся фоновые операции проекта: извлечение, поиск аналогов, расчёт, отчёты.'
              })
        }),
        error ? h('div', { style: { marginTop: 12 } }, h(P.ProblemBanner, { error: error, onRetry: function () { setTick(function (value) { return value + 1; }); } })) : null,
        nextCursor || loadingMore
          ? h('div', { className: 'row', style: { justifyContent: 'center', marginTop: 14 } },
              h(P.Button, { variant: 'secondary', onClick: loadMore, loading: loadingMore }, 'Показать ещё задания'))
          : null
      )
    );
  }

  window.ProjectJobs = ProjectJobs;
})();
