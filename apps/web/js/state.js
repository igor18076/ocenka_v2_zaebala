/* =====================================================================
   Ocenka Platform — application state (server-state only).
   Plain ES2019, no build step. Attached to window.AppStore / Toast / Guard.

   The only durable browser state is non-critical UI preference
   (sidebar scroll position / collapsed flag); tokens, documents and
   project data never go to localStorage.
   ===================================================================== */
(function () {
  'use strict';

  var U = window.U;

  /* ------------------------------------------------------------------ */
  /* Tiny observable store                                              */
  /* ------------------------------------------------------------------ */

  function createStore(initial) {
    var state = initial;
    var listeners = new Set();
    return {
      get: function () { return state; },
      set: function (patch) {
        state = typeof patch === 'function' ? patch(state) : Object.assign({}, state, patch);
        listeners.forEach(function (listener) { listener(state); });
      },
      subscribe: function (listener) {
        listeners.add(listener);
        return function () { listeners.delete(listener); };
      }
    };
  }

  var app = createStore({
    session: 'loading', /* loading | anonymous | authenticated | error */
    me: null,
    sessionError: null,
    authNotice: '',
    contextVersion: 0,
    notifications: [],
    notificationsLoading: false,
    notificationsError: null,
    unreadCount: 0,
    orgSwitching: false,
    preferences: readPreferences()
  });

  var listeners = new Set();
  function emit() {
    var snapshot = app.get();
    listeners.forEach(function (listener) { listener(snapshot); });
  }
  app.subscribe(emit);

  function patch(values) {
    app.set(values);
  }

  /* ------------------------------------------------------------------ */
  /* UI preferences (non-critical, allowed in localStorage)             */
  /* ------------------------------------------------------------------ */

  var PREF_KEY = 'ocenka.ui.prefs.v1';

  function readPreferences() {
    try {
      var raw = window.localStorage.getItem(PREF_KEY);
      var parsed = raw ? JSON.parse(raw) : null;
      return parsed && typeof parsed === 'object' ? parsed : {};
    } catch (error) {
      return {};
    }
  }

  function savePreference(key, value) {
    var prefs = Object.assign({}, app.get().preferences);
    prefs[key] = value;
    try {
      window.localStorage.setItem(PREF_KEY, JSON.stringify(prefs));
    } catch (error) {
      /* preferences are best-effort only */
    }
    patch({ preferences: prefs });
  }

  /* ------------------------------------------------------------------ */
  /* Session                                                            */
  /* ------------------------------------------------------------------ */

  var notificationsTimer = null;
  var sessionRequest = 0;

  function stopNotifications() {
    if (notificationsTimer) {
      window.clearInterval(notificationsTimer);
      notificationsTimer = null;
    }
  }

  function startNotifications() {
    stopNotifications();
    if (app.get().session !== 'authenticated') return;
    refreshNotifications();
    notificationsTimer = window.setInterval(function () {
      if (app.get().session !== 'authenticated') return;
      refreshNotifications();
    }, 20000);
  }

  async function refreshNotifications(signal) {
    if (app.get().session !== 'authenticated') return;
    patch({ notificationsLoading: true, notificationsError: null });
    try {
      var data = await API.get('/notifications', { signal: signal, retries: 0 });
      var items = (data && data.items) || [];
      patch({
        notifications: items,
        notificationsLoading: false,
        unreadCount: items.filter(function (item) { return !item.read_at; }).length
      });
    } catch (error) {
      if (API.isAbort(error)) return;
      patch({
        notificationsLoading: false,
        notificationsError: error.status === 403 || error.status === 404 ? null : API.errorText(error)
      });
    }
  }

  async function init() {
    var requestId = ++sessionRequest;
    patch({ session: 'loading', sessionError: null });
    try {
      var me = await API.get('/me', { retries: 0 });
      if (requestId !== sessionRequest) return;
      patch({
        session: 'authenticated',
        me: me,
        sessionError: null,
        authNotice: '',
        contextVersion: app.get().contextVersion + 1
      });
      startNotifications();
    } catch (error) {
      if (requestId !== sessionRequest || API.isAbort(error)) return;
      if (error.status === 401) {
        patch({ session: 'anonymous', me: null, sessionError: null });
        stopNotifications();
        return;
      }
      patch({
        session: 'error',
        me: null,
        sessionError: {
          message: API.errorText(error),
          code: error.code || 'unknown_error',
          status: error.status || 0,
          traceId: error.traceId || ''
        }
      });
      stopNotifications();
    }
  }

  async function refreshMe(options) {
    var opts = options || {};
    try {
      var me = await API.get('/me', { retries: 0, signal: opts.signal });
      patch({ me: me, session: 'authenticated' });
      return me;
    } catch (error) {
      if (API.isAbort(error)) return null;
      if (error.status === 401) {
        patch({ session: 'anonymous', me: null });
        stopNotifications();
        return null;
      }
      throw error;
    }
  }

  async function switchOrganization(tenantId) {
    patch({ orgSwitching: true });
    try {
      var me = await API.post('/me/active-organization', { tenant_id: tenantId });
      patch({
        me: me,
        orgSwitching: false,
        notifications: [],
        unreadCount: 0,
        contextVersion: app.get().contextVersion + 1
      });
      refreshNotifications();
      return me;
    } catch (error) {
      patch({ orgSwitching: false });
      throw error;
    }
  }

  async function logout() {
    try {
      await API.logout();
    } catch (error) {
      /* logout is best-effort: a dead session is still a logout */
    }
    stopNotifications();
    patch({
      session: 'anonymous',
      me: null,
      sessionError: null,
      authNotice: '',
      notifications: [],
      unreadCount: 0,
      contextVersion: app.get().contextVersion + 1
    });
  }

  function handleUnauthorized() {
    if (app.get().session !== 'authenticated') return;
    stopNotifications();
    patch({
      session: 'anonymous',
      me: null,
      authNotice: 'Сессия истекла. Войдите в систему заново, чтобы продолжить работу.',
      notifications: [],
      unreadCount: 0
    });
  }

  window.addEventListener('api:unauthorized', handleUnauthorized);

  /* ------------------------------------------------------------------ */
  /* Roles & permissions                                                */
  /* ------------------------------------------------------------------ */

  function activeRoles(me) {
    var user = me || app.get().me;
    if (!user) return [];
    var org = user.active_organization;
    var memberships = user.memberships || [];
    if (org) {
      var match = memberships.find(function (item) {
        return item.organization && item.organization.id === org.id;
      });
      if (match && Array.isArray(match.roles)) return match.roles;
    }
    var all = [];
    memberships.forEach(function (item) {
      (item.roles || []).forEach(function (role) {
        if (all.indexOf(role) === -1) all.push(role);
      });
    });
    return all;
  }

  function hasRole(role) {
    return activeRoles().indexOf(role) !== -1;
  }

  /* Ролей три: platform_admin, org_admin, appraiser. Роль reviewer удалена;
     appraiser один проходит цикл проекта и утверждает факты/аналоги/расчёт и
     финализирует ревизию. platform_admin не получает project.write. */
  var PERMISSION_ROLE_FALLBACK = {
    'evidence.approve': ['appraiser', 'org_admin'],
    'comparable.approve': ['appraiser', 'org_admin'],
    'calculation.approve': ['appraiser', 'org_admin'],
    'report.finalize': ['appraiser', 'org_admin'],
    'report.approve': ['appraiser', 'org_admin'],
    'draft.edit': ['appraiser', 'org_admin'],
    'audit.read': ['org_admin', 'platform_admin'],
    'organization.manage': ['org_admin', 'platform_admin'],
    'license.manage': ['org_admin', 'platform_admin'],
    'subscription.manage': ['platform_admin'],
    'project.create': ['appraiser', 'org_admin'],
    'project.write': ['appraiser', 'org_admin'],
    'document.upload': ['appraiser', 'org_admin']
  };

  /* Permissions come from GET /me. When the server returns no permission
     list at all we fall back to roles so the UI is not unusable while the
     backend is still being wired up; the server remains the authority and
     every call still handles 403. */
  function can(permission) {
    var me = app.get().me;
    if (!me) return false;
    var list = Array.isArray(me.permissions) ? me.permissions : null;
    if (list && list.length) {
      if (list.indexOf(permission) !== -1 || list.indexOf('*') !== -1) return true;
      var prefix = permission.split('.')[0];
      if (list.indexOf(prefix + '.*') !== -1) return true;
      return false;
    }
    var fallback = PERMISSION_ROLE_FALLBACK[permission];
    if (!fallback) return false;
    var roles = activeRoles(me);
    return fallback.some(function (role) { return roles.indexOf(role) !== -1; });
  }

  function canAny(permissions) {
    return (permissions || []).some(can);
  }

  function isPlatformAdmin() {
    return hasRole('platform_admin');
  }

  function isOrgAdmin() {
    return hasRole('org_admin') || isPlatformAdmin();
  }

  function writeAccess() {
    /* Roles are the stable contract for editing; the permission list may not
       enumerate every write operation, so it is used as a fallback, not as a
       veto. The server still rejects forbidden writes with 403.
       platform_admin не получает project.write и доступ к содержимому проектов. */
    var roles = activeRoles();
    if (roles.indexOf('appraiser') !== -1 || roles.indexOf('org_admin') !== -1) {
      return true;
    }
    return can('project.write') || can('project.create');
  }

  /* ------------------------------------------------------------------ */
  /* Toasts                                                            */
  /* ------------------------------------------------------------------ */

  var toastStore = createStore([]);
  var toastSeq = 0;

  function pushToast(message, options) {
    var opts = options || {};
    var tone = opts.tone || 'default';
    var id = ++toastSeq;
    var item = {
      id: id,
      message: message,
      tone: tone,
      traceId: opts.traceId || '',
      action: opts.action || null
    };
    toastStore.set(function (items) { return items.concat(item); });
    var ttl = opts.ttl == null ? (tone === 'danger' ? 9000 : 4500) : opts.ttl;
    if (ttl > 0) {
      window.setTimeout(function () { dismissToast(id); }, ttl);
    }
    return id;
  }

  function dismissToast(id) {
    toastStore.set(function (items) { return items.filter(function (item) { return item.id !== id; }); });
  }

  function toastError(error, fallbackMessage) {
    if (API.isAbort(error)) return null;
    return pushToast(API.errorText(error) || fallbackMessage || 'Не удалось выполнить действие.', {
      tone: 'danger',
      traceId: error && error.traceId ? error.traceId : ''
    });
  }

  /* ------------------------------------------------------------------ */
  /* Unsaved-changes guard                                              */
  /* ------------------------------------------------------------------ */

  var dirtyForms = new Map();
  var guardListeners = new Set();

  function setDirty(key, isDirty) {
    if (isDirty) dirtyForms.set(key, true);
    else dirtyForms.delete(key);
    guardListeners.forEach(function (listener) { listener(dirtyForms.size > 0); });
  }

  function isDirty() {
    return dirtyForms.size > 0;
  }

  function clearDirty() {
    dirtyForms.clear();
    guardListeners.forEach(function (listener) { listener(false); });
  }

  function onDirtyChange(listener) {
    guardListeners.add(listener);
    return function () { guardListeners.delete(listener); };
  }

  /* ------------------------------------------------------------------ */
  /* React binding                                                      */
  /* ------------------------------------------------------------------ */

  function useAppStore() {
    var React = window.React;
    var result = React.useState(app.get());
    var setState = result[1];
    React.useEffect(function () {
      return app.subscribe(function (snapshot) { setState(snapshot); });
    }, []);
    return result[0];
  }

  function useToasts() {
    var React = window.React;
    var result = React.useState(toastStore.get());
    var setState = result[1];
    React.useEffect(function () {
      return toastStore.subscribe(function (items) { setState(items); });
    }, []);
    return result[0];
  }

  /* ------------------------------------------------------------------ */
  /* Notifications read helpers                                         */
  /* ------------------------------------------------------------------ */

  function notificationsSorted() {
    return (app.get().notifications || []).slice().sort(function (a, b) {
      var da = a.created_at ? new Date(a.created_at).getTime() : 0;
      var db = b.created_at ? new Date(b.created_at).getTime() : 0;
      return db - da;
    });
  }

  window.AppStore = {
    get: function () { return app.get(); },
    subscribe: function (listener) { return app.subscribe(listener); },
    init: init,
    refreshMe: refreshMe,
    switchOrganization: switchOrganization,
    logout: logout,
    refreshNotifications: refreshNotifications,
    notificationsSorted: notificationsSorted,
    activeRoles: activeRoles,
    hasRole: hasRole,
    can: can,
    canAny: canAny,
    isPlatformAdmin: isPlatformAdmin,
    isOrgAdmin: isOrgAdmin,
    writeAccess: writeAccess,
    savePreference: savePreference,
    useAppStore: useAppStore,
    U: U
  };

  window.Toast = {
    push: pushToast,
    error: toastError,
    dismiss: dismissToast,
    useToasts: useToasts
  };

  window.Guard = {
    setDirty: setDirty,
    isDirty: isDirty,
    clearDirty: clearDirty,
    onDirtyChange: onDirtyChange
  };
})();
