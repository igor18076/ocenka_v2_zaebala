/* =====================================================================
   History tab: background jobs, calculation history (with actuality/stale)
   and review decisions. Audit log itself is available via /audit for roles
   with audit.read; here the user sees project-scoped history.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var CALC_STATUS = { pending: 'Выполняется', computed: 'Рассчитан', approved: 'Утверждён', superseded: 'Заменён', failed: 'Ошибка' };

  function CalculationsHistory(props) {
    var state = Forms.useAsync(
      function (signal) { return API.get('/projects/' + props.projectId + '/calculations', { signal: signal }); },
      [props.projectId, props.project.revision]
    );
    var items = (state.data && state.data.items) || [];
    if (state.loading && !state.data) return h(P.SkeletonRows, { count: 3 });
    if (state.error) return h(P.ProblemBanner, { error: state.error, onRetry: state.reload });
    return h(P.Card, { title: 'История расчётов', subtitle: 'Все версии сохраняются; ранее выполненные расчёты не перезаписываются.' },
      items.length
        ? h(P.Table, {
            caption: 'История расчётов проекта',
            columns: [
              { key: 'created_at', label: 'Дата', render: function (c) { return U.fmtDateTime(c.created_at); } },
              { key: 'method', label: 'Методика', render: function (c) { return h('div', null, h('div', { className: 'mono small' }, c.method_code || '—'), h('div', { className: 'small muted' }, 'v' + (c.method_version || '?'))); } },
              { key: 'revision', label: 'Ревизия', render: function (c) { return U.fmtRevision(c.revision); } },
              { key: 'value', label: 'Стоимость', render: function (c) { var r = c.result || {}; return r.value != null ? U.fmtMoney(r.value, r.currency || 'RUB') : '—'; } },
              { key: 'status', label: 'Статус', render: function (c) {
                  var stale = c.is_stale || (c.project_revision && c.revision !== c.project_revision);
                  return h('div', null,
                    h(P.Badge, { tone: c.status === 'approved' ? 'success' : (c.status === 'failed' ? 'danger' : 'neutral') }, CALC_STATUS[c.status] || c.status || '—'),
                    stale ? h('div', { className: 'small', style: { color: 'var(--warning-700, #b45309)', marginTop: 4 } }, 'Устарел: r' + c.revision + ' → r' + (c.project_revision || props.project.revision)) : null);
                } }
            ],
            rows: items,
            getRowKey: function (c) { return c.id; },
            empty: h(P.EmptyState, { title: 'Расчётов пока нет', text: 'Выполните расчёт на вкладке «Расчёты».' })
          })
        : h(P.EmptyState, { title: 'Расчётов пока нет', text: 'Выполните расчёт на вкладке «Расчёты».' })
    );
  }

  function ReviewsHistory(props) {
    var state = Forms.useAsync(
      function (signal) { return API.get('/projects/' + props.projectId + '/reviews', { signal: signal }).catch(function () { return { items: [] }; }); },
      [props.projectId, props.project.revision]
    );
    var items = (state.data && state.data.items) || [];
    var decision = { approved: 'Утверждено', rejected: 'Отклонено' };
    return h(P.Card, { title: 'Решения и согласования', subtitle: 'Журнал решений по расчётам, черновику и финализации ревизий.' },
      items.length
        ? h(P.Table, {
            caption: 'Журнал решений по проекту',
            columns: [
              { key: 'created_at', label: 'Дата', render: function (r) { return U.fmtDateTime(r.created_at); } },
              { key: 'subject_type', label: 'Объект', render: function (r) { return ({ calculation: 'Расчёт', draft: 'Черновик', report: 'Отчёт', validation: 'Проверка' })[r.subject_type] || r.subject_type || '—'; } },
              { key: 'decision', label: 'Решение', render: function (r) { return h(P.Badge, { tone: r.decision === 'approved' ? 'success' : 'warning' }, decision[r.decision] || r.decision || '—'); } },
              { key: 'comment', label: 'Комментарий', render: function (r) { return r.comment || '—'; } }
            ],
            rows: items,
            getRowKey: function (r) { return r.id; },
            empty: h(P.EmptyState, { title: 'Решений пока нет' })
          })
        : h(P.EmptyState, { title: 'Решений пока нет', text: 'Здесь появятся утверждения расчётов, черновика и финализация.' })
    );
  }

  function ProjectHistory(props) {
    var route = props.route || { parts: [] };
    var initial = route.parts && route.parts[2] === 'calculations' ? 'calculations' : (route.parts && route.parts[2] === 'reviews' ? 'reviews' : 'jobs');
    var [tab, setTab] = React.useState(initial);
    React.useEffect(function () { setTab(initial); }, [initial]);
    return h(
      'div',
      { className: 'stack' },
      h(P.Tabs, {
        label: 'Разделы истории',
        value: tab,
        onChange: setTab,
        items: [
          { value: 'jobs', label: 'Фоновые задания' },
          { value: 'calculations', label: 'Расчёты' },
          { value: 'reviews', label: 'Решения и согласования' }
        ]
      }),
      tab === 'jobs' && window.ProjectJobs ? h(window.ProjectJobs, props) : null,
      tab === 'calculations' ? h(CalculationsHistory, props) : null,
      tab === 'reviews' ? h(ReviewsHistory, props) : null
    );
  }

  window.ProjectHistory = ProjectHistory;
})();
