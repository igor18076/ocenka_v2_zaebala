/* =====================================================================
   Projects screen — cursor-paginated list, search, status filter, create.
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

  var STATUS_OPTIONS = [{ value: '', label: 'Все статусы' }].concat(
    U.PROJECT_STAGES.concat(['ARCHIVED']).map(function (status) {
      return { value: status, label: U.PROJECT_STATUS[status] || status };
    })
  );

  var PAGE_SIZE = 25;

  function ProjectsScreen(props) {
    var navigate = props.navigate;
    var route = props.route || {};
    var initialQuery = (route.query && route.query.q) || '';
    var initialStatus = (route.query && route.query.status) || '';

    var [search, setSearch] = React.useState(initialQuery);
    var [status, setStatus] = React.useState(initialStatus);
    var [items, setItems] = React.useState([]);
    var [nextCursor, setNextCursor] = React.useState(null);
    var [loading, setLoading] = React.useState(true);
    var [loadingMore, setLoadingMore] = React.useState(false);
    var [error, setError] = React.useState(null);
    var [reloadTick, setReloadTick] = React.useState(0);
    var [createOpen, setCreateOpen] = React.useState(false);
    var [members, setMembers] = React.useState([]);
    var [membersNote, setMembersNote] = React.useState('');
    var debouncedSearch = Forms.useDebounced(search, 350);

    Forms.useTitle('Проекты');

    React.useEffect(function () {
      var controller = new AbortController();
      setLoading(true);
      setError(null);
      API.get('/projects', {
        signal: controller.signal,
        query: {
          limit: PAGE_SIZE,
          q: debouncedSearch.trim() || undefined,
          status: status || undefined
        }
      })
        .then(function (data) {
          setItems((data && data.items) || []);
          setNextCursor((data && data.next_cursor) || null);
        })
        .catch(function (loadError) {
          if (API.isAbort(loadError)) return;
          setError(loadError);
        })
        .then(function () {
          if (!controller.signal.aborted) setLoading(false);
        });
      return function () { controller.abort(); };
    }, [debouncedSearch, status, reloadTick]);

    React.useEffect(function () {
      var handler = function () { setCreateOpen(true); };
      window.addEventListener('app:new-project', handler);
      if (window.__ocenkaNewProjectRequested) {
        window.__ocenkaNewProjectRequested = false;
        setCreateOpen(true);
      }
      return function () { window.removeEventListener('app:new-project', handler); };
    }, []);

    /* URL as state: фильтры q/status живут в hash-запросе (#/projects?q=…&status=…),
       поэтому шаринг, обновление и Back/Forward восстанавливают выдачу. */
    React.useEffect(function () {
      var routeQ = (route.query && route.query.q) || '';
      var routeStatus = (route.query && route.query.status) || '';
      if (routeQ !== search) setSearch(routeQ);
      if (routeStatus !== status) setStatus(routeStatus);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [route.query && route.query.q, route.query && route.query.status]);

    React.useEffect(function () {
      if (!route || route.path !== '/projects' || (route.parts && route.parts[1])) return;
      var params = new URLSearchParams();
      if (debouncedSearch.trim()) params.set('q', debouncedSearch.trim());
      if (status) params.set('status', status);
      var qs = params.toString();
      var target = '/projects' + (qs ? '?' + qs : '');
      var current = String(window.location.hash || '').replace(/^#/, '').replace(/^\/+/, '');
      if (current !== target) navigate(target);
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [debouncedSearch, status]);

    React.useEffect(function () {
      if (!createOpen) return;
      var me = AppStore.get().me;
      var org = me && me.active_organization;
      if (!org) {
        setMembers([]);
        setMembersNote('Активная организация не выбрана: назначьте себя или оставьте поле пустым.');
        return;
      }
      var controller = new AbortController();
      setMembersNote('');
      API.get('/organizations/' + org.id + '/members', { signal: controller.signal, retries: 0 })
        .then(function (data) { setMembers((data && data.items) || []); })
        .catch(function (loadError) {
          if (API.isAbort(loadError)) return;
          setMembers([]);
          setMembersNote(loadError.status === 403 || loadError.status === 404 ? 'Список сотрудников доступен только администратору организации: назначьте себя или оставьте поле пустым.' : API.errorText(loadError));
        });
      return function () { controller.abort(); };
    }, [createOpen]);

    function loadMore() {
      if (!nextCursor || loadingMore) return;
      var cursor = nextCursor;
      setLoadingMore(true);
      API.get('/projects', {
        query: {
          limit: PAGE_SIZE,
          q: debouncedSearch.trim() || undefined,
          status: status || undefined,
          cursor: cursor
        }
      })
        .then(function (data) {
          setItems(function (previous) { return previous.concat((data && data.items) || []); });
          setNextCursor((data && data.next_cursor) || null);
        })
        .catch(function (loadError) { window.Toast.error(loadError); })
        .then(function () { setLoadingMore(false); });
    }

    function resetFilters() {
      setSearch('');
      setStatus('');
      if (route.query && route.query.q) navigate('/projects');
    }

    var hasFilters = !!(debouncedSearch.trim() || status);

    var columns = [
      {
        key: 'title',
        header: 'Проект',
        render: function (project) {
          return h(
            'div',
            { style: { minWidth: 0 } },
            h('div', { className: 'strong' }, project.title || 'Без названия'),
            project.code ? h('div', { className: 'small muted mono' }, project.code) : null
          );
        }
      },
      {
        key: 'status',
        header: 'Этап',
        width: 190,
        render: function (project) { return h(P.StatusPill, { kind: 'project', status: project.status }); }
      },
      {
        key: 'stage',
        header: 'Статус',
        width: 150,
        render: function (project) { return h('span', { className: 'mono small' }, project.stage || project.status || '—'); }
      },
      {
        key: 'revision',
        header: 'Ревизия',
        width: 90,
        numeric: true,
        render: function (project) { return h('span', { className: 'mono' }, U.fmtRevision(project.revision)); }
      },
      {
        key: 'assignee',
        header: 'Ответственный',
        width: 190,
        render: function (project) {
          return project.assignee_id ? h('span', { className: 'mono small' }, U.shortId(project.assignee_id, 12)) : h('span', { className: 'muted small' }, 'Не назначен');
        }
      },
      {
        key: 'updated_at',
        header: 'Обновлён',
        width: 160,
        render: function (project) { return h('span', { className: 'small' }, U.fmtDateTime(project.updated_at)); }
      },
      {
        key: 'actions',
        header: 'Действия',
        width: 130,
        align: 'right',
        render: function (project) {
          return h(
            'div',
            { className: 'table-actions' },
            h(
              P.Button,
              {
                variant: 'secondary',
                size: 'sm',
                iconRight: h(P.Icon, { name: 'chevron-right', size: 15 }),
                onClick: function (event) {
                  event.stopPropagation();
                  navigate('/projects/' + project.id);
                }
              },
              'Открыть'
            )
          );
        }
      }
    ];

    return h(
      React.Fragment,
      null,
      h(L.PageHead, {
        title: 'Проекты оценки',
        subtitle: 'Все проекты активной организации. Данные загружаются с сервера, список — постранично.',
        actions: [
          h(
            P.Button,
            { key: 'create', variant: 'primary', iconLeft: h(P.Icon, { name: 'plus', size: 16 }), onClick: function () { setCreateOpen(true); } },
            'Создать проект'
          )
        ]
      }),

      h(
        'div',
        { className: 'page-toolbar' },
        h(
          'div',
          { className: 'page-toolbar__grow', style: { maxWidth: 420 } },
          h(P.Input, {
            id: 'projects-search',
            label: 'Поиск',
            placeholder: 'Название или код проекта',
            value: search,
            onChange: function (event) { setSearch(event.target.value); },
            prefix: h(P.Icon, { name: 'search', size: 16 })
          })
        ),
        h(
          'div',
          { style: { width: 240 } },
          h(P.Select, {
            id: 'projects-status',
            label: 'Этап',
            value: status,
            onChange: function (event) { setStatus(event.target.value); },
            options: STATUS_OPTIONS
          })
        ),
        h(P.Button, {
          variant: 'secondary',
          iconLeft: h(P.Icon, { name: 'refresh-cw', size: 16 }),
          onClick: function () { setReloadTick(function (value) { return value + 1; }); },
          loading: loading
        }, 'Обновить'),
        hasFilters
          ? h(P.Button, { variant: 'ghost', iconLeft: h(P.Icon, { name: 'filter-x', size: 16 }), onClick: resetFilters }, 'Сбросить фильтры')
          : null
      ),

      error ? h(P.ProblemBanner, { error: error, onRetry: function () { setReloadTick(function (value) { return value + 1; }); } }) : null,

      h(
        P.Card,
        { noPad: true },
        h(
          'div',
          { style: { padding: '0 4px 4px' } },
          h(P.Table, {
            caption: 'Список проектов оценки',
            columns: columns,
            rows: items,
            loading: loading,
            getRowKey: function (project) { return project.id; },
            onRowClick: function (project) { navigate('/projects/' + project.id); },
            empty: loading
              ? undefined
              : h(P.EmptyState, {
                  icon: hasFilters ? 'search-x' : 'folder-open',
                  title: hasFilters ? 'Ничего не найдено' : 'Проектов пока нет',
                  text: hasFilters
                    ? 'Измените поисковый запрос или выберите другой этап.'
                    : 'Создайте первый проект оценки: задайте название и, при необходимости, код.',
                  action: hasFilters
                    ? h(P.Button, { variant: 'secondary', onClick: resetFilters }, 'Сбросить фильтры')
                    : h(P.Button, { variant: 'primary', iconLeft: h(P.Icon, { name: 'plus', size: 16 }), onClick: function () { setCreateOpen(true); } }, 'Создать проект')
                })
          })
        ),
        nextCursor || loadingMore
          ? h(
              'div',
              { className: 'row', style: { justifyContent: 'center', padding: 16 } },
              h(
                P.Button,
                { variant: 'secondary', onClick: loadMore, loading: loadingMore, disabled: loadingMore },
                'Показать ещё ' + PAGE_SIZE + ' проектов'
              )
            )
          : null
      ),

      items.length && !nextCursor
        ? h('p', { className: 'small muted', style: { marginTop: 10 } }, 'Показаны все проекты: ' + items.length + '.')
        : null,

      h(CreateProjectModal, {
        open: createOpen,
        members: members,
        membersNote: membersNote,
        onClose: function () { setCreateOpen(false); },
        onCreated: function (project) {
          setCreateOpen(false);
          window.Toast.push('Проект создан.', { tone: 'success' });
          navigate('/projects/' + project.id);
        }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Create project                                                     */
  /* ------------------------------------------------------------------ */

  function CreateProjectModal(props) {
    var form = Forms.useForm({
      key: 'create-project',
      initial: { title: '', code: '', assignee_id: '' },
      validate: function (values) {
        return Forms.collect(
          ['title', Forms.required(values.title, 'Укажите название проекта.') || Forms.maxLen(values.title, 300, 'Название не длиннее 300 символов.')],
          ['code', Forms.maxLen(values.code, 40, 'Код не длиннее 40 символов.')],
          ['assignee_id', values.assignee_id && !U.isUuid(values.assignee_id) ? 'Ответственный должен быть указан UUID.' : '']
        );
      },
      onSubmit: async function (values) {
        var payload = { title: values.title.trim() };
        if (values.code.trim()) payload.code = values.code.trim();
        if (values.assignee_id.trim()) payload.assignee_id = values.assignee_id.trim();
        var project = await API.post('/projects', payload);
        props.onCreated(project);
        return project;
      }
    });

    React.useEffect(function () {
      if (props.open) {
        form.reset({ title: '', code: '', assignee_id: '' });
      }
      /* eslint-disable-next-line react-hooks/exhaustive-deps */
    }, [props.open]);

    /*
     * Ответственного выбирают из списка сотрудников. Список доступен не всем
     * ролям (оценщик не читает сотрудников организации), поэтому без него в
     * списке остаётся «Назначить себе» — иначе поле превращалось в ввод UUID,
     * которого пользователь не знает.
     */
    var me = (AppStore.get() || {}).me;
    var selfUser = me && me.user;
    var assigneeOptions = [{ value: '', label: 'Не назначать' }].concat(
      (props.members || []).map(function (member) {
        return { value: member.id, label: (member.display_name || member.email) + (member.status === 'active' ? '' : ' (' + (U.MEMBER_STATUS[member.status] || member.status) + ')') };
      })
    );
    if (selfUser && selfUser.id && !assigneeOptions.some(function (option) { return option.value === selfUser.id; })) {
      assigneeOptions.push({ value: selfUser.id, label: 'Я — ' + (selfUser.display_name || selfUser.email) });
    }

    return h(
      P.Modal,
      {
        open: props.open,
        title: 'Новый проект оценки',
        subtitle: 'Проект создаётся в активной организации.',
        onClose: form.submitting ? undefined : props.onClose,
        busy: form.submitting,
        footer: [
          h(P.Button, { key: 'cancel', variant: 'secondary', onClick: props.onClose, disabled: form.submitting }, 'Отмена'),
          h(P.Button, { key: 'save', variant: 'primary', onClick: form.submit, loading: form.submitting }, 'Создать проект')
        ]
      },
      form.banner
        ? h(P.ProblemBanner, { error: { name: 'ApiError', message: form.banner.message, traceId: form.banner.traceId, status: form.banner.status, code: form.banner.code, fieldErrors: form.banner.fieldErrors } })
        : null,
      h(P.Input, {
        id: 'project-title',
        label: 'Название',
        required: true,
        value: form.values.title,
        onChange: function (event) { form.setField('title', event.target.value); },
        error: form.errors.title,
        maxLength: 300,
        'data-autofocus': 'true',
        placeholder: 'Например: Оценка жилого дома, ул. Ленина, 10'
      }),
      h(P.Input, {
        id: 'project-code',
        label: 'Код',
        value: form.values.code,
        onChange: function (event) { form.setField('code', event.target.value); },
        error: form.errors.code,
        maxLength: 40,
        hint: 'Необязательно. Короткий внутренний код проекта.'
      }),
      assigneeOptions.length > 1
        ? h(P.Select, {
            id: 'project-assignee',
            label: 'Ответственный',
            value: form.values.assignee_id,
            onChange: function (event) { form.setField('assignee_id', event.target.value); },
            error: form.errors.assignee_id,
            options: assigneeOptions,
            hint: props.membersNote || 'Сотрудник организации, ответственный за проект.'
          })
        : h(P.Input, {
            id: 'project-assignee',
            label: 'Ответственный (UUID)',
            value: form.values.assignee_id,
            onChange: function (event) { form.setField('assignee_id', event.target.value); },
            error: form.errors.assignee_id,
            hint: 'Необязательно. UUID сотрудника можно взять в разделе «Организация» под администратором; можно оставить пустым.'
          })
    );
  }

  window.ProjectsScreen = ProjectsScreen;
})();
