/* =====================================================================
   WorkspaceStatusBar — постоянная сводка рабочего места оценщика:
   этап, прогресс, аналоги (найдено/утверждено), методика, готовность к
   расчёту, актуальность расчётов. Данные — только серверные; при
   недоступности отдельного запроса показывается «—», остальные чипы живы.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var Forms = window.Forms;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  var STAGE_LABEL = {
    DRAFT: 'Черновик', EVIDENCE_REVIEW: 'Проверка фактов', COMPARABLE_REVIEW: 'Подбор аналогов',
    CALCULATING: 'Расчёт', CALCULATION_REVIEW: 'Анализ расчёта', DRAFTING: 'Черновик отчёта',
    VALIDATING: 'Проверка отчёта', REPORT_REVIEW: 'Согласование отчёта', FINALIZING: 'Финализация',
    FINALIZED: 'Финализирован', ARCHIVED: 'Архив'
  };

  function ProjectWorkspaceStatus(props) {
    var project = props.project || {};
    var projectId = props.projectId;
    var state = Forms.useAsync(
      function (signal) {
        var methodCode = project.selected_method_code || '';
        var methodVersion = project.selected_method_version || 0;
        var params = project.method_parameters || {};
        return Promise.all([
          API.get('/projects/' + projectId + '/comparables', { signal: signal }).catch(function () { return null; }),
          API.get('/knowledge/methods', { signal: signal }).catch(function () { return null; }),
          API.post('/projects/' + projectId + '/readiness', {
            method_code: methodCode || undefined,
            method_version: methodVersion || undefined,
            parameters: params
          }, { signal: signal }).catch(function () { return null; }),
          API.get('/projects/' + projectId + '/calculations', { signal: signal }).catch(function () { return null; }),
          API.get('/projects/' + projectId + '/checklist', { signal: signal }).catch(function () { return null; })
        ]).then(function (arr) {
          return { comparables: arr[0], methods: arr[1], readiness: arr[2], calculations: arr[3], checklist: arr[4] };
        });
      },
      [project.id, project.revision, project.selected_method_code, project.selected_method_version]
    );
    var d = state.data || null;
    var comps = (d && d.comparables && d.comparables.items) || [];
    var counts = { proposed: 0, selected: 0, approved: 0, rejected: 0, not_used: 0, excluded: 0 };
    comps.forEach(function (c) { if (counts[c.status] !== undefined) counts[c.status] += 1; });
    var total = comps.length;
    var readiness = d && d.readiness;
    var methods = (d && d.methods && d.methods.items) || [];
    var selectedCode = project.selected_method_code || '';
    var method = methods.filter(function (m) { return m.code === selectedCode; })[0] || null;
    var methodLabel = '';
    if (method) methodLabel = method.name + ' · v' + (project.selected_method_version || method.active_version || 1);
    else if (selectedCode) methodLabel = selectedCode;
    else methodLabel = 'Сравнительный подход (по умолчанию)';
    var calcs = (d && d.calculations && d.calculations.items) || [];
    var staleCount = calcs.filter(function (c) { return c.is_stale || (c.project_revision && c.revision !== c.project_revision); }).length;
    var latest = calcs[0] || null;
    var checklist = d && d.checklist;
    var ready = readiness ? !!readiness.ready : false;
    var warnings = readiness && Array.isArray(readiness.warnings) ? readiness.warnings.length : 0;
    var go = function (hash) { if (props.navigate) props.navigate(hash); };

    function chip(key, tone, icon, label, value, onClick, title) {
      var inner = h(React.Fragment, null,
        h(P.Icon, { name: icon, size: 15 }),
        h('span', { className: 'wsbar__label' }, label),
        h('strong', { className: 'wsbar__value' }, value)
      );
      if (onClick) {
        return h('button', { key: key, type: 'button', className: 'wsbar__chip wsbar__chip--' + tone + ' wsbar__chip--button', onClick: onClick, title: title || label }, inner);
      }
      return h('span', { key: key, className: 'wsbar__chip wsbar__chip--' + tone, title: title || label }, inner);
    }

    var chips = [];
    chips.push(chip('stage', 'neutral', 'git-branch', 'Этап', STAGE_LABEL[project.status] || project.status || '—'));
    if (checklist) {
      chips.push(chip('progress', 'neutral', 'list-checks', 'Подготовка', (checklist.done || 0) + '/' + (checklist.total || 0) + ' · ' + (checklist.percent || 0) + '%', function () { go('/projects/' + projectId); }, 'Готовность к отчёту (чек-лист проекта)'));
    }
    chips.push(chip('comparables', counts.approved > 0 ? 'success' : 'neutral', 'building-2', 'Аналоги', 'утверждено ' + counts.approved + ' из ' + total + (counts.proposed ? ' · не рассмотрено ' + counts.proposed : ''), function () { go('/projects/' + projectId + '/comparables'); }, 'Найдено ' + total + ', утверждено ' + counts.approved + ', предложено ' + counts.proposed));
    chips.push(chip('method', selectedCode ? 'info' : 'neutral', 'book-open', 'Методика', methodLabel + (selectedCode ? '' : ' · не сохранена'), function () { go('/projects/' + projectId + '/methods'); }, 'Выбранная методика и параметры'));
    chips.push(chip('readiness', ready ? 'success' : 'warning', ready ? 'circle-check' : 'triangle-alert', 'Готовность к расчёту', readiness ? (ready ? 'готова' : 'не готова') : '—', function () { go('/projects/' + projectId + '/methods'); }, readiness ? readiness.summary : 'Серверная проверка готовности'));
    if (warnings) {
      chips.push(chip('warnings', 'warning', 'info', 'Предупреждения', String(warnings), function () { go('/projects/' + projectId + '/methods'); }, 'Предупреждения readiness/методики'));
    }
    if (calcs.length) {
      var calcText = latest ? (latest.status === 'approved' ? 'утверждён' : (latest.status === 'computed' ? 'рассчитан' : (latest.status || '—'))) : '—';
      if (latest && latest.result && latest.result.value != null) calcText = U.fmtMoney(latest.result.value, latest.result.currency || 'RUB') + ' · ' + calcText;
      chips.push(chip('calc', staleCount ? 'warning' : (latest && latest.status === 'approved' ? 'success' : 'neutral'), 'calculator', 'Расчёт', staleCount ? (staleCount + ' устар. · ' + calcText) : calcText, function () { go('/projects/' + projectId + '/calculation'); }, staleCount ? 'Есть расчёты, выполненные на старой ревизии проекта' : 'Последний расчёт'));
    } else {
      chips.push(chip('calc', 'neutral', 'calculator', 'Расчёт', 'ещё не выполнялся', function () { go('/projects/' + projectId + '/calculation'); }));
    }

    return h('div', { className: 'wsbar', role: 'status', 'aria-live': 'polite', 'aria-label': 'Состояние рабочего места оценщика' },
      state.loading && !d
        ? h('span', { className: 'wsbar__loading small muted' }, 'Загрузка состояния проекта…')
        : chips
    );
  }

  window.ProjectWorkspaceStatus = ProjectWorkspaceStatus;
})();
