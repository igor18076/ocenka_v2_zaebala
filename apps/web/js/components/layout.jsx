/* =====================================================================
   Ocenka Platform — layout shell: sidebar, topbar, project header.
   Exposed as window.Layout.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;
  var P = window.P;
  var AppStore = window.AppStore;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Page head (same markup as the UI kit's PageHead)                   */
  /* ------------------------------------------------------------------ */

  function PageHead(props) {    return h(
      'div',
      { className: 'ock-page-head' },
      h(
        'div',
        { className: 'ock-page-head__main' },
        h('h1', { className: 'ock-page-head__title' }, props.title),
        props.subtitle ? h('p', { className: 'ock-page-head__subtitle' }, props.subtitle) : null
      ),
      props.actions ? h('div', { className: 'ock-page-head__actions' }, props.actions) : null
    );
  }

  function Breadcrumbs(props) {
    var items = props.items || [];
    return h(
      'nav',
      { className: 'row small', 'aria-label': 'Навигационная цепочка', style: { gap: 6, marginBottom: 12 } },
      items.map(function (item, index) {
        var isLast = index === items.length - 1;
        return h(
          React.Fragment,
          { key: (item.label || '') + index },
          index > 0 ? h('span', { 'aria-hidden': 'true', className: 'muted' }, '/') : null,
          isLast || !item.href
            ? h('span', { className: 'muted', 'aria-current': isLast ? 'page' : undefined }, item.label)
            : h(
                'button',
                {
                  type: 'button',
                  className: 'ock-btn ock-btn--link',
                  onClick: function () { props.navigate(item.href); }
                },
                item.label
              )
        );
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Avatar                                                             */
  /* ------------------------------------------------------------------ */

  function Avatar(props) {
    var name = String(props.name || '').trim();
    var initials = name
      .split(/\s+/)
      .slice(0, 2)
      .map(function (part) { return part.charAt(0) || ''; })
      .join('')
      .toUpperCase();
    return h(
      'span',
      { className: U.cx('ock-avatar', props.size === 'sm' ? 'ock-avatar--sm' : '', props.size === 'lg' ? 'ock-avatar--lg' : ''), title: name || undefined, 'aria-hidden': 'true' },
      initials || '?'
    );
  }

  /* ------------------------------------------------------------------ */
  /* Sidebar                                                            */
  /* ------------------------------------------------------------------ */

  function Sidebar(props) {
    var state = AppStore.useAppStore();
    var me = state.me;
    var route = props.route || { path: '/projects' };
    var user = (me && me.user) || {};
    var org = me && me.active_organization;
    var roles = AppStore.activeRoles(me);

    var collapsed = !!(state.preferences && state.preferences.sidebarCollapsed);
    var items = [
      { path: '/dashboard', label: 'Дашборд', icon: 'layout-dashboard' },
      { path: '/board', label: 'Доска', icon: 'columns-3' },
      { path: '/projects', label: 'Проекты', icon: 'folder-kanban' },
      { path: '/analytics', label: 'Аналитика рынка', icon: 'chart-column' },
      { path: '/admin', label: 'Администрирование', icon: 'users', hidden: !AppStore.isOrgAdmin() },
      { path: '/audit', label: 'Аудит и уведомления', icon: 'scroll-text', badge: state.unreadCount || 0 }
    ].filter(function (item) { return !item.hidden; });

    return h(
      'aside',
      { className: U.cx('app-sidebar', collapsed ? 'app-sidebar--collapsed' : ''), 'aria-label': 'Основная навигация' },
      h(
        'div',
        { className: 'app-sidebar__brand' },
        h('img', { src: '/assets/mark.svg', alt: 'Оценка PRO', width: 32, height: 32 }),
        h(
          'div',
          { className: 'app-sidebar__brand-text' },
          h('div', { className: 'app-sidebar__brand-name' }, 'Оценка', h('span', null, ' PRO')),
          h('div', { className: 'app-sidebar__brand-sub' }, org ? org.name : 'Автоматизация оценки')
        ),
        h(
          'button',
          {
            type: 'button',
            className: 'app-sidebar__collapse',
            'aria-label': collapsed ? 'Развернуть меню' : 'Свернуть меню',
            'aria-expanded': collapsed ? 'false' : 'true',
            title: collapsed ? 'Развернуть меню' : 'Свернуть меню',
            onClick: function () { AppStore.savePreference('sidebarCollapsed', !collapsed); }
          },
          h(P.Icon, { name: collapsed ? 'chevrons-right' : 'chevrons-left', size: 16 })
        )
      ),
      h(
        'nav',
        { className: 'app-sidebar__nav' },
        h('div', { className: 'app-sidebar__section-title' }, 'Рабочее пространство'),
        items.map(function (item) {
          var active = route.path.indexOf(item.path) === 0;
          return h(
            'button',
            {
              key: item.path,
              type: 'button',
              className: 'app-nav-item',
              title: collapsed ? item.label : undefined,
              'aria-current': active ? 'page' : undefined,
              onClick: function () { props.navigate(item.path); }
            },
            h(P.Icon, { name: item.icon, size: 18 }),
            h('span', { className: 'app-nav-item__label' }, item.label),
            item.badge ? h('span', { className: 'app-nav-item__badge', 'aria-label': 'Непрочитанных уведомлений: ' + item.badge }, item.badge) : null
          );
        })
      ),
      h(
        'div',
        { className: 'app-sidebar__footer' },
        h(
          'div',
          { className: 'app-sidebar__user' },
          h(Avatar, { name: user.display_name || user.email, size: 'sm' }),
          h(
            'div',
            { style: { minWidth: 0 } },
            h('div', { className: 'app-sidebar__user-name' }, user.display_name || user.email || 'Пользователь'),
            h(
              'div',
              { className: 'app-sidebar__user-role' },
              roles.length
                ? roles
                    .map(function (role) { return U.ROLE_SHORT[role] || role; })
                    .join(', ')
                : 'Роль не назначена'
            )
          )
        ),
        h(
          'button',
          { type: 'button', className: 'app-sidebar__logout', onClick: props.onLogout, title: 'Выйти' },
          h(P.Icon, { name: 'log-out', size: 16 }),
          h('span', { className: 'app-sidebar__logout-label' }, 'Выйти')
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Topbar                                                             */
  /* ------------------------------------------------------------------ */

  function Topbar(props) {
    var state = AppStore.useAppStore();
    var me = state.me;
    var [query, setQuery] = React.useState('');
    var [menuOpen, setMenuOpen] = React.useState(false);
    var menuRef = React.useRef(null);

    var memberships = (me && me.memberships) || [];
    var activeOrg = me && me.active_organization;

    React.useEffect(function () {
      if (!menuOpen) return undefined;
      var onDocClick = function (event) {
        if (menuRef.current && !menuRef.current.contains(event.target)) setMenuOpen(false);
      };
      var onKey = function (event) { if (event.key === 'Escape') setMenuOpen(false); };
      document.addEventListener('mousedown', onDocClick);
      document.addEventListener('keydown', onKey);
      return function () {
        document.removeEventListener('mousedown', onDocClick);
        document.removeEventListener('keydown', onKey);
      };
    }, [menuOpen]);

    function submitSearch(event) {
      event.preventDefault();
      var value = query.trim();
      props.navigate('/projects' + (value ? '?q=' + encodeURIComponent(value) : ''));
    }

    function switchOrg(event) {
      var tenantId = event.target.value;
      if (!tenantId || (activeOrg && activeOrg.id === tenantId)) return;
      AppStore.switchOrganization(tenantId)
        .then(function () {
          window.Toast.push('Активная организация переключена. Данные перезагружены.', { tone: 'success' });
          props.navigate('/projects');
        })
        .catch(function (error) { window.Toast.error(error); });
    }

    var roles = AppStore.activeRoles(me);
    var user = (me && me.user) || {};

    return h(
      'header',
      { className: 'app-topbar' },
      h(
        'form',
        { className: 'app-topbar__search', role: 'search', onSubmit: submitSearch },
        h(P.Input, {
          id: 'global-search',
          className: 'ock-input__el',
          placeholder: 'Поиск по проектам: название или код',
          value: query,
          onChange: function (event) { setQuery(event.target.value); },
          'aria-label': 'Поиск по проектам',
          prefix: h(P.Icon, { name: 'search', size: 17 })
        })
      ),
      h('div', { className: 'app-topbar__spacer' }),
      memberships.length > 1
        ? h(
            'div',
            { className: 'app-org-switcher' },
            h(P.Icon, { name: 'building-2', size: 17, style: { color: 'var(--text-muted)' } }),
            h(P.Select, {
              id: 'active-organization',
              'aria-label': 'Активная организация',
              value: activeOrg ? activeOrg.id : '',
              onChange: switchOrg,
              disabled: state.orgSwitching,
              options: memberships.map(function (membership) {
                return {
                  value: membership.organization.id,
                  label: membership.organization.name + (membership.organization.status === 'suspended' ? ' (приостановлена)' : '')
                };
              })
            }),
            state.orgSwitching ? h(P.Spinner, null) : null
          )
        : activeOrg
          ? h(
              'div',
              { className: 'app-org-chip small muted', title: 'Активная организация' },
              h(P.Icon, { name: 'building-2', size: 16 }),
              h('span', { className: 'cell-clip', style: { maxWidth: 220 } }, activeOrg.name)
            )
          : null,
      h(
        P.Button,
        {
          variant: 'primary',
          iconLeft: h(P.Icon, { name: 'plus', size: 16 }),
          onClick: props.onNewProject
        },
        'Новый проект'
      ),
      h(
        'div',
        { style: { position: 'relative' } },
        h(
          P.IconButton,
          {
            'aria-label': 'Уведомления' + (state.unreadCount ? ': ' + state.unreadCount + ' новых' : ''),
            style: { position: 'relative' },
            onClick: function () { props.navigate('/audit'); }
          },
          h(P.Icon, { name: 'bell', size: 18 }),
          state.unreadCount ? h('span', { className: 'app-nav-item__badge', style: { position: 'absolute', top: 2, right: 2 } }, state.unreadCount) : null
        )
      ),
      window.Onboarding && window.Onboarding.HelpButton
        ? h(window.Onboarding.HelpButton, { path: props.path || (window.location.hash || '').replace(/^#/, '') })
        : null,
      h('div', { style: { width: 1, height: 26, background: 'var(--divider)' } }),
      h(
        'div',
        { style: { position: 'relative' }, ref: menuRef },
        h(
          'button',
          {
            type: 'button',
            className: 'app-topbar__profile',
            style: { display: 'flex', alignItems: 'center', gap: 9, background: 'transparent', border: 'none', cursor: 'pointer', padding: '4px 6px', borderRadius: 'var(--radius-md)' },
            'aria-haspopup': 'menu',
            'aria-expanded': menuOpen ? 'true' : 'false',
            onClick: function () { setMenuOpen(function (value) { return !value; }); }
          },
          h(Avatar, { name: user.display_name || user.email }),
          h(
            'div',
            { style: { textAlign: 'left', lineHeight: 1.2 } },
            h('div', { style: { fontSize: 'var(--text-sm)', fontWeight: 600, color: 'var(--text-strong)' } }, user.display_name || user.email || 'Пользователь'),
            h('div', { style: { fontSize: 'var(--text-xs)', color: 'var(--text-muted)' } }, roles.length ? roles.map(function (r) { return U.ROLE_SHORT[r] || r; }).join(', ') : 'Без роли')
          ),
          h(P.Icon, { name: 'chevron-down', size: 16, style: { color: 'var(--text-muted)' } })
        ),
        menuOpen
          ? h(
              'div',
              {
                role: 'menu',
                style: {
                  position: 'absolute',
                  top: 'calc(100% + 10px)',
                  right: 0,
                  width: 280,
                  zIndex: 120,
                  background: 'var(--surface-card)',
                  border: '1px solid var(--border-subtle)',
                  borderRadius: 'var(--radius-lg)',
                  boxShadow: 'var(--shadow-lg)',
                  padding: 12
                }
              },
              h(
                'div',
                { style: { padding: '4px 6px 10px' } },
                h('div', { className: 'strong' }, user.display_name || '—'),
                h('div', { className: 'small muted' }, user.email || '—'),
                h('div', { className: 'small muted', style: { marginTop: 4 } }, activeOrg ? 'Организация: ' + activeOrg.name : 'Организация не выбрана')
              ),
              h('hr', { className: 'divider' }),
              h(
                'button',
                { type: 'button', className: 'app-nav-item', style: { color: 'var(--text-body)' }, role: 'menuitem', onClick: function () { setMenuOpen(false); props.navigate('/audit'); } },
                h(P.Icon, { name: 'bell', size: 16 }),
                h('span', { className: 'app-nav-item__label' }, 'Уведомления')
              ),
              AppStore.isOrgAdmin()
                ? h(
                    'button',
                    { type: 'button', className: 'app-nav-item', style: { color: 'var(--text-body)' }, role: 'menuitem', onClick: function () { setMenuOpen(false); props.navigate('/admin'); } },
                    h(P.Icon, { name: 'settings', size: 16 }),
                    h('span', { className: 'app-nav-item__label' }, 'Администрирование')
                  )
                : null,
              h(
                'button',
                {
                  type: 'button',
                  className: 'app-nav-item',
                  style: { color: 'var(--text-body)' },
                  role: 'menuitem',
                  onClick: function () { setMenuOpen(false); window.dispatchEvent(new Event('app:tour')); }
                },
                h(P.Icon, { name: 'help-circle', size: 16 }),
                h('span', { className: 'app-nav-item__label' }, 'Тур по платформе')
              ),
              h(
                'button',
                {
                  type: 'button',
                  className: 'app-nav-item',
                  style: { color: 'var(--text-body)' },
                  role: 'menuitem',
                  onClick: function () { setMenuOpen(false); if (props.navigate) props.navigate('/profile'); }
                },
                h(P.Icon, { name: 'user', size: 16 }),
                h('span', { className: 'app-nav-item__label' }, 'Профиль и настройки')
              ),
              h(
                'button',
                { type: 'button', className: 'app-nav-item', style: { color: 'var(--text-body)' }, role: 'menuitem', onClick: props.onLogout },
                h(P.Icon, { name: 'log-out', size: 16 }),
                h('span', { className: 'app-nav-item__label' }, 'Выйти')
              )
            )
          : null
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* Shell                                                              */
  /* ------------------------------------------------------------------ */

  function AppShell(props) {
    var state = AppStore.useAppStore();
    var tourState = React.useState(function () {
      return window.Onboarding ? window.Onboarding.shouldShow() : false;
    });
    var tourOpen = tourState[0];
    var setTourOpen = tourState[1];
    React.useEffect(function () {
      function openTour() { setTourOpen(true); }
      window.addEventListener('app:tour', openTour);
      return function () { window.removeEventListener('app:tour', openTour); };
    }, []);
    var me = state.me;
    var org = me && me.active_organization;
    var license = me && me.license;
    var orgMissing = me && !org;
    var licenseRevoked = license && license.status === 'revoked';

    return h(
      React.Fragment,
      null,
      h('a', {
        className: 'skip-link',
        href: '#main-content',
        onClick: function (event) {
          // Hash-роутер не должен воспринимать #main-content как маршрут:
          // переводим фокус в main вручную, не меняя location.hash.
          event.preventDefault();
          var target = document.getElementById('main-content');
          if (target) {
            target.focus();
            if (target.scrollIntoView) target.scrollIntoView({ block: 'start' });
          }
        }
      }, 'Перейти к содержимому'),
      h(
        'div',
        { className: 'app-shell' },
        h(Sidebar, { route: props.route, navigate: props.navigate, onLogout: props.onLogout }),
        h(
          'div',
          { className: 'app-main' },
          h(Topbar, { navigate: props.navigate, onNewProject: props.onNewProject, onLogout: props.onLogout }),
          h(
            'main',
            { id: 'main-content', className: 'app-content', tabIndex: -1 },
            h(
              'div',
              { className: 'app-content__inner' },
              orgMissing
                ? h(P.Banner, { tone: 'warning', title: 'Не выбрана активная организация' },
                    h('div', null, 'Выберите организацию в переключателе в шапке. Без активной организации операции с проектами недоступны.'))
                : null,
              licenseRevoked
                ? h(P.Banner, { tone: 'warning', title: 'Лицензия отозвана' },
                    h('div', null, 'Рабочее место не активно. Обратитесь к администратору организации для назначения лицензии.'))
                : null,
              props.children
            )
          )
        )
      ),
      tourOpen ? h(window.Onboarding.Tour, { onClose: function () { setTourOpen(false); } }) : null
    );
  }

  /* ------------------------------------------------------------------ */
  /* Project header & workflow                                          */
  /* ------------------------------------------------------------------ */

  var STAGE_TAB = {
    DRAFT: 'overview',
    EVIDENCE_REVIEW: 'object',
    COMPARABLE_REVIEW: 'comparables',
    CALCULATING: 'calculation',
    CALCULATION_REVIEW: 'calculation',
    DRAFTING: 'reports',
    VALIDATING: 'reports',
    REPORT_REVIEW: 'reports',
    FINALIZING: 'reports',
    FINALIZED: 'reports',
    ARCHIVED: 'overview'
  };

  function WorkflowSteps(props) {
    var status = props.status;
    var currentIndex = U.PROJECT_STAGES.indexOf(status);
    return h(
      'div',
      { className: 'workflow', 'aria-label': 'Этапы проекта' },
      U.PROJECT_STAGES.map(function (stage, index) {
        var done = currentIndex > index || status === 'FINALIZED' || status === 'ARCHIVED';
        var current = currentIndex === index;
        return h(
          'button',
          {
            key: stage,
            type: 'button',
            className: U.cx('workflow__step', done ? 'workflow__step--done' : '', current ? 'workflow__step--current' : ''),
            'aria-current': current ? 'step' : undefined,
            title: U.PROJECT_STATUS[stage],
            onClick: function () { if (props.onSelect) props.onSelect(STAGE_TAB[stage] || 'overview'); }
          },
          h('span', { className: 'workflow__step-index', 'aria-hidden': 'true' }, done ? h(P.Icon, { name: 'check', size: 12, strokeWidth: 3 }) : index + 1),
          h('span', { className: 'workflow__step-label' }, U.PROJECT_STATUS[stage])
        );
      })
    );
  }

  var PROJECT_TABS = [
    { value: 'overview', label: 'Обзор' },
    { value: 'object', label: 'Объект оценки' },
    { value: 'search', label: 'Поиск аналогов' },
    { value: 'comparables', label: 'Выбранные аналоги' },
    { value: 'compare', label: 'Сравнение' },
    { value: 'methods', label: 'Методики' },
    { value: 'calculation', label: 'Расчёты' },
    { value: 'reports', label: 'Отчёт' },
    { value: 'history', label: 'История' }
  ];

  function ProjectTabs(props) {
    var counts = props.counts || {};
    return h(P.Tabs, {
      label: 'Разделы проекта',
      value: props.value,
      onChange: props.onChange,
      items: PROJECT_TABS.map(function (tab) {
        return { value: tab.value, label: tab.label, count: counts[tab.value] };
      })
    });
  }

  function ProjectHeader(props) {
    var project = props.project;
    if (!project) return null;
    var actions = [];
    if (props.onReload) {
      actions.push(
        h(P.Button, { key: 'reload', variant: 'ghost', size: 'sm', iconLeft: h(P.Icon, { name: 'refresh-cw', size: 15 }), onClick: props.onReload, loading: props.refreshing }, 'Обновить')
      );
    }
    if (props.actions) actions = actions.concat(props.actions);

    return h(
      React.Fragment,
      null,
      h(
        'div',
        { className: 'row row--between', style: { alignItems: 'flex-start', marginBottom: 14 } },
        h(
          'div',
          { style: { minWidth: 0 } },
          h(
            'div',
            { className: 'row', style: { gap: 10 } },
            h('h1', { className: 'ock-page-head__title', style: { margin: 0 } }, project.title || 'Без названия'),
            h(P.StatusPill, { kind: 'project', status: project.status })
          ),
          h(
            'div',
            { className: 'row small muted', style: { gap: 12, marginTop: 6 } },
            project.code ? h('span', { className: 'mono' }, 'Код: ' + project.code) : null,
            h('span', { className: 'mono', title: 'Ревизия проекта' }, 'Ревизия: ' + U.fmtRevision(project.revision)),
            project.assignee_id ? h('span', null, 'Ответственный: ' + U.shortId(project.assignee_id, 8)) : h('span', null, 'Ответственный не назначен'),
            h('span', null, 'Обновлён: ' + U.fmtDateTime(project.updated_at)),
            h('span', null, 'Создан: ' + U.fmtDateTime(project.created_at))
          )
        ),
        actions.length ? h('div', { className: 'row' }, actions) : null
      ),
      h(WorkflowSteps, { status: project.status, onSelect: props.onSelectStage })
    );
  }

  window.Layout = {
    PageHead: PageHead,
    Breadcrumbs: Breadcrumbs,
    Sidebar: Sidebar,
    Topbar: Topbar,
    AppShell: AppShell,
    WorkflowSteps: WorkflowSteps,
    ProjectTabs: ProjectTabs,
    ProjectHeader: ProjectHeader,
    PROJECT_TABS: PROJECT_TABS,
    STAGE_TAB: STAGE_TAB
  };
})();
