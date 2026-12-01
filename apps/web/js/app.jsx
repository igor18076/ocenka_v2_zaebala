/* =====================================================================
   Ocenka Platform — application root and hash router.
   ===================================================================== */
(function () {
  'use strict';

  var P = window.P;
  var L = window.Layout;
  var AppStore = window.AppStore;
  var Guard = window.Guard;

  function h() {
    return React.createElement.apply(null, arguments);
  }

  /* ------------------------------------------------------------------ */
  /* Routing                                                            */
  /* ------------------------------------------------------------------ */

  function parseRoute(hash) {
    var raw = String(hash || '').replace(/^#/, '').replace(/^\/+/, '');
    if (!raw) raw = 'projects';
    var queryIndex = raw.indexOf('?');
    var pathPart = queryIndex === -1 ? raw : raw.slice(0, queryIndex);
    var queryPart = queryIndex === -1 ? '' : raw.slice(queryIndex + 1);
    var query = {};
    try {
      new URLSearchParams(queryPart).forEach(function (value, key) { query[key] = value; });
    } catch (error) {
      query = {};
    }
    var parts = pathPart.split('/').filter(Boolean);
    var path = '/' + (parts[0] || 'projects');
    return { raw: raw, href: '#/' + raw, path: path, parts: parts, query: query };
  }

  function normalizeTarget(target) {
    var text = String(target || '').replace(/^#/, '').replace(/^\/+/, '');
    return parseRoute('#/' + text);
  }

  /* ------------------------------------------------------------------ */
  /* Error boundary (render errors never blank the app)                 */
  /* ------------------------------------------------------------------ */

  /* Class-based boundary is required by React to intercept render errors. */
  class RenderBoundary extends React.Component {
    constructor(innerProps) {
      super(innerProps);
      this.state = { error: null };
    }
    static getDerivedStateFromError(thrown) {
      return { error: thrown };
    }
    componentDidCatch(thrown, info) {
      console.error('UI render error', thrown, info);
    }
    render() {
      if (this.state.error) {
        return h(
          'div',
          { style: { minHeight: '100vh', display: 'grid', placeItems: 'center', padding: 24, background: 'var(--surface-app)' } },
          h(
            'div',
            { className: 'ock-card', style: { maxWidth: 560, padding: 24 } },
            h('h1', { className: 'ock-page-head__title' }, 'Ошибка интерфейса'),
            h('p', { className: 'muted', style: { marginTop: 8, lineHeight: 1.6 } },
              'Раздел не удалось отобразить. Обновите страницу — данные на сервере не потеряны.'),
            h('pre', { className: 'mono', style: { whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', marginTop: 12 } },
              String(this.state.error && (this.state.error.message || this.state.error))),
            h('div', { className: 'row', style: { marginTop: 16 } },
              h(P.Button, { variant: 'primary', onClick: function () { window.location.reload(); } }, 'Обновить страницу'))
          )
        );
      }
      return this.props.children;
    }
  }

  /* ------------------------------------------------------------------ */
  /* Screens                                                            */
  /* ------------------------------------------------------------------ */

  function NotFoundScreen(props) {
    return h(
      React.Fragment,
      null,
      h(L.PageHead, { title: 'Страница не найдена', subtitle: 'Такого раздела в приложении нет.' }),
      h(P.Card, null, h(P.EmptyState, {
        icon: 'compass',
        title: 'Неизвестный маршрут',
        text: 'Откройте список проектов или воспользуйтесь навигацией слева.',
        action: h(P.Button, { variant: 'primary', onClick: function () { props.navigate('/projects'); } }, 'К проектам')
      }))
    );
  }

  function renderRoute(route, navigate) {
    var first = route.parts[0];
    if (first === 'projects') {
      if (route.parts[1]) {
        return h(window.ProjectScreen, { route: route, navigate: navigate });
      }
      return h(window.ProjectsScreen, { route: route, navigate: navigate });
    }
    if (first === 'dashboard') return h(window.DashboardScreen, { route: route, navigate: navigate });
  if (first === 'board') return h(window.BoardScreen, { route: route, navigate: navigate });
  if (first === 'analytics') return h(window.AnalyticsScreen, { route: route, navigate: navigate });
    if (first === 'profile') return h(window.ProfileScreen, { route: route, navigate: navigate });
    if (first === 'admin') return h(window.AdminScreen, { route: route, navigate: navigate });
    if (first === 'audit') return h(window.AuditScreen, { route: route, navigate: navigate });
    return h(NotFoundScreen, { navigate: navigate });
  }

  /* ------------------------------------------------------------------ */
  /* Splash                                                             */
  /* ------------------------------------------------------------------ */

  function Splash(props) {
    return h(
      'div',
      { style: { minHeight: '100vh', display: 'grid', placeItems: 'center', background: 'var(--surface-app)' } },
      h(
        'div',
        { className: 'row', style: { gap: 14, alignItems: 'center' }, role: 'status', 'aria-live': 'polite' },
        h(P.Spinner, { large: true }),
        h('div', null,
          h('div', { className: 'strong' }, props.label || 'Проверяем сессию…'),
          h('div', { className: 'small muted' }, 'Оценка PRO · /api/v1')
        )
      )
    );
  }

  /* ------------------------------------------------------------------ */
  /* App                                                                */
  /* ------------------------------------------------------------------ */

  function App() {
    var state = AppStore.useAppStore();
    var routeState = React.useState(function () { return parseRoute(window.location.hash); });
    var route = routeState[0];
    var setRoute = routeState[1];
    var promptState = React.useState(null);
    var leavePrompt = promptState[0];
    var setLeavePrompt = promptState[1];
    var logoutConfirmState = React.useState(false);
    var logoutConfirm = logoutConfirmState[0];
    var setLogoutConfirm = logoutConfirmState[1];
    var skipGuardRef = React.useRef(false);
    var currentRouteRef = React.useRef(route);
    currentRouteRef.current = route;

    React.useEffect(function () {
      AppStore.init();
    }, []);

    React.useEffect(function () {
      function onBeforeUnload(event) {
        if (!Guard.isDirty()) return undefined;
        event.preventDefault();
        event.returnValue = '';
        return '';
      }
      window.addEventListener('beforeunload', onBeforeUnload);
      return function () { window.removeEventListener('beforeunload', onBeforeUnload); };
    }, []);

    React.useEffect(function () {
      function onHashChange() {
        var next = parseRoute(window.location.hash);
        if (skipGuardRef.current) {
          skipGuardRef.current = false;
          setRoute(next);
          return;
        }
        var current = currentRouteRef.current;
        if (Guard.isDirty() && next.raw !== current.raw) {
          skipGuardRef.current = true;
          if (window.location.hash !== current.href) window.location.hash = current.href;
          else skipGuardRef.current = false;
          setLeavePrompt({ target: next.href, label: next.path });
          return;
        }
        setRoute(next);
        if (window.scrollTo) window.scrollTo(0, 0);
      }
      window.addEventListener('hashchange', onHashChange);
      return function () { window.removeEventListener('hashchange', onHashChange); };
    }, []);

    function applyRoute(next) {
      if (window.location.hash === next.href) {
        setRoute(next);
        return;
      }
      skipGuardRef.current = true;
      window.location.hash = next.href;
    }

    function navigate(target) {
      var next = normalizeTarget(target);
      if (Guard.isDirty() && next.raw !== route.raw) {
        setLeavePrompt({ target: next.href, label: next.path });
        return false;
      }
      applyRoute(next);
      return true;
    }

    function openNewProject() {
      if (route.path !== '/projects' || route.parts.length > 1) {
        var applied = navigate('/projects');
        if (applied) window.__ocenkaNewProjectRequested = true;
        return;
      }
      window.dispatchEvent(new Event('app:new-project'));
    }

    function performLogout() {
      Guard.clearDirty();
      setLogoutConfirm(false);
      setLeavePrompt(null);
      AppStore.logout().then(function () {
        window.location.hash = '#/projects';
      });
    }

    function handleLogout() {
      if (Guard.isDirty()) {
        setLogoutConfirm(true);
        return;
      }
      performLogout();
    }

    var content;
    if (state.session === 'loading') {
      content = h(Splash, null);
    } else if (state.session === 'anonymous' || state.session === 'error' || !state.me) {
      content = h(RenderBoundary, null, h(window.LoginScreen, { state: state, onRetry: function () { AppStore.init(); } }));
    } else {
      content = h(
        L.AppShell,
        {
          route: route,
          navigate: navigate,
          onNewProject: openNewProject,
          onLogout: handleLogout
        },
        h(
          RenderBoundary,
          { key: 'boundary-' + route.href },
          h(
            'div',
            { key: 'context-' + state.contextVersion },
            renderRoute(route, navigate)
          )
        )
      );
    }

    return h(
      React.Fragment,
      null,
      content,
      h(P.Toasts, null),
      h(P.ConfirmDialog, {
        open: logoutConfirm,
        title: 'Выйти из приложения?',
        message: 'В открытой форме есть несохранённые изменения. При выходе они будут потеряны.',
        confirmLabel: 'Выйти без сохранения',
        cancelLabel: 'Остаться',
        tone: 'danger',
        onConfirm: performLogout,
        onCancel: function () { setLogoutConfirm(false); }
      }),
      h(P.ConfirmDialog, {
        open: !!leavePrompt,
        title: 'Несохранённые изменения',
        message: 'Есть несохранённые правки в форме. Если уйти сейчас, изменения будут потеряны.',
        confirmLabel: 'Уйти без сохранения',
        cancelLabel: 'Остаться на странице',
        tone: 'danger',
        onConfirm: function () {
          var target = leavePrompt.target;
          Guard.clearDirty();
          setLeavePrompt(null);
          applyRoute(normalizeTarget(target));
        },
        onCancel: function () { setLeavePrompt(null); }
      })
    );
  }

  /* ------------------------------------------------------------------ */
  /* Boot                                                               */
  /* ------------------------------------------------------------------ */

  try {
    ReactDOM.createRoot(document.getElementById('app')).render(h(App, null));
  } catch (error) {
    if (window.__ocenkaBootError) window.__ocenkaBootError(error);
    throw error;
  }
})();
