/* =====================================================================
   Канбан-доска (legacy CTL-01): 6 колонок по этапам оценки.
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

  function BoardCard(props) {
    var project = props.project;
    return h(
      'button',
      {
        type: 'button',
        className: 'ock-card',
        style: {
          display: 'grid', gap: 6, padding: 12, textAlign: 'left', cursor: 'pointer',
          boxShadow: 'var(--card-ring)', border: '1px solid var(--border)', width: '100%',
          background: 'var(--surface-card, #fff)'
        },
        onClick: function () { props.navigate('/projects/' + project.id); }
      },
      h('div', { className: 'strong' }, project.title || 'Без названия'),
      h('div', { className: 'row', style: { gap: 8, justifyContent: 'space-between' } },
        h('span', { className: 'small muted mono' }, project.code || '—'),
        h(P.StatusPill, { kind: 'project', status: project.status })),
      h('div', { className: 'small muted' }, 'обновлён ' + U.fmtDateTime(project.updated_at))
    );
  }

  function BoardScreen(props) {
    if (window.Forms && window.Forms.useTitle) window.Forms.useTitle('Доска проектов');
    var state = Forms.useAsync(
      function (signal) {
        return API.get('/projects/board?per_column=30', { signal: signal });
      },
      []
    );

    var columns = (state.data && state.data.columns) || [];

    return h(
      'div',
      { className: 'stack' },
      h(L.PageHead, {
        title: 'Доска проектов',
        subtitle: 'Шесть этапов оценки: от черновика до завершённого отчёта.',
        actions: h(P.Button, {
          variant: 'secondary',
          iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }),
          onClick: function () { state.reload(); }
        }, 'Обновить')
      }),
      state.error
        ? h(P.ProblemBanner, { error: state.error, onRetry: function () { state.reload(); } })
        : null,
      state.status === 'loading'
        ? h(P.SkeletonRows, { count: 4 })
        : h(
            'div',
            {
              style: {
                display: 'grid', gridAutoFlow: 'column', gridAutoColumns: 'minmax(260px, 1fr)',
                gap: 12, alignItems: 'start', overflowX: 'auto', paddingBottom: 8
              }
            },
            columns.map(function (column) {
              return h(
                'div',
                {
                  key: column.key,
                  style: {
                    display: 'grid', gap: 8, padding: 10, borderRadius: 12,
                    background: 'var(--surface-sunken, #f8fafc)', minHeight: 200
                  }
                },
                h('div', { className: 'row', style: { justifyContent: 'space-between', alignItems: 'center' } },
                  h('div', { className: 'strong' }, column.title),
                  h(P.Badge, { tone: 'neutral' }, String(column.total || 0))),
                (column.items || []).length
                  ? (column.items || []).map(function (project) {
                      return h(BoardCard, { key: project.id, project: project, navigate: props.navigate });
                    })
                  : h('div', { className: 'small muted', style: { padding: '8px 4px' } }, 'Пусто'),
                column.total > (column.items || []).length
                  ? h('div', { className: 'small muted' },
                      'Ещё ' + (column.total - column.items.length) + ' — откройте «Проекты»')
                  : null
              );
            })
          )
    );
  }

  window.BoardScreen = BoardScreen;
})();
