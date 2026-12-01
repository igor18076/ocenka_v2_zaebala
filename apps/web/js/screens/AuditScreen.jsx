/* =====================================================================
   Audit & notifications panel (polling via AppStore).
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var L = window.Layout;
  var Forms = window.Forms;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  function AuditScreen(props) {
    var state = AppStore.useAppStore();
    var [items, setItems] = React.useState([]);
    var [nextCursor, setNextCursor] = React.useState(null);
    var [loading, setLoading] = React.useState(true);
    var [loadingMore, setLoadingMore] = React.useState(false);
    var [error, setError] = React.useState(null);
    var [projectFilter, setProjectFilter] = React.useState((props.route && props.route.query && props.route.query.project_id) || '');
    var [tick, setTick] = React.useState(0);

    Forms.useTitle('Аудит и уведомления');

    var canRead = AppStore.can('audit.read') || AppStore.isOrgAdmin();

    React.useEffect(function () {
      if (!canRead) {
        setLoading(false);
        return undefined;
      }
      var controller = new AbortController();
      setLoading(true);
      setError(null);
      API.get('/audit', {
        signal: controller.signal,
        query: { limit: 50, project_id: projectFilter.trim() || undefined }
      })
        .then(function (data) {
          setItems((data && data.items) || []);
          setNextCursor((data && data.next_cursor) || null);
        })
        .catch(function (loadError) {
          if (API.isAbort(loadError)) return;
          setError(loadError);
        })
        .then(function () { if (!controller.signal.aborted) setLoading(false); });
      return function () { controller.abort(); };
    }, [canRead, projectFilter, tick]);

    function loadMore() {
      if (!nextCursor || loadingMore) return;
      setLoadingMore(true);
      API.get('/audit', { query: { limit: 50, project_id: projectFilter.trim() || undefined, cursor: nextCursor } })
        .then(function (data) {
          setItems(function (previous) { return previous.concat((data && data.items) || []); });
          setNextCursor((data && data.next_cursor) || null);
        })
        .catch(function (loadError) { window.Toast.error(loadError); })
        .then(function () { setLoadingMore(false); });
    }

    var notifications = AppStore.notificationsSorted();

    var auditColumns = [
      { key: 'created_at', header: 'Время', width: 170, render: function (event) { return h('span', { className: 'small' }, U.fmtDateTime(event.created_at)); } },
      { key: 'action', header: 'Действие', width: 260, render: function (event) { return h('span', { className: 'mono small', style: { overflowWrap: 'anywhere' } }, event.action || '—'); } },
      {
        key: 'target',
        header: 'Объект',
        render: function (event) {
          return h(
            'div',
            { className: 'small' },
            h('div', null, (event.target_type || '—') + (event.target_id ? ' · ' + U.shortId(event.target_id, 8) : '')),
            event.project_id ? h('div', { className: 'muted mono' }, 'проект ' + U.shortId(event.project_id, 8)) : null
          );
        }
      },
      {
        key: 'actor',
        header: 'Автор',
        width: 160,
        render: function (event) { return h('span', { className: 'small mono' }, event.actor_id ? U.shortId(event.actor_id, 12) : 'система'); }
      },
      {
        key: 'result',
        header: 'Результат',
        width: 120,
        render: function (event) { return h(P.Badge, { tone: /fail|denied|error/i.test(event.result || '') ? 'danger' : 'success' }, event.result || '—'); }
      },
      {
        key: 'correlation',
        header: 'Trace',
        width: 140,
        render: function (event) {
          return event.correlation_id
            ? h('span', { className: 'row', style: { gap: 6 } }, h('span', { className: 'mono small' }, U.shortId(event.correlation_id, 10)), h(P.CopyInline, { value: event.correlation_id, title: 'Скопировать correlation_id' }))
            : h('span', { className: 'muted small' }, '—');
        }
      }
    ];

    return h(
      React.Fragment,
      null,
      h(L.PageHead, {
        title: 'Аудит и уведомления',
        subtitle: 'Журнал значимых действий организации и персональные уведомления о статусах задач.',
        actions: [
          h(P.Button, {
            key: 'refresh',
            variant: 'secondary',
            iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }),
            onClick: function () {
              setTick(function (value) { return value + 1; });
              AppStore.refreshNotifications();
            }
          }, 'Обновить'),
          h(P.Badge, { key: 'unread', tone: state.unreadCount ? 'brand' : 'neutral', pill: true, dot: true }, 'Непрочитанных: ' + state.unreadCount)
        ]
      }),

      h(
        'div',
        { className: 'audit-layout' },
        h(
          P.Card,
          {
            title: 'Журнал действий',
            actions: canRead ? h(P.Badge, { tone: 'neutral' }, String(items.length)) : null
          },
          canRead
            ? h(React.Fragment, null,
                h(
                  'div',
                  { className: 'page-toolbar' },
                  h(
                    'div',
                    { className: 'page-toolbar__grow', style: { maxWidth: 380 } },
                    h(P.Input, {
                      id: 'audit-project',
                      label: 'Фильтр по проекту (UUID)',
                      value: projectFilter,
                      onChange: function (event) { setProjectFilter(event.target.value); },
                      placeholder: 'Необязательно',
                      className: 'mono'
                    })
                  )
                ),
                error
                  ? h(P.ProblemBanner, {
                      error: error,
                      title: error.status === 403 ? 'Нет права audit.read' : 'Не удалось загрузить журнал',
                      description: error.status === 404 ? 'Эндпоинт аудита ещё не реализован сервером.' : undefined,
                      onRetry: function () { setTick(function (value) { return value + 1; }); }
                    })
                  : h(P.Table, {
                      caption: 'Журнал действий организации',
                      columns: auditColumns,
                      rows: items,
                      loading: loading,
                      getRowKey: function (event) { return event.id; },
                      empty: loading
                        ? undefined
                        : h(P.EmptyState, { icon: 'scroll-text', title: 'Событий нет', text: 'Значимых действий по выбранному фильтру не зафиксировано.' })
                    }),
                nextCursor || loadingMore
                  ? h('div', { className: 'row', style: { justifyContent: 'center', marginTop: 14 } },
                      h(P.Button, { variant: 'secondary', onClick: loadMore, loading: loadingMore }, 'Показать ещё события'))
                  : null
              )
            : h(P.EmptyState, {
                icon: 'shield-x',
                title: 'Журнал недоступен',
                text: 'Для просмотра журнала нужно право audit.read. Обратитесь к администратору организации.'
              })
        ),

        h(
          P.Card,
          {
            title: 'Уведомления',
            actions: [
              state.notificationsLoading ? h(P.Spinner, { key: 'spinner' }) : null,
              h(P.Button, { key: 'refresh', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: function () { AppStore.refreshNotifications(); } }, 'Обновить')
            ]
          },
          state.notificationsError
            ? h(P.Banner, { tone: 'warning', title: 'Уведомления недоступны' }, state.notificationsError)
            : notifications.length
              ? h(
                  'ul',
                  { className: 'list-reset', style: { display: 'flex', flexDirection: 'column', gap: 8 } },
                  notifications.map(function (notification) {
                    var unread = !notification.read_at;
                    return h(
                      'li',
                      {
                        key: notification.id,
                        style: {
                          padding: '10px 12px',
                          borderRadius: 'var(--radius-md)',
                          border: '1px solid ' + (unread ? 'var(--blue-200)' : 'var(--border-subtle)'),
                          background: unread ? 'var(--blue-50)' : 'var(--surface-card)'
                        }
                      },
                      h(
                        'div',
                        { className: 'row row--between', style: { gap: 8 } },
                        h('div', { className: 'strong', style: { fontSize: 'var(--text-sm)' } }, notification.title || 'Уведомление'),
                        unread ? h(P.Badge, { tone: 'brand', pill: true, dot: true }, 'Новое') : null
                      ),
                      notification.body ? h('div', { className: 'small', style: { marginTop: 4, color: 'var(--text-body)' } }, notification.body) : null,
                      h(
                        'div',
                        { className: 'row small muted', style: { gap: 10, marginTop: 6 } },
                        h('span', null, U.fmtDateTime(notification.created_at)),
                        notification.type ? h('span', { className: 'mono' }, notification.type) : null,
                        notification.project_id
                          ? h('button', {
                              type: 'button',
                              className: 'ock-btn ock-btn--link small',
                              onClick: function () { props.navigate('/projects/' + notification.project_id); }
                            }, 'Открыть проект')
                          : null,
                        notification.job_id
                          ? h('span', { className: 'mono' }, 'job ' + U.shortId(notification.job_id, 8))
                          : null
                      )
                    );
                  })
                )
              : h(P.EmptyState, {
                  icon: 'bell',
                  title: 'Уведомлений нет',
                  text: 'Здесь появятся сообщения о завершении задач, решениях проверки и изменениях ревизий. Список обновляется автоматически каждые 20 секунд.'
                })
        )
      )
    );
  }

  window.AuditScreen = AuditScreen;
})();
