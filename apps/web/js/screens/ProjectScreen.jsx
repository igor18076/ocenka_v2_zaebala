/* =====================================================================
   Project screen shell: loads the project, renders workflow + tabs and
   mounts the section screen.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var L = window.Layout;
  var Forms = window.Forms;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var TAB_SCREENS = {
    overview: 'ProjectOverview',
    object: 'ProjectObject',
    search: 'ProjectSearch',
    documents: 'ProjectDocuments',
    evidence: 'ProjectEvidence',
    comparables: 'ProjectComparables',
    compare: 'ProjectCompare',
    methods: 'ProjectMethods',
    calculation: 'ProjectCalculation',
    draft: 'ProjectDraft',
    validation: 'ProjectValidation',
    reports: 'ProjectReport',
    jobs: 'ProjectJobs',
    history: 'ProjectHistory'
  };

  function ProjectScreen(props) {
    var route = props.route || { parts: [] };
    var projectId = route.parts[1] || '';
    var requestedTab = route.parts[2] || 'overview';
    var tab = TAB_SCREENS[requestedTab] ? requestedTab : 'overview';

    var projectState = Forms.useAsync(
      function (signal) {
        return API.get('/projects/' + projectId, { signal: signal });
      },
      [projectId]
    );

    Forms.useTitle(projectState.data ? projectState.data.title : 'Проект');

    var navigate = props.navigate;

    function openTab(nextTab) {
      navigate('/projects/' + projectId + (nextTab === 'overview' ? '' : '/' + nextTab));
      // Ревизия проекта меняется от действий на других вкладках (документы,
      // факты, аналоги, расчёты). Перечитываем её при переходе, иначе первая же
      // правка уйдёт с устаревшим expected_revision и получит 409.
      projectState.reload();
    }

    if (!U.isUuid(projectId)) {
      return h(
        React.Fragment,
        null,
        h(L.PageHead, { title: 'Проект не найден', subtitle: 'В адресе нет идентификатора проекта (UUID).' }),
        h(
          P.Card,
          null,
          h(P.EmptyState, {
            icon: 'file-question',
            title: 'Некорректная ссылка',
            text: 'Откройте проект из списка проектов.',
            action: h(P.Button, { variant: 'primary', onClick: function () { navigate('/projects'); } }, 'К списку проектов')
          })
        )
      );
    }

    if (projectState.loading) {
      return h(
        React.Fragment,
        null,
        h(L.PageHead, { title: 'Загрузка проекта…' }),
        h(
          P.Card,
          null,
          h(P.SkeletonRows, { count: 5 }),
          h('div', { style: { marginTop: 16 } }, h(P.SkeletonRows, { count: 3 }))
        )
      );
    }

    if (projectState.error || !projectState.data) {
      var error = projectState.error;
      var notFound = error && (error.status === 404 || error.status === 403);
      return h(
        React.Fragment,
        null,
        h(L.Breadcrumbs, { items: [{ label: 'Проекты', href: '/projects' }, { label: 'Проект' }], navigate: navigate }),
        error
          ? h(P.ProblemBanner, {
              error: error,
              title: notFound ? 'Проект недоступен' : 'Не удалось загрузить проект',
              description: notFound
                ? 'Проект не найден или принадлежит другой организации.'
                : 'Сервер не вернул данные проекта. Проверьте соединение и повторите.',
              onRetry: projectState.reload
            })
          : h(P.EmptyState, { title: 'Проект не найден', text: 'Сервер вернул пустой ответ.' }),
        h(P.Button, { variant: 'secondary', iconLeft: h(P.Icon, { name: 'arrow-left', size: 16 }), onClick: function () { navigate('/projects'); }, style: { marginTop: 12 } }, 'К списку проектов')
      );
    }

    var project = projectState.data;
    var Screen = window[TAB_SCREENS[tab]];

    return h(
      React.Fragment,
      null,
      h(L.Breadcrumbs, {
        items: [{ label: 'Проекты', href: '/projects' }, { label: project.title || 'Проект' }],
        navigate: navigate
      }),
      h(L.ProjectHeader, {
        project: project,
        refreshing: projectState.refreshing,
        onReload: projectState.reload,
        onSelectStage: openTab
      }),
      window.ProjectWorkspaceStatus
        ? h('div', { style: { marginTop: 12 } },
            h(window.ProjectWorkspaceStatus, { project: project, projectId: projectId, navigate: navigate }))
        : null,
      h(
        'div',
        { style: { marginTop: 18 } },
        h(L.ProjectTabs, { value: tab, onChange: openTab }),
        Screen
          ? h(Screen, {
              project: project,
              projectId: projectId,
              route: route,
              navigate: navigate,
              onProjectChange: projectState.reload,
              onTabChange: openTab
            })
          : h(P.EmptyState, { title: 'Раздел недоступен', text: 'Этот раздел ещё не реализован.' })
      )
    );
  }

  window.ProjectScreen = ProjectScreen;
})();
