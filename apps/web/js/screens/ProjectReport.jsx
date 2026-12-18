/* =====================================================================
   Report tab: unified workspace for draft, validation and generated files.
   Legacy routes /draft and /validation remain available directly.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  function ProjectReport(props) {
    var route = props.route || { parts: [] };
    var requested = route.parts && route.parts[2];
    var initial = requested === 'draft' || requested === 'validation' ? requested : 'reports';
    var [tab, setTab] = React.useState(initial);
    React.useEffect(function () { setTab(initial); }, [initial]);

    var content = null;
    if (tab === 'draft' && window.ProjectDraft) content = h(window.ProjectDraft, props);
    else if (tab === 'validation' && window.ProjectValidation) content = h(window.ProjectValidation, props);
    else if (window.ProjectReports) content = h(window.ProjectReports, props);

    return h(
      'div',
      { className: 'stack' },
      h(P.Tabs, {
        label: 'Разделы отчёта',
        value: tab,
        onChange: setTab,
        items: [
          { value: 'draft', label: 'Черновик отчёта' },
          { value: 'validation', label: 'Проверка' },
          { value: 'reports', label: 'Файлы отчёта' }
        ]
      }),
      content
    );
  }

  window.ProjectReport = ProjectReport;
})();
