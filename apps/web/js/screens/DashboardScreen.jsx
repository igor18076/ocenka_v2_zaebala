/* =====================================================================
   Дашборд (legacy CTL-13): 5 KPI + последние 5 проектов.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var L = window.Layout;
  var API = window.API;
  var Forms = window.Forms;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var KPI = [
    { key: 'total', label: 'Всего проектов', tone: 'neutral', icon: 'folder-kanban' },
    { key: 'active', label: 'В работе', tone: 'info', icon: 'loader-circle' },
    { key: 'in_review', label: 'На проверке', tone: 'warning', icon: 'eye' },
    { key: 'finalized', label: 'Завершено', tone: 'success', icon: 'check-circle-2' },
    { key: 'archived', label: 'Архив', tone: 'outline', icon: 'archive' }
  ];

  function DashboardScreen(props) {
    if (window.Forms && window.Forms.useTitle) window.Forms.useTitle('Дашборд');
    var state = Forms.useAsync(
      function (signal) {
        return API.get('/projects/stats', { signal: signal });
      },
      []
    );

    var data = state.data || { total: 0, active: 0, in_review: 0, finalized: 0, archived: 0, recent: [] };
    var recent = data.recent || [];

    var columns = [
      {
        key: 'title',
        header: 'Проект',
        render: function (project) {
          return h(
            'div',
            null,
            h('div', { className: 'strong' }, project.title || 'Без названия'),
            project.code ? h('div', { className: 'small muted mono' }, project.code) : null
          );
        }
      },
      {
        key: 'status',
        header: 'Этап',
        width: 200,
        render: function (project) { return h(P.StatusPill, { kind: 'project', status: project.status }); }
      },
      {
        key: 'updated_at',
        header: 'Обновлён',
        width: 170,
        render: function (project) { return h('span', { className: 'small muted' }, U.fmtDateTime(project.updated_at)); }
      }
    ];

    return h(
      'div',
      { className: 'stack' },
      h(L.PageHead, {
        title: 'Дашборд',
        subtitle: 'Сводка по проектам организации и последние изменения.',
        actions: h(P.Button, {
          variant: 'secondary',
          iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }),
          onClick: function () { state.reload(); }
        }, 'Обновить')
      }),
      state.error
        ? h(P.ProblemBanner, { error: state.error, onRetry: function () { state.reload(); } })
        : null,
      h(
        'div',
        { className: 'grid-3', style: { gap: 12 } },
        KPI.map(function (item) {
          var value = data[item.key] == null ? 0 : data[item.key];
          return h(
            P.Card,
            { key: item.key, noPad: true },
            h(
              'div',
              { style: { padding: 16, display: 'grid', gap: 6 } },
              h(
                'div',
                { className: 'row', style: { gap: 8, alignItems: 'center' } },
                h(P.Icon, { name: item.icon, size: 16 }),
                h('span', { className: 'small muted' }, item.label)
              ),
              h('div', { style: { fontSize: 28, fontWeight: 700, letterSpacing: '-0.02em' } },
                state.data ? U.fmtNumber(value, 0) : '—')
            )
          );
        })
      ),
      h(
        P.Card,
        { noPad: true, title: 'Последние проекты' },
        h(P.Table, {
          caption: 'Последние 5 обновлённых проектов',
          columns: columns,
          rows: recent,
          loading: state.status === 'loading',
          getRowKey: function (project) { return project.id; },
          onRowClick: function (project) { props.navigate('/projects/' + project.id); },
          empty: h(P.EmptyState, {
            title: 'Проектов пока нет',
            description: 'Создайте первый проект кнопкой «Новый проект».'
          })
        })
      )
    );
  }

  window.DashboardScreen = DashboardScreen;
})();
